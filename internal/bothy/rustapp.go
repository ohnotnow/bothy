package bothy

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Running a Laravel for Rust app. start builds it with cargo, under the same
// strict rules as bothy cargo build, then starts the program cargo made in
// the background, under rules of its own (sandbox/run.sb), and returns once
// it is listening. bothy keeps no note of it: stop finds it again by asking
// the machine which processes are running that program.
const (
	// appDir is bothy's own folder inside the app's target folder: the
	// running app's output (app.log) and its temp folder.
	appDir = "bothy"
	// how long start waits for the app to listen, and stop for it to go
	appTries  = 120
	stopTries = 40
	appWait   = 250 * time.Millisecond
)

// appProgram returns the program cargo builds for the app in dir:
// target/debug/<the package's name>.
func appProgram(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "Cargo.toml"))
	if err != nil {
		return "", err
	}
	name := packageName(data)
	if name == "" {
		return "", errors.New("no [package] name in Cargo.toml (bothy runs one app per folder, not a workspace)")
	}
	return filepath.Join(realPath(dir), "target", "debug", name), nil
}

var nameLine = regexp.MustCompile(`^name\s*=\s*"([^"]+)"`)

// packageName finds name = "..." in the [package] section of a Cargo.toml.
func packageName(cargoToml []byte) string {
	inPackage := false
	sc := bufio.NewScanner(bytes.NewReader(cargoToml))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			inPackage = line == "[package]"
			continue
		}
		if m := nameLine.FindStringSubmatch(line); inPackage && m != nil {
			return m[1]
		}
	}
	return ""
}

// dryRunApp adds to a dry run of start or rebuild what follows the docker
// commands for a Rust app.
func (a *App) dryRunApp(code int) int {
	if a.dryRun && a.port != 0 && code == 0 {
		fmt.Fprintln(a.Stdout, "# then, on this machine, in bothy's sandbox: cargo fetch, cargo build, and the app started in the background")
	}
	return code
}

// runApp builds the Rust app and starts it in the background on a.port,
// stopping a copy that is already running. It returns once the app is
// listening.
func (a *App) runApp() int {
	fmt.Fprintln(a.Stdout, "\nBuilding the app (cargo build, in bothy's sandbox)")
	binary, code := a.buildApp()
	if code != 0 {
		state, next := "so it isn't running. Its database is up", "run bothy start again"
		if program, err := appProgram(a.Dir); err == nil && a.Pgrep != nil && len(a.Pgrep(program)) > 0 {
			state = "so the copy that is running is still the old build"
		}
		if a.watching {
			next = "save it: bothy watch will build again"
		}
		fmt.Fprintf(a.Stderr, "bothy: the app didn't build, %s. Fix the error and %s.\n", state, next)
		return code
	}
	if code := a.stopProgram(binary); code != 0 {
		return code
	}

	dir := filepath.Join(filepath.Dir(filepath.Dir(binary)), appDir)
	tmp := filepath.Join(dir, "tmp")
	os.RemoveAll(tmp) // the last run's
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return 1
	}
	services, where := a.serviceEnv()
	// with --lan the app listens on every address of this Mac, not 127.0.0.1
	rules, host := sandboxRun, loopback
	if a.bind == anyAddr {
		rules, host = sandboxRun+sandboxLan, anyAddr
	}
	env, argv, code := a.sandboxedApp(rules, binary, tmp, services)
	if code != 0 {
		return code
	}
	env = append(env, fmt.Sprintf("%s=%d", portEnv, a.port), "SERVER_HOST="+host)
	if where != "" {
		fmt.Fprintf(a.Stdout, "The app's database is %s (bothy sets DATABASE_URL, whatever .env says)\n", where)
	}
	if others := envNames(services, "DATABASE_URL"); len(others) > 0 {
		fmt.Fprintf(a.Stdout, "bothy also sets %s, from the ports Docker published\n", strings.Join(others, ", "))
	}
	logPath := filepath.Join(dir, "app.log")
	running, err := a.Launch(env, logPath, argv[0], argv[1:]...)
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: starting the app: %v\n", err)
		return 1
	}
	for i := 0; i < appTries; i++ {
		if !running() {
			fmt.Fprintf(a.Stderr, "bothy: the app stopped as soon as it started. The end of its output (%s):\n%s", logPath, logTail(logPath))
			return 1
		}
		if a.PortFree != nil && !a.PortFree(a.port) {
			how := ""
			if host == anyAddr {
				how = ", open to the network"
			}
			if a.noSandbox {
				how += ", with no sandbox until the next bothy start or stop"
			}
			fmt.Fprintf(a.Stdout, "The app is running%s. Its output is in %s\n", how, logPath)
			return 0
		}
		a.sleep(appWait)
	}
	fmt.Fprintf(a.Stderr, "bothy: the app started, but nothing is listening on port %d yet. Its output is in %s\n", a.port, logPath)
	return 1
}

