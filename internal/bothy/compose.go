package bothy

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	appService = "appserver"
	// the team's seeder for development data. A Rust app's seeder is a
	// function, named as one.
	seeder     = "TestDataSeeder"
	rustSeeder = "test_data"
)

// compose prefixes args with the dev compose file.
func compose(args ...string) []string {
	return append([]string{"compose", "-f", ComposeFile}, args...)
}

// noTTY returns -T when there is no terminal, so agents and scripts work.
func (a *App) noTTY() []string {
	if a.Interactive {
		return nil
	}
	return []string{"-T"}
}

// inApp builds `compose exec appserver <args>`.
func (a *App) inApp(args ...string) []string {
	x := append([]string{"exec"}, a.noTTY()...)
	x = append(x, appService)
	return compose(append(x, args...)...)
}

func (a *App) artisan(args ...string) []string {
	return a.inApp(append([]string{"php", "artisan"}, args...)...)
}

// BOTHY_BIND is the host address an app's compose.dev.yml publishes its app
// server and mail catcher on: "${BOTHY_BIND:-127.0.0.1}::6060".
const (
	bindEnv  = "BOTHY_BIND"
	loopback = "127.0.0.1"
	anyAddr  = "0.0.0.0"
)

// parseLan reads the one flag start and rebuild take, --lan, and sets
// BOTHY_BIND for compose: 0.0.0.0 with --lan, 127.0.0.1 without. bothy always
// sets it, so a value left in the shell or the app's .env can't open the app
// to the network without the developer asking each time.
func (a *App) parseLan(name string, args []string) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	lan := fs.Bool("lan", false, "open the app server and mail catcher to the network")
	if err := fs.Parse(args); err != nil {
		return a.usageError("%s: %v", name, err)
	}
	if fs.NArg() > 0 {
		return a.usageError("%s takes no arguments, only --lan", name)
	}
	a.bind = loopback
	if *lan {
		a.bind = anyAddr
	}
	if err := os.Setenv(bindEnv, a.bind); err != nil {
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return 1
	}
	return 0
}

func cmdStart(a *App, args []string) int {
	if code := a.parseLan("start", args); code != 0 {
		return code
	}
	if a.isRustApp() {
		if code := a.prepareRust(); code != 0 {
			return code
		}
	}
	if code := a.ensureProxy(); code != 0 {
		return code
	}
	up := compose("up", "-d", "--build", "--remove-orphans")
	if a.port != 0 {
		// a Rust app is started straight after, and needs its database ready
		up = append(up, "--wait")
	}
	if code := a.Run(up); code != 0 || a.dryRun {
		return a.dryRunApp(code)
	}
	if a.port != 0 {
		if code := a.runApp(); code != 0 {
			return code
		}
	}
	return a.started()
}

func cmdStop(a *App, args []string) int {
	if len(args) > 0 {
		return a.usageError("stop takes no arguments")
	}
	if code := a.stopAppIn(a.Dir); code != 0 {
		return code
	}
	return a.Run(compose("down", "--remove-orphans"))
}

// runAll runs each docker command in turn, stopping at the first failure.
func (a *App) runAll(cmds ...[]string) int {
	for _, c := range cmds {
		if code := a.Run(c); code != 0 {
			return code
		}
	}
	return 0
}

func cmdRebuild(a *App, args []string) int {
	if code := a.parseLan("rebuild", args); code != 0 {
		return code
	}
	if code := a.stopAppIn(a.Dir); code != 0 {
		return code
	}
	if code := a.runAll(compose("down", "--remove-orphans"), compose("build", "--pull")); code != 0 {
		return code
	}
	// after the down, so a Rust app's port is picked afresh
	if a.isRustApp() {
		if code := a.prepareRust(); code != 0 {
			return code
		}
	}
	if code := a.ensureProxy(); code != 0 {
		return code
	}
	up := compose("up", "-d", "--remove-orphans")
	if a.port != 0 {
		up = append(up, "--wait")
	}
	if code := a.Run(up); code != 0 || a.dryRun {
		return a.dryRunApp(code)
	}
	if a.port != 0 {
		if code := a.runApp(); code != 0 {
			return code
		}
	}
	return a.started()
}

func cmdDestroy(a *App, args []string) int {
	if len(args) > 0 {
		return a.usageError("destroy takes no arguments")
	}
	if !a.dryRun {
		if !a.Interactive {
			fmt.Fprintln(a.Stderr, "bothy: destroy asks before deleting anything, so it needs a terminal")
			return 1
		}
		if !a.askYes(fmt.Sprintf("This stops %s and deletes its volumes, including the database. Are you sure?", filepath.Base(a.Dir))) {
			fmt.Fprintln(a.Stdout, "Nothing deleted.")
			return 1
		}
	}
	if code := a.stopAppIn(a.Dir); code != 0 {
		return code
	}
	return a.Run(compose("down", "-v", "--remove-orphans"))
}

func cmdArtisan(a *App, args []string) int {
	if a.isRustApp() {
		return a.rustArtisan(args)
	}
	return a.Run(a.artisan(args...))
}

func cmdTinker(a *App, args []string) int {
	return a.Run(a.artisan(append([]string{"tinker"}, args...)...))
}

