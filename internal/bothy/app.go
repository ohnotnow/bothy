// Package bothy turns short commands into docker compose calls for the
// team's Laravel apps.
package bothy

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// ComposeFile is the dev compose file bothy expects in the current folder.
const ComposeFile = "compose.dev.yml"

// Version is overwritten by -ldflags at release.
var Version = "dev"

const (
	exitUsage    = 64
	exitNotFound = 66
)

// App holds everything a command needs, so tests can swap out docker.
type App struct {
	Dir         string
	Interactive bool // stdin and stdout are a terminal
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	// Run runs docker with the given arguments attached to the terminal and
	// returns its exit code.
	Run func(args []string) int
	// Output runs docker and returns what it printed on stdout.
	Output func(args []string) ([]byte, error)
	// Pipe runs docker with stdin and stdout redirected and returns its
	// exit code. Used by the database import and export.
	Pipe func(args []string, stdin io.Reader, stdout io.Writer) int
	// ConfigDir holds the files bothy writes for itself (the proxy's
	// compose file).
	ConfigDir string
	// BackupDir is where db-import backs up the database before wiping it.
	// The system temp folder, so the OS clears old backups away.
	BackupDir string
	// Mkcert runs mkcert; nil when it isn't installed.
	Mkcert func(args ...string) error
	// Npm runs npm on this machine (not in a container) and returns its
	// exit code; nil when it isn't installed. Used by assets and watch.
	Npm func(args ...string) int
	// Cloudflared runs cloudflared attached to the terminal and returns its
	// exit code; nil when it isn't installed. Used by cshare.
	Cloudflared func(args ...string) int
	// Git runs git in the app folder, saying nothing, and returns its exit
	// code; nil when it isn't installed. Used to check a dump is ignored.
	Git func(args ...string) int
	// LanAddress returns this machine's address on the local network, which
	// info shows for ports open to the network; nil or "" means 127.0.0.1.
	LanAddress func() string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// ReleaseURL is the GitHub API address of the latest release; empty
	// skips the version check.
	ReleaseURL string
	// Exe is the path of the running binary, which self-update replaces.
	Exe string
	// TryBinary runs a freshly installed binary once to check it works.
	TryBinary func(path string) error
	// Skills is the built-in claude/ folder; nil when there is none.
	Skills fs.FS
	// ClaudeDir is where install-skills puts the skills (~/.claude).
	ClaudeDir string
	// GOOS is the operating system bothy runs on (runtime.GOOS). bothy cargo
	// sandboxes cargo only on macOS ("darwin").
	GOOS string
	// CargoPath is cargo's path; "" when it isn't on PATH.
	CargoPath string
	// HasCargoAudit reports whether cargo-audit is installed; nil skips the
	// check bothy cargo audit makes first.
	HasCargoAudit func() bool
	// SandboxExec is macOS's /usr/bin/sandbox-exec; "" when it is missing.
	SandboxExec string
	// Host runs a program on this machine in the app folder, attached to the
	// terminal, with env as its whole environment, and returns its exit code.
	// Used by bothy cargo.
	Host func(env []string, name string, args ...string) int
	// Quiet runs a program on this machine in the app folder, with env as its
	// whole environment, discarding what it prints, and returns its exit
	// code; nil skips the question. bothy artisan uses it to ask a Rust app
	// whether it has a make: command.
	Quiet func(env []string, name string, args ...string) int
	// XcodeDir returns the developer tools folder the linker reads from (the
	// Xcode app or the Command Line Tools); nil means /usr.
	XcodeDir func() string
	// PortFree reports whether nothing on this machine is listening on a
	// port; nil means every port is free. start uses it to pick the port a
	// Laravel for Rust app listens on.
	PortFree func(port int) bool
	// LanOpen reports whether something on this machine answers on a port at
	// its local network address, as a Rust app started with --lan does; nil
	// means nothing does.
	LanOpen func(port int) bool
	// RouteStatus asks the bothy proxy for https://host/ and returns the HTTP
	// status; nil skips the check start makes for a Rust app's route.
	RouteStatus func(host string) (int, error)
	// Sleep pauses between those checks; nil means time.Sleep.
	Sleep func(time.Duration)
	// Launch starts a program in the background, detached from the terminal,
	// in the app folder, with env as its whole environment and its output
	// going to the file at logPath. It returns a function that reports
	// whether the program is still running. start uses it to run a Rust app.
	Launch func(env []string, logPath, name string, args ...string) (running func() bool, err error)
	// Pgrep returns the ids of the processes running exactly the program at
	// path, with no arguments; nil means none.
	Pgrep func(path string) []int
	// Terminate asks a process to stop (SIGTERM).
	Terminate func(pid int) error

	dryRun bool
	// watching is set by bothy watch in a Rust app, so a failed build says to
	// save again, not to run bothy start.
	watching bool
	// noSandbox is --no-sandbox: this command runs cargo and a Rust app's
	// program without the macOS sandbox.
	noSandbox bool
	// bind is what start or rebuild set BOTHY_BIND to; "" for other commands.
	bind string
	// port is what start or rebuild set SERVER_PORT to for a Laravel for Rust
	// app; 0 for a PHP app and for other commands.
	port int
}