// buildApp builds the Rust app with cargo, under the same rules as bothy
// cargo build, and returns the program cargo made. When nothing has changed
// since the last build it takes a moment.
func (a *App) buildApp() (binary string, code int) {
	steps := []cargoStep{{rules: depsRules, args: []string{"fetch"}}, {rules: buildRules, args: []string{"build"}}}
	if code := a.runCargo(steps); code != 0 {
		return "", code
	}
	binary, err := appProgram(a.Dir)
	if err == nil && !fileExists(binary) {
		err = fmt.Errorf("cargo build made no program at %s", binary)
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return "", 1
	}
	return binary, 0
}

// sandboxedApp returns the environment and the command line that run the
// app's program: on a Mac under base.sb and rules, with tmp as its temp
// folder and services (from serviceEnv) telling it where its database and
// the rest are. The caller adds the program's arguments. The environment is
// the short list of variables cargo gets, so keys in the developer's shell
// don't reach the app: its settings belong in .env. An app whose signpost
// carries internetLabel also gets sandbox/internet.sb, and bothy says so.
func (a *App) sandboxedApp(rules, binary, tmp string, services []string) (env, argv []string, code int) {
	params, _, err := a.sandboxParams(tmp)
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: setting up the sandbox: %v\n", err)
		return nil, nil, 1
	}
	env = append(cargoEnv(os.Environ()), "TMPDIR="+tmp+"/")
	env = append(env, services...)
	argv = []string{binary}
	switch {
	case a.GOOS != "darwin":
		fmt.Fprintln(a.Stderr, "bothy: the sandbox is macOS only, so the app runs unsandboxed here")
	case a.noSandbox:
		fmt.Fprintln(a.Stderr, "bothy: --no-sandbox: the app's program runs without bothy's sandbox")
	case a.SandboxExec == "":
		fmt.Fprintln(a.Stderr, "bothy: /usr/bin/sandbox-exec is missing, so bothy won't run the app without its sandbox")
		return nil, nil, 1
	default:
		if a.internet() {
			rules += sandboxInternet
			fmt.Fprintf(a.Stderr, "bothy: the app can reach the internet, not this Mac only (%s, from %s at the last start)\n", internetLabel, ComposeFile)
		}
		argv = append(append([]string{a.SandboxExec, "-p", sandboxBase + rules}, params...), binary)
	}
	return env, argv, 0
}

