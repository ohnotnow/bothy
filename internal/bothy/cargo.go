package bothy

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// The macOS sandbox rules cargo runs under. base.sb comes first, then the
// rules for the kind of command. Written in Seatbelt's rule language for
// /usr/bin/sandbox-exec, which Apple ships but doesn't document.
var (
	//go:embed sandbox/base.sb
	sandboxBase string
	//go:embed sandbox/build.sb
	sandboxBuild string
	//go:embed sandbox/deps.sb
	sandboxDeps string
	//go:embed sandbox/fmt.sb
	sandboxFmt string
	//go:embed sandbox/run.sb
	sandboxRun string
	//go:embed sandbox/artisan.sb
	sandboxArtisan string
	//go:embed sandbox/test.sb
	sandboxTest string
	//go:embed sandbox/lan.sb
	sandboxLan string
	//go:embed sandbox/internet.sb
	sandboxInternet string
	//go:embed sandbox/audit.sb
	sandboxAudit string
	//go:embed sandbox/trust.sb
	sandboxTrust string
)

// cargoRules is one set of sandbox rules, and what it allows in a few words.
type cargoRules struct {
	profile string
	allows  string
}

var (
	buildRules = cargoRules{sandboxBuild, "no network, writes only target/"}
	depsRules  = cargoRules{sandboxDeps, "network on, writes only Cargo.toml, Cargo.lock and cargo's downloads"}
	fmtRules   = cargoRules{sandboxFmt, "no network, writes the app's files except .git and .env"}
	// cargo audit: the dependency rules, plus the advisory database and the
	// system's certificate checks
	auditRules = cargoRules{sandboxDeps + sandboxAudit + sandboxTrust, "network on, writes only Cargo.toml, Cargo.lock, cargo's downloads and the advisory database"}
	// running the tests, once they are built: what the app itself may do,
	// plus cargo's own output folder
	testRules = cargoRules{sandboxBuild + sandboxRun + sandboxTest, "this Mac's network only, writes only target/ and storage/"}
)

// cargoDeps are the commands that change or download dependencies. They
// resolve versions and download crates but run none of their code.
var cargoDeps = map[string]bool{
	"add": true, "remove": true, "rm": true, "update": true, "fetch": true, "generate-lockfile": true,
}

// cargoRefused are the commands bothy won't run, and why.
var cargoRefused = map[string]string{
	"run":       "runs the app, which needs its .env and database: bothy start runs it, and bothy artisan <command> runs one of its commands",
	"r":         "runs the app, which needs its .env and database: bothy start runs it, and bothy artisan <command> runs one of its commands",
	"test":      "runs the app's code, which needs its .env and a database: bothy test runs the tests",
	"t":         "runs the app's code, which needs its .env and a database: bothy test runs the tests",
	"bench":     "runs the app's code, which needs its .env and database. bothy can't run it yet",
	"fix":       "compiles and then rewrites your source, which bothy's sandbox doesn't allow. Make the change by hand",
	"install":   "installs a program for your whole machine, outside the app",
	"uninstall": "removes a program from your whole machine, outside the app",
	"publish":   "uses your crates.io account",
	"login":     "uses your crates.io account",
	"logout":    "uses your crates.io account",
	"owner":     "uses your crates.io account",
	"yank":      "uses your crates.io account",
	"new":       "creates a new project, outside the app",
	"init":      "creates a new project, outside the app",
}

