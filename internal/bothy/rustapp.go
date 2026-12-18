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
	steps := []cargoStep{{depsRules, []string{"fetch"}}, {buildRules, []string{"build"}}}
	if code := a.runCargo(steps); code != 0 {
		fmt.Fprintln(a.Stderr, "bothy: the app didn't build, so it isn't running. Its database is up. Fix the error and run bothy start again.")
		return code
	}
	binary, err := appProgram(a.Dir)
	if err == nil && !fileExists(binary) {
		err = fmt.Errorf("cargo build made no program at %s", binary)
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return 1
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
	params, _, err := a.sandboxParams(tmp)
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: setting up the sandbox: %v\n", err)
		return 1
	}
	// the same short list of variables cargo gets, so keys in the developer's
	// shell don't reach the app: its settings belong in .env
	env := append(cargoEnv(os.Environ()), "TMPDIR="+tmp+"/", fmt.Sprintf("%s=%d", portEnv, a.port), "SERVER_HOST="+loopback)
	if dbURL, where := a.databaseURL(); dbURL != "" {
		env = append(env, "DATABASE_URL="+dbURL)
		fmt.Fprintf(a.Stdout, "The app's database is %s (bothy sets DATABASE_URL, whatever .env says)\n", where)
	}
	name, args := binary, []string(nil)
	switch {
	case a.GOOS != "darwin":
		fmt.Fprintln(a.Stderr, "bothy: the sandbox is macOS only, so the app runs unsandboxed here")
	case a.SandboxExec == "":
		fmt.Fprintln(a.Stderr, "bothy: /usr/bin/sandbox-exec is missing, so bothy won't run the app without its sandbox")
		return 1
	default:
		name = a.SandboxExec
		args = append(append([]string{"-p", sandboxBase + sandboxRun}, params...), binary)
	}
	logPath := filepath.Join(dir, "app.log")
	running, err := a.Launch(env, logPath, name, args...)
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
			fmt.Fprintf(a.Stdout, "The app is running. Its output is in %s\n", logPath)
			return 0
		}
		a.sleep(appWait)
	}
	fmt.Fprintf(a.Stderr, "bothy: the app started, but nothing is listening on port %d yet. Its output is in %s\n", a.port, logPath)
	return 1
}

// databaseURL is the address of the app's database as the app, out on the
// Mac, reaches it: the database container's own login and the port Docker
// published for it. where is the same for a person to read. Both are ""
// when the stack has no database with a published port.
func (a *App) databaseURL() (dbURL, where string) {
	ps, _, ok := a.composePs()
	i := slices.IndexFunc(ps, func(p published) bool { return p.Service == dbService && p.Target == 3306 })
	if !ok || i < 0 {
		return "", ""
	}
	db, user, password, ok := a.dbLogin()
	if !ok {
		return "", ""
	}
	u := url.URL{Scheme: "mariadb", User: url.User(user), Host: net.JoinHostPort(loopback, strconv.Itoa(ps[i].Port)), Path: "/" + db}
	if password != "" {
		u.User = url.UserPassword(user, password)
	}
	return u.String(), fmt.Sprintf("%s on %s", db, u.Host)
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