type command struct {
	name     string
	usage    string
	summary  string
	needFile bool
	run      func(a *App, args []string) int
}

var commands []command

func init() {
	commands = []command{
		{"start", "[--lan]", "start the app's stack (--lan opens it to the network)", true, cmdStart},
		{"stop", "", "stop the app's stack", true, cmdStop},
		{"info", "", "show the app's addresses and ports", true, cmdInfo},
		{"logs", "[args]", "show the stack's logs (docker compose logs), e.g. bothy logs -f appserver", true, cmdLogs},
		{"rebuild", "[--lan]", "stop, rebuild with fresh base images, start (keeps the data)", true, cmdRebuild},
		{"destroy", "", "stop and delete the app's volumes, including the database (asks first)", true, cmdDestroy},
		{"artisan", "<args>", "run php artisan in the app container (a Rust app: one of the app's own commands)", true, cmdArtisan},
		{"tinker", "", "open tinker", true, cmdTinker},
		{"composer", "<args>", "run composer in the app container", true, cmdComposer},
		{"cargo", "<args>", "run cargo on this machine in a macOS sandbox (Laravel for Rust apps)", false, cmdCargo},
		{"test", "[args]", "run the tests", true, cmdTest},
		{"testf", "<filter> [args]", "run the tests matching a filter", true, cmdTestf},
		{"pest", "[args]", "run vendor/bin/pest in the app container", true, cmdPest},
		{"lint", "[args]", "run pint in the app container (fixes files; --test only checks); a Rust app: cargo fmt", true, cmdLint},
		{"pint", "[args]", "same as lint", true, cmdLint},
		{"audit", "[args]", "check the app's dependencies for known security problems (composer audit; a Rust app: cargo audit)", true, cmdAudit},
		{"ci", "", "run the team's usual CI checks: env keys, stray dd/dump, composer audit, pint, tests on MariaDB (a Rust app: dbg!, cargo audit, fmt, clippy)", true, cmdCi},
		{"mfs", "[args]", "wipe the database: migrate:fresh, seeding with TestDataSeeder (or --seeder=X; a Rust app: test_data)", true, cmdMfs},
		{"horizon", "", "run horizon in the foreground (ctrl-c to stop); in a Rust app, its queue worker", true, cmdHorizon},
		{"assets", "", "npm run build on this machine, once", true, cmdAssets},
		{"watch", "[--every N]", "npm run build on this machine, again whenever resources/ changes", true, cmdWatch},
		{"cshare", "[email...]", "put the app on a public Cloudflare address until ctrl-c (emails limit who can open it)", true, cmdCshare},
		{"shell", "", "open a shell in the app container", true, cmdShell},
		{"ssh", "", "same as shell", true, cmdShell},
		{"mysql", "", "open a mariadb client on the app's database, as root", true, cmdMysql},
		{"database", "", "same as mysql", true, cmdMysql},
		{"db-import", "<file>", "back up and wipe the database, then load a .sql or .sql.gz dump", true, cmdDbImport},
		{"db-export", "[file]", "dump the database (default <folder>-<time>.sql.gz)", true, cmdDbExport},
		{"ls", "", "list running bothy projects", false, cmdLs},
		{"poweroff", "", "stop every running bothy project", false, cmdPoweroff},
		{"volumes", "", "list every bothy volume and its size, running or not", false, cmdVolumes},
		{"version", "", "print the version and say if a newer release is out", false, cmdVersion},
		{"self-update", "[--check] [--yes]", "replace bothy with the latest release", false, cmdSelfUpdate},
		{"install-skills", "[--all] [--dry-run] [--force] [--dir D]", "install the Claude Code skill for this bothy (--all adds the lando migration skill)", false, cmdInstallSkills},
		{"help", "", "show this help", false, cmdHelp},
	}
}

