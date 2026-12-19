package bothy

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type hostCall struct {
	env  []string
	name string
	args []string
}

// cargoApp is fakeApp in a Rust app folder on a Mac with cargo and
// sandbox-exec, whose Host records its calls and returns the next code
// from codes (0 when exhausted).
func cargoApp(t *testing.T, codes ...int) (*App, *[]hostCall) {
	t.Helper()
	a, _, _, _ := fakeApp(t, false)
	writeFile(t, filepath.Join(a.Dir, "Cargo.toml"), "[package]\nname = \"app\"\n")
	a.GOOS = "darwin"
	a.CargoPath = "/opt/homebrew/bin/cargo"
	a.SandboxExec = "/usr/bin/sandbox-exec"
	a.XcodeDir = func() string { return "/Applications/Xcode.app" }
	var calls []hostCall
	a.Host = func(env []string, name string, args ...string) int {
		calls = append(calls, hostCall{env, name, args})
		if len(codes) == 0 {
			return 0
		}
		c := codes[0]
		codes = codes[1:]
		return c
	}
	return a, &calls
}

// cargoArgs is what a sandboxed call passed to cargo, after its path.
func cargoArgs(t *testing.T, c hostCall) []string {
	t.Helper()
	i := slices.Index(c.args, "/opt/homebrew/bin/cargo")
	if c.name != "/usr/bin/sandbox-exec" || i < 0 {
		t.Fatalf("not a sandboxed cargo call: %s %v", c.name, c.args)
	}
	return c.args[i+1:]
}

// profile is the rules a sandboxed call passed with -p.
func profile(t *testing.T, c hostCall) string {
	t.Helper()
	if len(c.args) < 2 || c.args[0] != "-p" {
		t.Fatalf("no -p rules first: %v", c.args)
	}
	return c.args[1]
}

func envValue(env []string, name string) (string, bool) {
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); k == name {
			return v, true
		}
	}
	return "", false
}

func TestCargoNeedsCargoTomlAndACommand(t *testing.T) {
	a, calls := cargoApp(t)
	if code := a.Main(words("cargo")); code != exitUsage {
		t.Errorf("no command: exit %d, want %d", code, exitUsage)
	}
	os.Remove(filepath.Join(a.Dir, "Cargo.toml"))
	if code := a.Main(words("cargo build")); code != exitNotFound {
		t.Errorf("no Cargo.toml: exit %d, want %d", code, exitNotFound)
	}
	if len(*calls) != 0 {
		t.Errorf("cargo ran: %v", *calls)
	}
}