// rustArtisan runs one of a Rust app's console commands (migrate,
// route:list, queue:work ...). They are part of the app's own program, so
// there is no separate artisan. It builds first, so the command runs the
// code as it is now, then runs the program in the foreground with the same
// database as the app start runs, under that app's rules plus
// sandbox/artisan.sb.
func (a *App) rustArtisan(args []string) int {
	binary, err := appProgram(a.Dir)
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return 1
	}
	if a.dryRun {
		fmt.Fprintf(a.Stdout, "# on this machine, in bothy's sandbox: cargo fetch, cargo build, then the app's own program\n%s\n", shellJoin(append([]string{binary}, args...)))
		return 0
	}
	services, where := a.serviceEnv()
	if where == "" {
		fmt.Fprintln(a.Stderr, "bothy: the app's database isn't running. Run bothy start first.")
		return 1
	}
	built := modTime(binary)
	if _, code := a.buildApp(); code != 0 {
		return code
	}
	if !modTime(binary).Equal(built) && a.Pgrep != nil && len(a.Pgrep(binary)) > 0 {
		fmt.Fprintln(a.Stderr, "bothy: the app was rebuilt, but the copy that is running is still the old build. bothy watch swaps it if you have one running; if not, run bothy start.")
	}
	tmp, err := os.MkdirTemp("", "bothy-app-")
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	env, argv, code := a.sandboxedApp(sandboxRun+sandboxArtisan, binary, realPath(tmp), services)
	if code != 0 {
		return code
	}
	// Developers from PHP type make:model and friends from habit. Ask the
	// program whether it has the command (its --help does nothing else), and
	// say so plainly if not. 2 is the program's exit code for a command it
	// doesn't know; anything else is left for the real run to show.
	if len(args) > 0 && strings.HasPrefix(args[0], "make:") && a.Quiet != nil {
		if a.Quiet(env, argv[0], slices.Concat(argv[1:], []string{args[0], "--help"})...) == 2 {
			fmt.Fprintf(a.Stderr, "bothy: %s is not supported by Laravel for Rust (yet)\n", args[0])
			return 1
		}
	}
	code = a.Host(env, argv[0], slices.Concat(argv[1:], args)...)
	if code != 0 && a.GOOS == "darwin" && !a.noSandbox {
		fmt.Fprintln(a.Stderr, "bothy: that ran in the app's sandbox (it can write only to storage/ and database/, and reach only this Mac). If it failed on a file or the network, the sandbox may be why, even if the message says otherwise.")
	}
	return code
}

// modTime is when the file at path last changed: the zero time if it isn't
// there.
func modTime(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// serviceEnv is what bothy tells a Rust app about the services around it.
// The app is out on the Mac, where the service names in compose.dev.yml
// mean nothing and the ports Docker publishes change with every start, so
// bothy passes the addresses itself, as the variables laravel-rust reads:
// DATABASE_URL, from the database container's own login; REDIS_URL, for a
// service publishing redis's port; AWS_ENDPOINT, for one publishing an S3
// server's; MAIL_HOST and MAIL_PORT, for one publishing a mail catcher's
// SMTP port (PHP Laravel's names, which the SMTP mailers for laravel-rust
// read). where describes the database for a person, and is "" when the
// stack has none with a published port.
func (a *App) serviceEnv() (env []string, where string) {
	ps, _, ok := a.composePs()
	if !ok {
		return nil, ""
	}
	for _, p := range ps {
		host := net.JoinHostPort(loopback, strconv.Itoa(p.Port))
		switch {
		case p.Service == dbService && p.Target == 3306:
			if db, user, password, ok := a.dbLogin(); ok {
				env = setEnv(env, "DATABASE_URL="+mariadbURL(user, password, host, db))
				where = fmt.Sprintf("%s on %s", db, host)
			}
		case p.Target == 6379:
			env = setEnv(env, "REDIS_URL=redis://"+host)
		case p.Target == 9000:
			env = setEnv(env, "AWS_ENDPOINT=http://"+host)
		case p.Target == 1025:
			env = setEnv(env, "MAIL_HOST="+loopback, "MAIL_PORT="+strconv.Itoa(p.Port))
		}
	}
	return env, where
}

// envNames lists the names of the variables in env, leaving out skip.
func envNames(env []string, skip string) []string {
	var names []string
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); name != skip {
			names = append(names, name)
		}
	}
	return names
}

// databaseHost is where the app's database listens, seen from the Mac:
// 127.0.0.1 and the port Docker published for it. "" when it isn't running.
func (a *App) databaseHost() string {
	ps, _, ok := a.composePs()
	i := slices.IndexFunc(ps, func(p published) bool { return p.Service == dbService && p.Target == 3306 })
	if !ok || i < 0 {
		return ""
	}
	return net.JoinHostPort(loopback, strconv.Itoa(ps[i].Port))
}

// mariadbURL is a DATABASE_URL for laravel-rust, with the login escaped.
func mariadbURL(user, password, host, db string) string {
	u := url.URL{Scheme: "mariadb", User: url.User(user), Host: host, Path: "/" + db}
	if password != "" {
		u.User = url.UserPassword(user, password)
	}
	return u.String()
}