// Main is the real entry point: it wires App to docker and the terminal.
// skills is the built-in claude/ folder.
func Main(args []string, skills fs.FS) int {
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bothy: %v\n", err)
		return 1
	}
	config, err := os.UserConfigDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "bothy: %v\n", err)
		return 1
	}
	a := &App{
		Dir:           dir,
		Interactive:   isTerminal(os.Stdin) && isTerminal(os.Stdout),
		Stdin:         os.Stdin,
		Stdout:        os.Stdout,
		Stderr:        os.Stderr,
		Run:           runDocker,
		Output:        outputDocker,
		Pipe:          pipeDocker,
		ConfigDir:     filepath.Join(config, "bothy"),
		BackupDir:     os.TempDir(),
		Mkcert:        findMkcert(),
		Npm:           findNpm(dir),
		Cloudflared:   findCloudflared(),
		Git:           findGit(dir),
		LanAddress:    findLanAddress,
		ReleaseURL:    LatestReleaseAPI,
		Exe:           executable(),
		TryBinary:     tryBinary,
		Skills:        skills,
		ClaudeDir:     DefaultClaudeDir(),
		GOOS:          runtime.GOOS,
		CargoPath:     findCargo(),
		HasCargoAudit: findCargoAudit,
		SandboxExec:   findSandboxExec(),
		Host:          runHost(dir),
		Quiet:         runQuiet(dir),
		XcodeDir:      findXcodeDir,
		PortFree:      portFree,
		LanOpen:       lanOpen,
		RouteStatus:   routeStatus,
		Launch:        launch(dir),
		Pgrep:         pgrep,
		Terminate:     terminate,
	}
	return a.Main(args)
}

// Main parses the global flags and dispatches to a command.
func (a *App) Main(args []string) int {
	fs := flag.NewFlagSet("bothy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun := fs.Bool("dry-run", false, "print the docker commands instead of running them")
	noSandbox := fs.Bool("no-sandbox", false, "run cargo and a Rust app's program without the macOS sandbox, for this command")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			a.printHelp()
			return 0
		}
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return exitUsage
	}
	// The way out when a new Laravel for Rust needs something the rules don't
	// allow yet. It is for a developer who has seen what failed, so it needs
	// a terminal: an agent would reach for it at the first refusal.
	if *noSandbox {
		if !a.Interactive {
			fmt.Fprintln(a.Stderr, "bothy: --no-sandbox needs a terminal: it is for a developer to use by hand, one command at a time")
			return 1
		}
		a.noSandbox = true
	}
	if *dryRun {
		a.dryRun = true
		a.Run = func(args []string) int {
			line := append([]string{"docker"}, args...)
			if a.port != 0 {
				line = append([]string{fmt.Sprintf("%s=%d", portEnv, a.port)}, line...)
			}
			if a.bind != "" {
				line = append([]string{bindEnv + "=" + a.bind}, line...)
			}
			fmt.Fprintln(a.Stdout, shellJoin(line))
			return 0
		}
	}

	rest := fs.Args()
	if len(rest) == 0 {
		a.printHelp()
		return exitUsage
	}
	name, cmdArgs := rest[0], rest[1:]
	for _, c := range commands {
		if c.name != name {
			continue
		}
		if !passesArgs[c.name] && slices.ContainsFunc(cmdArgs, isHelpFlag) {
			fmt.Fprintf(a.Stdout, "Usage: bothy %s\n\n%s\n", strings.TrimSpace(c.name+" "+c.usage), c.summary)
			return 0
		}
		if c.needFile && !a.hasComposeFile() {
			fmt.Fprintf(a.Stderr, "bothy: no %s in %s\n", ComposeFile, a.Dir)
			return exitNotFound
		}
		if instead, ok := phpOnly[c.name]; ok && a.isRustApp() {
			fmt.Fprintf(a.Stderr, "bothy: %s\n", instead)
			return 1
		}
		return c.run(a, cmdArgs)
	}
	fmt.Fprintf(a.Stderr, "bothy: unknown command %q (run 'bothy help')\n", name)
	return exitUsage
}

