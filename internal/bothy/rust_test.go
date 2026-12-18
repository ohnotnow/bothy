package bothy

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// signpostPs is `docker compose ps --format json` for a Rust app whose
// signpost points at port.
func signpostPs(port string) []byte {
	return []byte(`{"Service":"appserver","Labels":"traefik.enable=true,traefik.http.routers.app.rule=Host(` + "`app.bothy.localhost`" + `),traefik.http.services.app.loadbalancer.server.url=http://host.docker.internal:` + port + `","Publishers":[]}` + "\n" +
		`{"Service":"database","Labels":"","Publishers":[{"URL":"127.0.0.1","TargetPort":3306,"PublishedPort":52011}]}` + "\n")
}

// rustFakes records what a rustApp did on the Mac instead of doing it.
type rustFakes struct {
	cargo      [][]string // each cargo call's arguments, after cargo's path
	buildCode  int        // what cargo build exits with
	launched   bool
	launchEnv  []string
	launchLog  string
	launchArgs []string // the program started and its arguments
	dies       bool     // the app exits as soon as it starts
	pids       []int    // what pgrep finds, until terminated
	terminated []int
}

// rustApp is fakeApp in a Laravel for Rust app folder on a Mac, with fakes
// for cargo, the app's launch and pgrep, every port free until the app is
// launched, no pauses, and SERVER_PORT put back when the test ends.
func rustApp(t *testing.T) (*App, *[][]string, *rustFakes) {
	t.Helper()
	t.Setenv(portEnv, "")
	a, calls, _, _ := fakeApp(t, true)
	writeFile(t, filepath.Join(a.Dir, "Cargo.toml"), "[package]\nauthors = [\"x\"]\nname = \"app\"\n\n[lib]\nname = \"other\"\n")
	f := &rustFakes{}
	a.GOOS = "darwin"
	a.CargoPath = "/opt/homebrew/bin/cargo"
	a.SandboxExec = "/usr/bin/sandbox-exec"
	a.XcodeDir = func() string { return "/Applications/Xcode.app" }
	a.Host = func(_ []string, _ string, args ...string) int {
		cargo := args[slices.Index(args, a.CargoPath)+1:]
		f.cargo = append(f.cargo, cargo)
		if cargo[0] != "build" {
			return 0
		}
		if f.buildCode == 0 {
			writeFile(t, filepath.Join(a.Dir, "target", "debug", "app"), "program")
		}
		return f.buildCode
	}
	a.Launch = func(env []string, logPath, name string, args ...string) (func() bool, error) {
		f.launched, f.launchEnv, f.launchLog = true, env, logPath
		f.launchArgs = append([]string{name}, args...)
		writeFile(t, logPath, "the app's last words\n")
		return func() bool { return !f.dies }, nil
	}
	a.Pgrep = func(string) []int { return f.pids }
	a.Terminate = func(pid int) error {
		f.terminated = append(f.terminated, pid)
		f.pids = nil
		return nil
	}
	a.PortFree = func(int) bool { return !f.launched }
	a.Sleep = func(time.Duration) {}
	return a, calls, f
}

func errText(a *App) string { return a.Stderr.(interface{ String() string }).String() }
func outText(a *App) string { return a.Stdout.(interface{ String() string }).String() }

func TestSignpostPort(t *testing.T) {
	if got := signpostPort(signpostPs("8123")); got != 8123 {
		t.Errorf("got %d, want 8123", got)
	}
	if got := signpostPort([]byte(`{"Service":"appserver","Labels":"traefik.http.services.app.loadbalancer.server.port=6060"}`)); got != 0 {
		t.Errorf("a PHP app server: got %d, want 0", got)
	}
}

func TestRustStartPicksPort8000(t *testing.T) {
	a, calls, _ := rustApp(t)
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if got := os.Getenv(portEnv); got != "8000" {
		t.Errorf("%s=%q, want 8000", portEnv, got)
	}
	if len(*calls) != 1 || strings.Join((*calls)[0], " ") != "compose -f compose.dev.yml up -d --build --remove-orphans --wait" {
		t.Errorf("calls: %q", *calls)
	}
}

func TestRustStartSkipsPortsInUse(t *testing.T) {
	a, _, f := rustApp(t)
	a.PortFree = func(port int) bool { return port >= 8002 && !f.launched }
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := os.Getenv(portEnv); got != "8002" {
		t.Errorf("%s=%q, want 8002", portEnv, got)
	}
}