func TestCargoDoesntNeedComposeFile(t *testing.T) {
	a, calls := cargoApp(t)
	if code := a.Main(words("cargo check")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(*calls) != 2 {
		t.Errorf("calls: %v", *calls)
	}
}

func TestCargoRefusesCommandsThatRunTheAppOrLeaveIt(t *testing.T) {
	for _, args := range []string{"cargo run", "cargo r", "cargo test", "cargo t --lib", "cargo bench", "cargo fix", "cargo clippy --fix", "cargo install ripgrep", "cargo publish", "cargo login", "cargo new other"} {
		t.Run(args, func(t *testing.T) {
			a, calls := cargoApp(t)
			stderr := a.Stderr.(interface{ String() string })
			if code := a.Main(words(args)); code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			if len(*calls) != 0 {
				t.Errorf("cargo ran: %v", *calls)
			}
			if !strings.Contains(stderr.String(), "not running cargo") {
				t.Errorf("stderr: %q", stderr.String())
			}
		})
	}
}

func TestCargoBuildFetchesThenBuildsOffline(t *testing.T) {
	a, calls := cargoApp(t)
	if code := a.Main(words("cargo build --release")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(*calls) != 2 {
		t.Fatalf("calls: %v", *calls)
	}
	fetch, build := (*calls)[0], (*calls)[1]
	if got := cargoArgs(t, fetch); !slices.Equal(got, []string{"fetch"}) {
		t.Errorf("first call cargo %v, want fetch", got)
	}
	if got := cargoArgs(t, build); !slices.Equal(got, []string{"build", "--release"}) {
		t.Errorf("second call cargo %v, want build --release", got)
	}
	if profile(t, fetch) != sandboxBase+sandboxDeps {
		t.Error("fetch didn't run under the dependency rules")
	}
	if profile(t, build) != sandboxBase+sandboxBuild {
		t.Error("build didn't run under the build rules")
	}
	if _, ok := envValue(fetch.env, "CARGO_NET_OFFLINE"); ok {
		t.Error("fetch was told to stay offline")
	}
	if v, _ := envValue(build.env, "CARGO_NET_OFFLINE"); v != "true" {
		t.Error("build wasn't told to stay offline")
	}
}

func TestCargoDependencyCommandsRunUnderTheDependencyRules(t *testing.T) {
	for _, args := range []string{"cargo add serde", "cargo remove serde", "cargo update", "cargo fetch"} {
		t.Run(args, func(t *testing.T) {
			a, calls := cargoApp(t)
			if code := a.Main(words(args)); code != 0 {
				t.Fatalf("exit %d", code)
			}
			if len(*calls) != 1 {
				t.Fatalf("calls: %v", *calls)
			}
			if profile(t, (*calls)[0]) != sandboxBase+sandboxDeps {
				t.Error("not the dependency rules")
			}
			if got := cargoArgs(t, (*calls)[0]); !slices.Equal(got, words(args)[1:]) {
				t.Errorf("cargo %v", got)
			}
		})
	}
}

// cargo audit reads Cargo.lock and runs no code, but needs the network for
// the advisory database. bothy audit is the same in a Rust app.
func TestCargoAuditRunsUnderTheAuditRules(t *testing.T) {
	for _, args := range []string{"cargo audit", "audit", "audit --deny warnings"} {
		t.Run(args, func(t *testing.T) {
			a, calls := cargoApp(t)
			writeFile(t, filepath.Join(a.Dir, ComposeFile), "services: {}\n")
			a.HasCargoAudit = func() bool { return true }
			if code := a.Main(words(args)); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errText(a))
			}
			if len(*calls) != 1 || profile(t, (*calls)[0]) != sandboxBase+sandboxDeps+sandboxAudit+sandboxTrust {
				t.Fatalf("calls: %v", *calls)
			}
			want := append([]string{"audit"}, strings.Fields(strings.TrimPrefix(strings.TrimPrefix(args, "cargo "), "audit"))...)
			if got := cargoArgs(t, (*calls)[0]); !slices.Equal(got, want) {
				t.Errorf("cargo %v, want %v", got, want)
			}
		})
	}
}

// cargo-audit is a program of its own, and installing it is the developer's
// call, so bothy says how rather than failing with cargo's "no such command".
func TestCargoAuditSaysWhenCargoAuditIsMissing(t *testing.T) {
	a, calls := cargoApp(t)
	a.HasCargoAudit = func() bool { return false }
	if code := a.Main(words("cargo audit")); code != 1 || len(*calls) != 0 {
		t.Errorf("exit %d, calls %v", code, *calls)
	}
	if !strings.Contains(errText(a), "cargo install cargo-audit --locked") {
		t.Errorf("stderr %q", errText(a))
	}
}