func cmdComposer(a *App, args []string) int {
	return a.Run(a.inApp(append([]string{"composer"}, args...)...))
}

// refuseCachedConfig stops a test run when Laravel has a cached config. With
// one, Laravel ignores the environment, phpunit.xml's settings included, so
// the tests would run against whatever database was cached, usually the
// developer's own, and wipe it.
func (a *App) refuseCachedConfig() int {
	if a.dryRun || !fileExists(filepath.Join(a.Dir, "bootstrap", "cache", "config.php")) {
		return 0
	}
	fmt.Fprintln(a.Stderr, "bothy: Laravel's config is cached (bootstrap/cache/config.php), so the tests would ignore their own database settings and could wipe your database. Run `bothy artisan config:clear` first.")
	return 1
}

func cmdTest(a *App, args []string) int {
	if a.isRustApp() {
		return a.rustTest(args)
	}
	if code := a.refuseCachedConfig(); code != 0 {
		return code
	}
	return a.Run(a.artisan(append([]string{"test"}, args...)...))
}

func cmdTestf(a *App, args []string) int {
	if len(args) == 0 {
		return a.usageError("testf needs a filter, e.g. bothy testf UserTest")
	}
	if a.isRustApp() {
		// cargo test takes the filter as its first argument
		return a.rustTest(args)
	}
	if code := a.refuseCachedConfig(); code != 0 {
		return code
	}
	return a.Run(a.artisan(append([]string{"test", "--filter", args[0]}, args[1:]...)...))
}

// hasVendorBin reports whether the app has installed a composer binary.
func (a *App) hasVendorBin(name string) bool {
	return fileExists(filepath.Join(a.Dir, "vendor", "bin", name))
}

// pintMissing is what lint and ci say about an app without Pint. bothy
// doesn't fall back to php-cs-fixer: an app still on it should move to Pint.
const pintMissing = "Pint isn't installed (no vendor/bin/pint). Migrate to Pint if possible (bothy composer require --dev laravel/pint)."

// cmdPest runs Pest itself, so its own flags and --help work, which
// `artisan test` doesn't pass on.
func cmdPest(a *App, args []string) int {
	if code := a.refuseCachedConfig(); code != 0 {
		return code
	}
	if !a.hasVendorBin("pest") {
		fmt.Fprintln(a.Stderr, "bothy: Pest isn't installed (no vendor/bin/pest). `bothy test` runs the tests through artisan instead.")
		return 1
	}
	return a.Run(a.inApp(append([]string{"php", "vendor/bin/pest"}, args...)...))
}

// cmdLint runs Pint, which fixes the code's style. In a Rust app the same job
// is cargo fmt's: Pint's --test, which only checks, is fmt's --check, and
// --dirty (only changed files) has no equivalent.
func cmdLint(a *App, args []string) int {
	if a.isRustApp() {
		fmtArgs := []string{"fmt"}
		for _, s := range args {
			switch s {
			case "--test":
				s = "--check"
			case "--dirty":
				return a.usageError("cargo fmt can't format only the changed files, as Pint's --dirty does. bothy lint formats the whole app, and bothy lint --test only checks it.")
			}
			fmtArgs = append(fmtArgs, s)
		}
		return cmdCargo(a, fmtArgs)
	}
	if !a.hasVendorBin("pint") {
		fmt.Fprintln(a.Stderr, "bothy: "+pintMissing)
		return 1
	}
	return a.Run(a.inApp(append([]string{"php", "vendor/bin/pint"}, args...)...))
}

// cmdMfs runs migrate:fresh and seeds with TestDataSeeder (test_data in a
// Rust app). Its arguments go to migrate:fresh, so
// `bothy mfs --seeder=OtherSeeder` seeds with another.
func cmdMfs(a *App, args []string) int {
	x := []string{"migrate:fresh", "--seed"}
	if !hasSeeder(args) {
		name := seeder
		if a.isRustApp() {
			name = rustSeeder
		}
		x = append(x, "--seeder="+name)
	}
	return cmdArtisan(a, append(x, args...))
}

// hasSeeder reports whether args choose a seeder, as --seeder=X or --seeder X.
func hasSeeder(args []string) bool {
	for _, s := range args {
		if s == "--seeder" || strings.HasPrefix(s, "--seeder=") {
			return true
		}
	}
	return false
}

// cmdHorizon runs the queue worker in the foreground: Horizon, or in a Rust
// app the app's own queue:work.
func cmdHorizon(a *App, args []string) int {
	if a.isRustApp() {
		return a.rustArtisan(append([]string{"queue:work"}, args...))
	}
	return a.Run(a.artisan(append([]string{"horizon"}, args...)...))
}

// cmdLogs passes its arguments straight to `compose logs`, so
// `bothy logs -f appserver` follows one service and plain `bothy logs`
// prints what every service has logged so far.
func cmdLogs(a *App, args []string) int {
	if a.isRustApp() {
		return a.rustLogs(args)
	}
	return a.Run(compose(append([]string{"logs"}, args...)...))
}

func cmdShell(a *App, args []string) int {
	if len(args) > 0 {
		return a.usageError("shell takes no arguments")
	}
	return a.Run(a.inApp("bash"))
}