// passesArgs are the commands whose arguments go on to another program, so
// --help there is that program's: bothy pest --help lists Pest's flags, and
// bothy artisan migrate --help explains migrate. Every other command answers
// --help or -h itself, with its line from the help.
var passesArgs = map[string]bool{
	"artisan": true, "tinker": true, "composer": true, "cargo": true, "test": true, "testf": true,
	"pest": true, "lint": true, "pint": true, "mfs": true, "horizon": true, "logs": true, "audit": true,
}

func isHelpFlag(s string) bool { return s == "--help" || s == "-h" }

func (a *App) hasComposeFile() bool {
	info, err := os.Stat(a.Dir + string(os.PathSeparator) + ComposeFile)
	return err == nil && !info.IsDir()
}

// askYes prints question with a [y/N] prompt and reports whether the answer
// was y or yes. Anything else, including no answer, is no.
func (a *App) askYes(question string) bool {
	fmt.Fprint(a.Stdout, question+" [y/N] ")
	answer, _ := bufio.NewReader(a.Stdin).ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(answer))
	return ans == "y" || ans == "yes"
}

func (a *App) usageError(format string, args ...any) int {
	fmt.Fprintf(a.Stderr, "bothy: "+format+"\n", args...)
	return exitUsage
}

func (a *App) printHelp() {
	fmt.Fprintf(a.Stdout, "bothy runs docker compose for the app in the current folder (it needs %s there).\n\n", ComposeFile)
	fmt.Fprintln(a.Stdout, "Usage: bothy [--dry-run] [--no-sandbox] <command> [args]")
	fmt.Fprintln(a.Stdout)
	width := 0
	for _, c := range commands {
		width = max(width, len(strings.TrimSpace(c.name+" "+c.usage)))
	}
	for _, c := range commands {
		fmt.Fprintf(a.Stdout, "  %-*s  %s\n", width, strings.TrimSpace(c.name+" "+c.usage), c.summary)
	}
	fmt.Fprintln(a.Stdout)
	fmt.Fprintln(a.Stdout, "--dry-run prints the docker commands instead of running them.")
	fmt.Fprintln(a.Stdout, "--no-sandbox runs cargo and a Rust app's program without the macOS sandbox, for this command. It needs a terminal.")
	fmt.Fprintln(a.Stdout, "bothy <command> --help shows that command's line. For a command that passes its arguments on (artisan, composer, cargo, pest ...), --help goes to that program.")
}

func cmdHelp(a *App, _ []string) int {
	a.printHelp()
	return 0
}

// executable is the real path of the running binary, symlinks resolved, or
// "" if it can't be found.
func executable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real
	}
	return exe
}

// shellJoin renders args as a command line a person could paste.
func shellJoin(args []string) string {
	out := make([]string, len(args))
	for i, s := range args {
		if s == "" || strings.ContainsAny(s, " \t\n'\"\\$`*?[]{}()<>|&;#~") {
			s = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
		out[i] = s
	}
	return strings.Join(out, " ")
}