// rustTest runs a Rust app's tests: cargo test, with args after it. They get
// a database of bothy's own, bothy_ci, the one bothy ci uses for a PHP app,
// through a login that can reach nothing else, so no test can touch the
// developer's data. laravel-rust runs each test in a numbered copy of the
// database it is pointed at (bothy_ci_1 ...), which that login may create.
// The test programs are built first, under the build rules; only running
// them gets .env and the network.
func (a *App) rustTest(args []string) int {
	build := append([]string{"test", "--no-run"}, args...)
	run := append([]string{"test"}, args...)
	if a.dryRun {
		fmt.Fprintf(a.Stdout, "# on this machine, in bothy's sandbox, against the %s database (yours isn't touched)\n%s\n%s\n", ciDatabase,
			shellJoin(append([]string{"cargo"}, build...)), shellJoin(append([]string{"cargo"}, run...)))
		return 0
	}
	host := a.databaseHost()
	if host == "" {
		fmt.Fprintln(a.Stderr, "bothy: the app's database isn't running. Run bothy start first.")
		return 1
	}
	if code := a.Pipe(a.inDatabase(ciSetup, true), strings.NewReader(ciSetupSQL), a.Stdout); code != 0 {
		fmt.Fprintf(a.Stderr, "bothy: couldn't make the %s test database\n", ciDatabase)
		return code
	}
	// laravel-rust marks the copies in use with lock files in the temp
	// folder, so every test run of this app shares one, under target/
	tmp := filepath.Join(realPath(a.Dir), "target", appDir, "test-tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return 1
	}
	fmt.Fprintf(a.Stdout, "The tests use the %s database on %s (yours isn't touched)\n", ciDatabase, host)
	env := []string{"DATABASE_URL=" + mariadbURL(ciDatabase, ciDatabase, host, ciDatabase), "TMPDIR=" + tmp + "/"}
	return a.runCargo([]cargoStep{
		{rules: depsRules, args: []string{"fetch"}},
		{rules: buildRules, args: build},
		{rules: testRules, args: run, env: env},
	})
}

// stopAppIn stops the Rust app in dir if dir holds one and it is running.
func (a *App) stopAppIn(dir string) int {
	if !fileExists(filepath.Join(dir, "Cargo.toml")) {
		return 0
	}
	if a.dryRun {
		fmt.Fprintln(a.Stdout, "# first, on this machine: the app is stopped, if it is running")
		return 0
	}
	binary, err := appProgram(dir)
	if err != nil {
		return 0 // nothing bothy could have started
	}
	return a.stopProgram(binary)
}

// stopProgram asks every process running the program at binary to stop,
// and waits until they have.
func (a *App) stopProgram(binary string) int {
	if a.Pgrep == nil || a.Terminate == nil {
		return 0
	}
	pids := a.Pgrep(binary)
	if len(pids) == 0 {
		return 0
	}
	fmt.Fprintln(a.Stdout, "Stopping the app")
	for _, pid := range pids {
		a.Terminate(pid)
	}
	for i := 0; i < stopTries; i++ {
		if len(a.Pgrep(binary)) == 0 {
			return 0
		}
		a.sleep(appWait)
	}
	fmt.Fprintf(a.Stderr, "bothy: the app didn't stop (process %v). Stop it yourself, then try again.\n", pids)
	return 1
}

// logTail returns the last lines of the file at path.
func logTail(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.SplitAfter(string(data), "\n")
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	return strings.Join(lines, "")
}

// launch returns a function that starts a program in the background in dir,
// in a session of its own so that closing the terminal doesn't stop it, with
// its output going to a fresh file at logPath.
func launch(dir string) func(env []string, logPath, name string, args ...string) (func() bool, error) {
	return func(env []string, logPath, name string, args ...string) (func() bool, error) {
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			return nil, err
		}
		log, err := os.Create(logPath)
		if err != nil {
			return nil, err
		}
		defer log.Close()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = env
		cmd.Stdout, cmd.Stderr = log, log
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		var exited atomic.Bool
		go func() {
			cmd.Wait()
			exited.Store(true)
		}()
		return func() bool { return !exited.Load() }, nil
	}
}

// pgrep returns the ids of the processes whose whole command line is path:
// the program itself, run with no arguments.
func pgrep(path string) []int {
	out, _ := exec.Command("pgrep", "-f", "-x", regexp.QuoteMeta(path)).Output()
	var pids []int
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func terminate(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}