// cmdCargo runs cargo on this machine inside a macOS sandbox. A Rust app is
// built on the Mac, not in a container, because the editor's rust-analyzer
// builds it there anyway; the sandbox keeps dependency code from the
// network and from the developer's files while it runs.
func cmdCargo(a *App, args []string) int {
	if len(args) == 0 {
		return a.usageError("cargo needs a command, e.g. bothy cargo build")
	}
	if !a.isRustApp() {
		fmt.Fprintf(a.Stderr, "bothy: no Cargo.toml in %s (bothy cargo is for Laravel for Rust apps)\n", a.Dir)
		return exitNotFound
	}
	sub, name := args[0], args[0]
	if sub == "clippy" && hasFlag(args[1:], "--fix") {
		sub, name = "fix", "clippy --fix"
	}
	if why, ok := cargoRefused[sub]; ok {
		fmt.Fprintf(a.Stderr, "bothy: not running cargo %s: it %s. Ask the developer before running it outside bothy.\n", name, why)
		return 1
	}

	var steps []cargoStep
	switch {
	case cargoDeps[sub]:
		steps = []cargoStep{{rules: depsRules, args: args}}
	case sub == "fmt":
		steps = []cargoStep{{rules: fmtRules, args: args}}
	case sub == "audit":
		if !a.dryRun && a.HasCargoAudit != nil && !a.HasCargoAudit() {
			fmt.Fprintln(a.Stderr, "bothy: cargo audit needs cargo-audit, which isn't installed. It is the developer's to install, outside bothy: cargo install cargo-audit --locked")
			return 1
		}
		steps = []cargoStep{{rules: auditRules, args: args}}
	default:
		// download anything missing first, so the build itself needs no network
		steps = []cargoStep{{rules: depsRules, args: []string{"fetch"}}, {rules: buildRules, args: args}}
	}

	if a.dryRun {
		for _, s := range steps {
			fmt.Fprintf(a.Stdout, "# in bothy's sandbox: %s\n%s\n", s.rules.allows, shellJoin(append([]string{"cargo"}, s.args...)))
		}
		return 0
	}
	return a.runCargo(steps)
}

// runCargo runs each step in turn, in the sandbox on a Mac, and stops at the
// first that fails.
func (a *App) runCargo(steps []cargoStep) int {
	if a.CargoPath == "" {
		fmt.Fprintln(a.Stderr, "bothy: cargo isn't on your PATH")
		return 1
	}
	if a.GOOS != "darwin" {
		fmt.Fprintln(a.Stderr, "bothy: the sandbox is macOS only, so cargo runs unsandboxed here")
		for _, s := range steps {
			if code := a.Host(setEnv(os.Environ(), s.env...), a.CargoPath, s.args...); code != 0 {
				return code
			}
		}
		return 0
	}
	if a.noSandbox {
		fmt.Fprintln(a.Stderr, "bothy: --no-sandbox: cargo runs without bothy's sandbox for this command")
	} else if a.SandboxExec == "" {
		fmt.Fprintln(a.Stderr, "bothy: /usr/bin/sandbox-exec is missing, so bothy won't run cargo without its sandbox")
		return 1
	}

	run, cleanup, err := a.sandboxedCargo()
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: setting up the sandbox: %v\n", err)
		return 1
	}
	defer cleanup()
	for _, s := range steps {
		if code := run(s); code != 0 {
			return code
		}
	}
	return 0
}

// cargoStep is one cargo command, the rules it runs under, and any variables
// it needs beyond the ones every step gets.
type cargoStep struct {
	rules cargoRules
	args  []string
	env   []string
}