func TestCargoFmtRunsUnderTheFmtRules(t *testing.T) {
	a, calls := cargoApp(t)
	if code := a.Main(words("cargo fmt")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(*calls) != 1 || profile(t, (*calls)[0]) != sandboxBase+sandboxFmt {
		t.Fatalf("calls: %v", *calls)
	}
}

func TestCargoSandboxPathsAndTempFolder(t *testing.T) {
	a, calls := cargoApp(t)
	var tmpSeen string
	record := a.Host
	a.Host = func(env []string, name string, args ...string) int {
		tmpSeen, _ = envValue(env, "TMPDIR")
		if info, err := os.Stat(tmpSeen); err != nil || !info.IsDir() {
			t.Errorf("temp folder %q missing while cargo runs", tmpSeen)
		}
		return record(env, name, args...)
	}
	if code := a.Main(words("cargo add serde")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	c := (*calls)[0]
	project, _ := filepath.EvalSymlinks(a.Dir)
	target := filepath.Join(project, "target")
	for _, want := range []string{"PROJECT=" + project, "TARGET=" + target, "XCODE=/Applications/Xcode.app"} {
		if !slices.Contains(c.args, want) {
			t.Errorf("no -D %s in %v", want, c.args)
		}
	}
	if v, _ := envValue(c.env, "CARGO_TARGET_DIR"); v != target {
		t.Errorf("CARGO_TARGET_DIR %q, want %q", v, target)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Error("target folder wasn't made before cargo ran")
	}
	tmp := strings.TrimSuffix(tmpSeen, "/")
	if !slices.Contains(c.args, "TMP="+tmp) {
		t.Errorf("TMP param isn't the TMPDIR cargo got (%q): %v", tmp, c.args)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("temp folder %q left behind", tmp)
	}
}

func TestCargoStopsWhenFetchFails(t *testing.T) {
	a, calls := cargoApp(t, 101)
	if code := a.Main(words("cargo build")); code != 101 {
		t.Errorf("exit %d, want 101", code)
	}
	if len(*calls) != 1 {
		t.Errorf("built after a failed fetch: %v", *calls)
	}
}

func TestCargoOffMacRunsUnsandboxedAndSaysSo(t *testing.T) {
	a, calls := cargoApp(t)
	a.GOOS = "linux"
	if code := a.Main(words("cargo build")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, c := range *calls {
		if c.name != a.CargoPath {
			t.Errorf("ran %s, want cargo itself", c.name)
		}
	}
	if !strings.Contains(a.Stderr.(interface{ String() string }).String(), "unsandboxed") {
		t.Error("didn't say cargo runs unsandboxed")
	}
}

func TestCargoOnMacWithoutSandboxExecRefuses(t *testing.T) {
	a, calls := cargoApp(t)
	a.SandboxExec = ""
	if code := a.Main(words("cargo build")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if len(*calls) != 0 {
		t.Errorf("cargo ran unsandboxed: %v", *calls)
	}
}

func TestCargoWithoutCargo(t *testing.T) {
	a, calls := cargoApp(t)
	a.CargoPath = ""
	if code := a.Main(words("cargo build")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if len(*calls) != 0 {
		t.Errorf("calls: %v", *calls)
	}
}

func TestCargoDryRun(t *testing.T) {
	a, calls := cargoApp(t)
	stdout := a.Stdout.(interface{ String() string })
	if code := a.Main(words("--dry-run cargo build --release")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(*calls) != 0 {
		t.Errorf("cargo ran: %v", *calls)
	}
	for _, want := range []string{"cargo fetch", "cargo build --release", "no network"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("dry run output lacks %q: %q", want, stdout.String())
		}
	}
}

func TestCargoEnvKeepsOnlyWhatCargoNeeds(t *testing.T) {
	got := cargoEnv([]string{
		"PATH=/usr/bin", "HOME=/Users/x", "LC_ALL=en_GB.UTF-8", "CARGO_HOME=/c", "RUSTUP_TOOLCHAIN=stable",
		"CARGO_REGISTRY_TOKEN=t", "CARGO_REGISTRIES_WORK_TOKEN=t", "OPENAI_API_KEY=k", "AWS_SECRET_ACCESS_KEY=k",
		"GITHUB_TOKEN=t", "DB_PASSWORD=p", "SSH_AUTH_SOCK=/s",
	})
	want := []string{"PATH=/usr/bin", "HOME=/Users/x", "LC_ALL=en_GB.UTF-8", "CARGO_HOME=/c", "RUSTUP_TOOLCHAIN=stable"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCargoRulesNetworkOnlyForDependencies(t *testing.T) {
	for name, rules := range map[string]string{"base": sandboxBase, "build": sandboxBuild, "fmt": sandboxFmt} {
		if strings.Contains(rules, "network-outbound") {
			t.Errorf("%s rules open the network", name)
		}
	}
	if !strings.Contains(sandboxDeps, `(remote ip "*:*")`) {
		t.Error("dependency rules don't open the internet")
	}
	if !strings.Contains(sandboxBase, "(deny default)") {
		t.Error("base rules don't deny by default")
	}
}

// A bare (allow network-outbound) covers unix sockets as well as the
// internet, and Docker's socket is one: anything that reaches it can mount
// any folder of the Mac. So every rules file must say which addresses it means.
func TestSandboxRulesNeverOpenEveryKindOfNetwork(t *testing.T) {
	files, _ := filepath.Glob("sandbox/*.sb")
	if len(files) == 0 {
		t.Fatal("no rules files in sandbox/")
	}
	bare := regexp.MustCompile(`\(allow\s+network-outbound\s*\)`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var code []string
		for _, line := range strings.Split(string(b), "\n") {
			before, _, _ := strings.Cut(line, ";")
			code = append(code, before)
		}
		if bare.MatchString(strings.Join(code, "\n")) {
			t.Errorf("%s allows network-outbound with no address filter", f)
		}
	}
}

// needsSandboxExec skips a test that runs the real rules where it can't: off
// macOS, or inside another sandbox, where sandbox-exec refuses to start.
func needsSandboxExec(t *testing.T) string {
	t.Helper()
	const path = "/usr/bin/sandbox-exec"
	if runtime.GOOS != "darwin" || exec.Command(path, "-p", "(version 1)(allow default)", "/usr/bin/true").Run() != nil {
		t.Skip("needs macOS's sandbox-exec, and not to be inside another sandbox")
	}
	return path
}

// sandboxArgs is sandbox-exec's arguments for rules, with every path the
// rules ask for inside project.
func sandboxArgs(rules, project, xcode string) []string {
	return []string{"-p", rules,
		"-D", "HOME=" + project, "-D", "PROJECT=" + project,
		"-D", "CARGO_HOME=" + project + "/.cargo", "-D", "RUSTUP_HOME=" + project + "/.rustup",
		"-D", "TMP=" + project + "/tmp", "-D", "TARGET=" + project + "/target", "-D", "XCODE=" + xcode}
}

// canOpen reports whether sh, under base.sb and rules, can open the file name
// in project for reading ("<") or appending (">>"). sh does nothing else.
func canOpen(sandboxExec, rules, project, redirect, name string) bool {
	args := append(sandboxArgs(sandboxBase+rules, project, "/usr"), "/bin/sh", "-c", ": "+redirect+` "$0"`, filepath.Join(project, name))
	return exec.Command(sandboxExec, args...).Run() == nil
}

// TestSandboxHidesEnvFiles runs the real rules through sandbox-exec: nothing
// cargo runs may open .env or its relatives, .env.example stays readable,
// and cargo fmt can't write to them either.
func TestSandboxHidesEnvFiles(t *testing.T) {
	sandboxExec := needsSandboxExec(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{".env", ".env.testing", ".env.local", ".envrc"}
	plain := []string{".env.example", "Cargo.toml"}
	for _, name := range append(slices.Clone(secrets), plain...) {
		writeFile(t, filepath.Join(project, name), "x\n")
	}
	can := func(rules, redirect, name string) bool {
		return canOpen(sandboxExec, rules, project, redirect, name)
	}
	for rulesName, rules := range map[string]string{"build": sandboxBuild, "deps": sandboxDeps, "fmt": sandboxFmt, "audit": sandboxDeps + sandboxAudit + sandboxTrust} {
		for _, name := range secrets {
			if can(rules, "<", name) {
				t.Errorf("%s rules: %s is readable", rulesName, name)
			}
		}
		for _, name := range plain {
			if !can(rules, "<", name) {
				t.Errorf("%s rules: %s isn't readable", rulesName, name)
			}
		}
	}
	for _, name := range secrets {
		if can(sandboxFmt, ">>", name) {
			t.Errorf("fmt rules: %s is writable", name)
		}
	}
	if !can(sandboxFmt, ">>", "Cargo.toml") {
		t.Error("fmt rules: can't write the app's own files")
	}
}

// Crypto crates (ring, aws-lc-sys) compile assembly through cc. For a .S file
// clang writes a temp file first, and inside the sandbox Apple's cc puts it
// in the system temp folder whatever TMPDIR says. The build rules must let
// it, or a from-scratch build of such a crate fails.
func TestSandboxLetsCcCompileAssembly(t *testing.T) {
	sandboxExec := needsSandboxExec(t)
	if exec.Command("/usr/bin/xcrun", "--find", "clang").Run() != nil {
		t.Skip("needs Xcode or its command line tools")
	}
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(project, "x.S"), "#define X 1\n\t.text\n\t.globl _x\n_x:\n\tret\n")
	for _, dir := range []string{"tmp", "target"} {
		if err := os.Mkdir(filepath.Join(project, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	args := append(sandboxArgs(sandboxBase+sandboxBuild, project, findXcodeDir()), "/usr/bin/cc", "-c", "x.S", "-o", "target/x.o")
	cmd := exec.Command(sandboxExec, args...)
	cmd.Dir = project
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + project, "TMPDIR=" + project + "/tmp/"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("cc couldn't compile an assembly file under the build rules: %v\n%s", err, out)
	}
}

// Ctrl-c reaches bothy as well as the program it runs. bothy has to outlive
// that program, or what it does afterwards (removing cargo's temp folder)
// never happens. Here the program itself interrupts bothy, which is this test.
func TestRunHostOutlivesAnInterrupt(t *testing.T) {
	code := runHost(t.TempDir())(os.Environ(), "/bin/sh", "-c", "kill -INT $PPID && sleep 0.2")
	if code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
}

// The running app may read its own .env and write to storage/, and nothing
// more of the app folder than cargo can.
func TestSandboxRunRulesAreForTheAppOnly(t *testing.T) {
	sandboxExec := needsSandboxExec(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", ".env.testing", "Cargo.toml", "storage/log"} {
		writeFile(t, filepath.Join(project, name), "x\n")
	}
	can := func(redirect, name string) bool {
		return canOpen(sandboxExec, sandboxRun, project, redirect, name)
	}
	for name, want := range map[string]bool{".env": true, ".env.testing": false, "Cargo.toml": true} {
		if can("<", name) != want {
			t.Errorf("reading %s: allowed %v, want %v", name, !want, want)
		}
	}
	for name, want := range map[string]bool{"storage/log": true, ".env": false, "Cargo.toml": false} {
		if can(">>", name) != want {
			t.Errorf("writing %s: allowed %v, want %v", name, !want, want)
		}
	}
}

// A console command run by bothy artisan may also write under database/,
// where make:migration puts a new migration. The running app may not, and
// neither may write the app's code.
func TestSandboxArtisanRulesAddDatabaseOnly(t *testing.T) {
	sandboxExec := needsSandboxExec(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", "Cargo.toml", "src/main.rs", "database/migrations/old.rs", "storage/log"} {
		writeFile(t, filepath.Join(project, name), "x\n")
	}
	writes := map[string]bool{
		"database/migrations/old.rs": true, "database/migrations/new.rs": true, "storage/log": true,
		"src/main.rs": false, "Cargo.toml": false, ".env": false,
	}
	for name, want := range writes {
		if canOpen(sandboxExec, sandboxRun+sandboxArtisan, project, ">>", name) != want {
			t.Errorf("artisan rules, writing %s: allowed %v, want %v", name, !want, want)
		}
	}
	if canOpen(sandboxExec, sandboxRun, project, ">>", "database/migrations/old.rs") {
		t.Error("the running app can write under database/")
	}
}

// --no-sandbox is the way out when the rules lag behind Laravel for Rust:
// cargo runs itself, and everything else about the run stays the same.
func TestNoSandboxRunsCargoItselfWithTheSameSetup(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "t")
	a, calls := cargoApp(t)
	a.SandboxExec = "" // it has to work on a Mac whose sandbox-exec has gone
	if code := a.Main(words("--no-sandbox cargo build")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if len(*calls) != 2 {
		t.Fatalf("calls: %v", *calls)
	}
	for i, want := range []string{"fetch", "build"} {
		c := (*calls)[i]
		if c.name != "/opt/homebrew/bin/cargo" || !slices.Equal(c.args, []string{want}) {
			t.Errorf("ran %s %q, want cargo %s", c.name, c.args, want)
		}
		if _, ok := envValue(c.env, "GITHUB_TOKEN"); ok {
			t.Error("cargo was given GITHUB_TOKEN")
		}
		if v, _ := envValue(c.env, "CARGO_TARGET_DIR"); v == "" {
			t.Error("no CARGO_TARGET_DIR")
		}
	}
	if _, ok := envValue((*calls)[1].env, "CARGO_NET_OFFLINE"); !ok {
		t.Error("the build wasn't told to stay offline")
	}
	if !strings.Contains(errText(a), "--no-sandbox: cargo runs without bothy's sandbox") {
		t.Errorf("stderr %q", errText(a))
	}
}

// An agent would reach for --no-sandbox at the first refusal, so it is only
// for a developer at a terminal.
func TestNoSandboxNeedsATerminal(t *testing.T) {
	a, calls := cargoApp(t)
	a.Interactive = false
	if code := a.Main(words("--no-sandbox cargo build")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if len(*calls) != 0 {
		t.Errorf("cargo ran: %v", *calls)
	}
	if !strings.Contains(errText(a), "needs a terminal") {
		t.Errorf("stderr %q", errText(a))
	}
}

func TestNoSandboxStillRefusesCargoRun(t *testing.T) {
	a, calls := cargoApp(t)
	if code := a.Main(words("--no-sandbox cargo run")); code != 1 || len(*calls) != 0 {
		t.Errorf("exit %d, calls %v", code, *calls)
	}
}

// A failure is cargo's to explain: bothy passes on its exit code and adds
// nothing. The bothy skill tells agents what a sandbox block looks like.
func TestCargoFailurePassesOnTheExitCodeAlone(t *testing.T) {
	for _, cmd := range []string{"cargo build", "--no-sandbox cargo build"} {
		a, _ := cargoApp(t, 0, 101)
		if code := a.Main(words(cmd)); code != 101 || strings.Contains(errText(a), "sandbox may") {
			t.Errorf("%s: exit %d, stderr %q", cmd, code, errText(a))
		}
	}
}

// cargo audit may update the advisory database in cargo's folder, and the
// app's code stays read-only.
func TestSandboxAuditRulesAddTheAdvisoryDatabase(t *testing.T) {
	sandboxExec := needsSandboxExec(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"src/main.rs", ".cargo/advisory-db/x", ".cargo/advisory-db.lock", ".cargo/bin/cargo-audit"} {
		writeFile(t, filepath.Join(project, name), "x\n")
	}
	writes := map[string]bool{".cargo/advisory-db/x": true, ".cargo/advisory-db.lock": true, "src/main.rs": false, ".cargo/bin/cargo-audit": false}
	for name, want := range writes {
		if canOpen(sandboxExec, sandboxDeps+sandboxAudit+sandboxTrust, project, ">>", name) != want {
			t.Errorf("writing %s: allowed %v, want %v", name, !want, want)
		}
	}
	if canOpen(sandboxExec, sandboxDeps, project, ">>", ".cargo/advisory-db/x") {
		t.Error("the dependency rules can write the advisory database")
	}
}

// A test may read .env.testing, which laravel-rust uses in place of .env,
// and cargo test may write what it builds; the app's code stays read-only.
func TestSandboxTestRulesAddEnvTesting(t *testing.T) {
	sandboxExec := needsSandboxExec(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", ".env.testing", ".env.local", "src/main.rs", "target/x", "storage/log"} {
		writeFile(t, filepath.Join(project, name), "x\n")
	}
	for name, want := range map[string]bool{".env": true, ".env.testing": true, ".env.local": false} {
		if canOpen(sandboxExec, testRules.profile, project, "<", name) != want {
			t.Errorf("reading %s: allowed %v, want %v", name, !want, want)
		}
	}
	for name, want := range map[string]bool{"target/x": true, "storage/log": true, "src/main.rs": false, ".env.testing": false} {
		if canOpen(sandboxExec, testRules.profile, project, ">>", name) != want {
			t.Errorf("writing %s: allowed %v, want %v", name, !want, want)
		}
	}
}