func TestRustStartWithNoFreePort(t *testing.T) {
	a, calls, _ := rustApp(t)
	a.PortFree = func(int) bool { return false }
	if code := a.Main(words("start")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if len(*calls) != 0 {
		t.Errorf("started anyway: %q", *calls)
	}
}

// The app may be listening on the port a running signpost names, so a second
// start must not move it, even though that port is now in use.
func TestRustStartKeepsARunningSignpostsPort(t *testing.T) {
	a, _, _ := rustApp(t)
	a.Output = fakeOutput(signpostPs("8123"))
	a.PortFree = func(int) bool { return false }
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if got := os.Getenv(portEnv); got != "8123" {
		t.Errorf("%s=%q, want 8123", portEnv, got)
	}
}

func TestRustStartRefusesLan(t *testing.T) {
	for _, cmd := range []string{"start", "rebuild"} {
		a, _, _ := rustApp(t)
		if code := a.Main([]string{cmd, "--lan"}); code != 1 {
			t.Errorf("%s --lan: exit %d, want 1", cmd, code)
		}
		if !strings.Contains(errText(a), "--lan doesn't work for a Laravel for Rust app yet") {
			t.Errorf("%s --lan: stderr %q", cmd, errText(a))
		}
	}
}

func TestRustStartWaitsForTheProxysRoute(t *testing.T) {
	a, _, _ := rustApp(t)
	a.Output = fakeOutput(signpostPs("8000"))
	answers := []int{404, 404, 502}
	var asked []string
	a.RouteStatus = func(host string) (int, error) {
		asked = append(asked, host)
		return answers[len(asked)-1], nil
	}
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if len(asked) != 3 || asked[0] != "app.bothy.localhost" {
		t.Errorf("asked %q", asked)
	}
	if !strings.Contains(outText(a), "https://app.bothy.localhost  (the app runs on this Mac, on port 8000)") {
		t.Errorf("stdout %q", outText(a))
	}
}

func TestRustStartSaysWhenTheProxyHasNoRoute(t *testing.T) {
	a, _, _ := rustApp(t)
	a.Output = fakeOutput(signpostPs("8000"))
	asked := 0
	a.RouteStatus = func(string) (int, error) { asked++; return 404, nil }
	if code := a.Main(words("start")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if asked != routeTries {
		t.Errorf("asked %d times, want %d", asked, routeTries)
	}
	if !strings.Contains(errText(a), "the proxy has no route to app.bothy.localhost") {
		t.Errorf("stderr %q", errText(a))
	}
	if !strings.Contains(outText(a), "https://app.bothy.localhost") {
		t.Errorf("the addresses weren't printed: %q", outText(a))
	}
}

// A check that can't be made (no connection, a certificate this machine
// doesn't trust) is not a missing route: say so and carry on.
func TestRustStartCarriesOnWhenTheRouteCantBeChecked(t *testing.T) {
	a, _, _ := rustApp(t)
	a.Output = fakeOutput(signpostPs("8000"))
	a.RouteStatus = func(string) (int, error) { return 0, errors.New("connection refused") }
	if code := a.Main(words("start")); code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
	if !strings.Contains(errText(a), "couldn't check that the proxy has a route to app.bothy.localhost: connection refused") {
		t.Errorf("stderr %q", errText(a))
	}
}

func TestRustInfoSaysWhenTheAppIsListening(t *testing.T) {
	a, _, _ := rustApp(t)
	a.Output = fakeOutput(signpostPs("8000"))
	a.PortFree = func(int) bool { return false }
	if code := a.Main(words("info")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(outText(a), "(the app runs on this Mac, on port 8000)") {
		t.Errorf("stdout %q", outText(a))
	}
}

func TestRustRebuildPicksThePortAfterTheDown(t *testing.T) {
	a, calls, _ := rustApp(t)
	if code := a.Main(words("rebuild")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if got := os.Getenv(portEnv); got != "8000" {
		t.Errorf("%s=%q, want 8000", portEnv, got)
	}
	if len(*calls) != 3 {
		t.Errorf("calls: %q", *calls)
	}
}

func TestRustStartDryRun(t *testing.T) {
	a, _, _ := rustApp(t)
	a.Output = func([]string) ([]byte, error) {
		t.Error("a dry run asked docker something")
		return nil, nil
	}
	if code := a.Main(words("--dry-run start")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(outText(a), "BOTHY_BIND=127.0.0.1 SERVER_PORT=8000 docker compose -f compose.dev.yml up -d --build --remove-orphans") {
		t.Errorf("stdout %q", outText(a))
	}
}

// A PHP app has no port to pick and no route to wait for.
func TestPhpStartLeavesServerPortAlone(t *testing.T) {
	t.Setenv(portEnv, "")
	a, _, _, _ := fakeApp(t, true)
	a.RouteStatus = func(string) (int, error) {
		t.Error("checked a route for a PHP app")
		return 0, nil
	}
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := os.Getenv(portEnv); got != "" {
		t.Errorf("%s=%q, want it unset", portEnv, got)
	}
}

func TestPackageName(t *testing.T) {
	if got := packageName([]byte("[workspace]\nmembers = []\n")); got != "" {
		t.Errorf("a workspace: got %q", got)
	}
	if got := packageName([]byte("[lib]\nname = \"lib\"\n[package]\nedition = \"2024\"\nname=\"my-app\"\n")); got != "my-app" {
		t.Errorf("got %q, want my-app", got)
	}
}

func TestRustStartBuildsThenRunsTheAppInItsSandbox(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("GITHUB_TOKEN", "t")
	a, _, f := rustApp(t)
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if len(f.cargo) != 2 || f.cargo[0][0] != "fetch" || f.cargo[1][0] != "build" {
		t.Fatalf("cargo calls: %q", f.cargo)
	}
	project, _ := filepath.EvalSymlinks(a.Dir)
	program := filepath.Join(project, "target", "debug", "app")
	if f.launchArgs[0] != "/usr/bin/sandbox-exec" || f.launchArgs[1] != "-p" || f.launchArgs[2] != sandboxBase+sandboxRun || f.launchArgs[len(f.launchArgs)-1] != program {
		t.Errorf("launched %q", f.launchArgs)
	}
	if f.launchLog != filepath.Join(project, "target", "bothy", "app.log") {
		t.Errorf("log at %q", f.launchLog)
	}
	for name, want := range map[string]string{"SERVER_PORT": "8000", "SERVER_HOST": "127.0.0.1"} {
		if got, _ := envValue(f.launchEnv, name); got != want {
			t.Errorf("%s=%q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"OPENAI_API_KEY", "GITHUB_TOKEN", "DATABASE_URL"} {
		if _, ok := envValue(f.launchEnv, name); ok {
			t.Errorf("the app was given %s", name)
		}
	}
}

func TestRustStartGivesTheAppItsDatabase(t *testing.T) {
	a, _, f := rustApp(t)
	a.Output = func(args []string) ([]byte, error) {
		switch {
		case slices.Contains(args, "ls"):
			return []byte(proxyUp), nil
		case slices.Contains(args, "exec"):
			return []byte("laravel\napp\np@ss word\n"), nil
		}
		return signpostPs("8000"), nil
	}
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if got, _ := envValue(f.launchEnv, "DATABASE_URL"); got != "mariadb://app:p%40ss%20word@127.0.0.1:52011/laravel" {
		t.Errorf("DATABASE_URL=%q", got)
	}
	if !strings.Contains(outText(a), "The app's database is laravel on 127.0.0.1:52011") {
		t.Errorf("stdout %q", outText(a))
	}
}

func TestRustStartStopsWhenTheBuildFails(t *testing.T) {
	a, _, f := rustApp(t)
	f.buildCode = 101
	if code := a.Main(words("start")); code != 101 {
		t.Errorf("exit %d, want 101", code)
	}
	if f.launched {
		t.Error("the app was started after a failed build")
	}
	if !strings.Contains(errText(a), "the app didn't build") {
		t.Errorf("stderr %q", errText(a))
	}
}

func TestRustStartShowsTheLogWhenTheAppDiesAtOnce(t *testing.T) {
	a, _, f := rustApp(t)
	f.dies = true
	if code := a.Main(words("start")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if !strings.Contains(errText(a), "the app's last words") {
		t.Errorf("stderr %q", errText(a))
	}
}

// A second start is how a developer picks up a code change without watch:
// build first, so the old copy serves until the new one is ready.
func TestRustStartReplacesARunningApp(t *testing.T) {
	a, _, f := rustApp(t)
	f.pids = []int{42}
	a.Launch = func([]string, string, string, ...string) (func() bool, error) {
		if len(f.terminated) != 1 || len(f.cargo) != 2 {
			t.Errorf("launched with %d stopped and %d cargo calls", len(f.terminated), len(f.cargo))
		}
		f.launched = true
		return func() bool { return true }, nil
	}
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if !slices.Equal(f.terminated, []int{42}) {
		t.Errorf("terminated %v", f.terminated)
	}
}

func TestRustStopStopsTheAppFirst(t *testing.T) {
	for _, cmd := range []string{"stop", "rebuild"} {
		a, calls, f := rustApp(t)
		f.pids = []int{42}
		a.Terminate = func(pid int) error {
			if len(*calls) != 0 {
				t.Errorf("%s: docker ran before the app was stopped: %q", cmd, *calls)
			}
			f.terminated, f.pids = append(f.terminated, pid), nil
			return nil
		}
		if code := a.Main(words(cmd)); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", cmd, code, errText(a))
		}
		if !slices.Equal(f.terminated, []int{42}) {
			t.Errorf("%s: terminated %v", cmd, f.terminated)
		}
	}
}

func TestRustStopSaysWhenTheAppWontStop(t *testing.T) {
	a, calls, f := rustApp(t)
	f.pids = []int{42}
	a.Terminate = func(int) error { return nil }
	if code := a.Main(words("stop")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if len(*calls) != 0 {
		t.Errorf("the stack was stopped anyway: %q", *calls)
	}
}

func TestPhpStopDoesntLookForAnApp(t *testing.T) {
	a, _, _, _ := fakeApp(t, true)
	a.Pgrep = func(string) []int {
		t.Error("looked for a Rust app's process in a PHP app")
		return nil
	}
	if code := a.Main(words("stop")); code != 0 {
		t.Fatalf("exit %d", code)
	}
}