// sandboxedCargo prepares what every sandboxed step shares: real paths, a
// fresh temp folder for this run only (so nothing can reach other files in
// the system temp folder, such as db-import's backups) and the target
// folder. It returns a function that runs one step, and a cleanup. With
// --no-sandbox a step runs cargo itself, with all of that unchanged.
func (a *App) sandboxedCargo() (func(cargoStep) int, func(), error) {
	tmp, err := os.MkdirTemp("", "bothy-cargo-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(tmp) }
	tmp = realPath(tmp)
	params, target, err := a.sandboxParams(tmp)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	env := cargoEnv(os.Environ())
	env = append(env, "TMPDIR="+tmp+"/", "CARGO_TARGET_DIR="+target)
	run := func(s cargoStep) int {
		stepEnv := slices.Clone(env)
		if s.rules != depsRules {
			stepEnv = append(stepEnv, "CARGO_NET_OFFLINE=true")
		}
		stepEnv = setEnv(stepEnv, s.env...)
		if a.noSandbox {
			return a.Host(stepEnv, a.CargoPath, s.args...)
		}
		args := append([]string{"-p", sandboxBase + s.rules.profile}, params...)
		args = append(args, a.CargoPath)
		return a.Host(stepEnv, a.SandboxExec, append(args, s.args...)...)
	}
	return run, cleanup, nil
}

// sandboxParams makes the app's target folder and returns the -D parameters
// every rules file needs, for a run whose temp folder is tmp, and the target
// folder. Every path has its symlinks resolved, as the rules match real paths.
func (a *App) sandboxParams(tmp string) (params []string, target string, err error) {
	project, err := filepath.EvalSymlinks(a.Dir)
	if err != nil {
		return nil, "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", err
	}
	home = realPath(home)
	cargoHome := realPath(envOr("CARGO_HOME", filepath.Join(home, ".cargo")))
	rustupHome := realPath(envOr("RUSTUP_HOME", filepath.Join(home, ".rustup")))
	// cargo makes its target folder through a temporary sibling and a
	// rename, which the rules don't allow, so it must exist first
	target = filepath.Join(project, "target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		return nil, "", err
	}
	xcode := "/usr"
	if a.XcodeDir != nil {
		xcode = a.XcodeDir()
	}
	return []string{
		"-D", "HOME=" + home,
		"-D", "PROJECT=" + project,
		"-D", "CARGO_HOME=" + cargoHome,
		"-D", "RUSTUP_HOME=" + rustupHome,
		"-D", "TMP=" + tmp,
		"-D", "TARGET=" + target,
		"-D", "XCODE=" + xcode,
	}, target, nil
}

// cargoEnv keeps only the variables cargo and the build need from env, so
// tokens and keys in the developer's shell never reach dependency code.
func cargoEnv(env []string) []string {
	keep := map[string]bool{
		"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "LANG": true,
		"TERM": true, "COLORTERM": true, "NO_COLOR": true, "TZ": true,
		"RUSTFLAGS": true, "RUSTDOCFLAGS": true, "RUSTC": true, "RUSTC_WRAPPER": true, "RUSTDOC": true,
		"RUST_BACKTRACE": true, "RUST_LOG": true, "MACOSX_DEPLOYMENT_TARGET": true,
	}
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		switch {
		case strings.Contains(upper, "TOKEN"), strings.Contains(upper, "SECRET"), strings.Contains(upper, "PASSWORD"), strings.Contains(upper, "CREDENTIAL"):
		case keep[name], strings.HasPrefix(name, "LC_"), strings.HasPrefix(name, "CARGO_"), strings.HasPrefix(name, "RUSTUP_"), strings.HasPrefix(name, "CLICOLOR"):
			out = append(out, kv)
		}
	}
	return out
}

// setEnv returns env with each of vars (NAME=value) added, in place of any
// variable of the same name.
func setEnv(env []string, vars ...string) []string {
	out := slices.Clone(env)
	for _, v := range vars {
		name, _, _ := strings.Cut(v, "=")
		out = slices.DeleteFunc(out, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
		out = append(out, v)
	}
	return out
}

func hasFlag(args []string, flag string) bool {
	for _, s := range args {
		if s == flag {
			return true
		}
	}
	return false
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// realPath resolves symlinks, as the sandbox rules need, or returns path
// unchanged if it doesn't exist.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// findXcodeDir asks xcode-select where the developer tools are, which the
// linker reads from: the Xcode app, or the Command Line Tools folder.
func findXcodeDir() string {
	out, err := exec.Command("xcode-select", "-p").Output()
	if err != nil {
		return "/usr"
	}
	dir := strings.TrimSpace(string(out))
	return realPath(strings.TrimSuffix(dir, "/Contents/Developer"))
}

// runHost runs a program on this machine in dir, attached to the terminal,
// with env as its whole environment, and returns its exit code. Like docker,
// it runs to its end even if ctrl-c interrupts it, so bothy can tidy up after.
func runHost(dir string) func(env []string, name string, args ...string) int {
	return func(env []string, name string, args ...string) int {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = env
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return runToEnd(filepath.Base(name), cmd)
	}
}

// runQuiet runs a program on this machine in dir, with env as its whole
// environment, discarding what it prints, and returns its exit code.
func runQuiet(dir string) func(env []string, name string, args ...string) int {
	return func(env []string, name string, args ...string) int {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = env
		return exitCode(filepath.Base(name), cmd.Run())
	}
}

// findCargo returns cargo's path, or "" when it isn't on PATH.
func findCargo() string {
	path, err := exec.LookPath("cargo")
	if err != nil {
		return ""
	}
	return path
}

// findCargoAudit reports whether cargo-audit is installed where cargo looks
// for its subcommands: on PATH, or in cargo's own bin folder.
func findCargoAudit() bool {
	if _, err := exec.LookPath("cargo-audit"); err == nil {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	return fileExists(filepath.Join(envOr("CARGO_HOME", filepath.Join(home, ".cargo")), "bin", "cargo-audit"))
}

// findSandboxExec returns macOS's sandbox-exec, or "" where there is none.
func findSandboxExec() string {
	const path = "/usr/bin/sandbox-exec"
	if fileExists(path) {
		return path
	}
	return ""
}
