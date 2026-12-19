package bothy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
	cargoCalls []hostCall // the same calls whole, with their environment and rules
	buildCode  int        // what cargo build exits with
	launched   bool
	launchEnv  []string
	launchLog  string
	launchArgs []string   // the program started and its arguments
	ran        []hostCall // what ran in the foreground that wasn't cargo
	runCode    int        // what that exits with
	asked      []hostCall // what bothy ran quietly, to ask the app something
	askCode    int        // what that exits with
	fresh      bool       // cargo build finds nothing to do, and leaves the program alone
	dies       bool       // the app exits as soon as it starts
	pids       []int      // what pgrep finds, until terminated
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
	a.Host = func(env []string, name string, args ...string) int {
		cargo := args // cargo itself, as --no-sandbox runs it
		if name != a.CargoPath {
			i := slices.Index(args, a.CargoPath)
			if i < 0 {
				f.ran = append(f.ran, hostCall{env, name, args})
				return f.runCode
			}
			cargo = args[i+1:]
		}
		f.cargo = append(f.cargo, cargo)
		f.cargoCalls = append(f.cargoCalls, hostCall{env, name, args})
		if cargo[0] != "build" {
			return 0
		}
		if f.buildCode == 0 && !f.fresh {
			writeFile(t, filepath.Join(a.Dir, "target", "debug", "app"), "program")
		}
		return f.buildCode
	}
	a.Quiet = func(env []string, name string, args ...string) int {
		f.asked = append(f.asked, hostCall{env, name, args})
		return f.askCode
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

// withDatabase gives a rustApp a running stack whose database is published
// on port 52011, with the login app / "p@ss word".
func withDatabase(a *App) {
	a.Output = func(args []string) ([]byte, error) {
		switch {
		case slices.Contains(args, "ls"):
			return []byte(proxyUp), nil
		case slices.Contains(args, "exec"):
			return []byte("laravel\napp\np@ss word\n"), nil
		}
		return signpostPs("8000"), nil
	}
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

// With --lan the app itself listens on every address of the Mac, under rules
// that let it; without, on 127.0.0.1 alone.
func TestRustStartLanOpensTheAppToTheNetwork(t *testing.T) {
	for _, cmd := range []string{"start", "rebuild"} {
		a, _, f := rustApp(t)
		withDatabase(a)
		if code := a.Main([]string{cmd, "--lan"}); code != 0 {
			t.Fatalf("%s --lan: exit %d, stderr %q", cmd, code, errText(a))
		}
		if got, _ := envValue(f.launchEnv, "SERVER_HOST"); got != "0.0.0.0" {
			t.Errorf("%s --lan: SERVER_HOST=%q", cmd, got)
		}
		if f.launchArgs[2] != sandboxBase+sandboxRun+sandboxLan {
			t.Errorf("%s --lan: the app didn't get the rules that let it listen on the network", cmd)
		}
		for _, want := range []string{"The app is running, open to the network", "Open to the network until the next start without --lan: the app."} {
			if !strings.Contains(outText(a), want) {
				t.Errorf("%s --lan: stdout lacks %q: %q", cmd, want, outText(a))
			}
		}
	}
}

func TestRustInfoShowsTheNetworkAddressOfAnOpenApp(t *testing.T) {
	a, _, _ := rustApp(t)
	a.Output = fakeOutput(signpostPs("8000"))
	a.PortFree = func(int) bool { return false }
	a.LanOpen = func(int) bool { return true }
	a.LanAddress = func() string { return "192.0.2.20" }
	if code := a.Main(words("info")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(outText(a), "open to the network at http://192.0.2.20:8000") {
		t.Errorf("stdout %q", outText(a))
	}
}

// These run PHP in the app container, which in a Rust app is a signpost
// with nothing in it, so bothy says what to use.
func TestPhpOnlyCommandsSayWhatToUseInARustApp(t *testing.T) {
	cases := map[string]string{
		"composer require x/y": "bothy cargo add",
		"tinker":               "tinker is not supported by Laravel for Rust (yet)",
		"shell":                "no app container",
		"ssh":                  "no app container",
		"pest --filter x":      "bothy test",
		"ci":                   "bothy cargo clippy",
	}
	for args, want := range cases {
		t.Run(args, func(t *testing.T) {
			a, calls, f := rustApp(t)
			withDatabase(a)
			if code := a.Main(words(args)); code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			if len(*calls) != 0 || len(f.cargo) != 0 {
				t.Errorf("docker ran %q, cargo %q", *calls, f.cargo)
			}
			if !strings.Contains(errText(a), want) {
				t.Errorf("stderr %q, want it to mention %q", errText(a), want)
			}
		})
	}
}

// Pint fixes a PHP app's style; cargo fmt does the same for a Rust app, so
// bothy lint runs it, with Pint's --test as fmt's --check.
func TestRustLintRunsCargoFmt(t *testing.T) {
	cases := map[string][]string{
		"lint":              {"fmt"},
		"lint --test":       {"fmt", "--check"},
		"pint --test -- -v": {"fmt", "--check", "--", "-v"},
	}
	for args, want := range cases {
		t.Run(args, func(t *testing.T) {
			a, calls, f := rustApp(t)
			if code := a.Main(words(args)); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errText(a))
			}
			if len(*calls) != 0 || len(f.cargo) != 1 || !slices.Equal(f.cargo[0], want) {
				t.Fatalf("docker %q, cargo %q, want cargo %q", *calls, f.cargo, want)
			}
			if profile(t, f.cargoCalls[0]) != sandboxBase+sandboxFmt {
				t.Error("not the fmt rules")
			}
		})
	}
}

func TestRustLintRefusesDirty(t *testing.T) {
	a, _, f := rustApp(t)
	if code := a.Main(words("lint --dirty")); code != exitUsage || len(f.cargo) != 0 {
		t.Errorf("exit %d, cargo %q", code, f.cargo)
	}
	if !strings.Contains(errText(a), "--dirty") {
		t.Errorf("stderr %q", errText(a))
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
	if strings.Contains(errText(a), "answered 500") {
		t.Errorf("warned about a 500 it didn't get: %q", errText(a))
	}
}

// The route wait's GET / is the app's first request. On a fresh database it
// fails (no sessions table), and start says so rather than only "running".
func TestRustStartWarnsWhenTheAppAnswers500(t *testing.T) {
	a, _, _ := rustApp(t)
	a.Output = fakeOutput(signpostPs("8000"))
	answers := []int{404, 500}
	asked := 0
	a.RouteStatus = func(string) (int, error) { asked++; return answers[asked-1], nil }
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	for _, want := range []string{"https://app.bothy.localhost/ answered 500", "bothy artisan migrate", filepath.Join("target", "bothy", "app.log"), "the app's last words"} {
		if !strings.Contains(errText(a), want) {
			t.Errorf("stderr lacks %q: %q", want, errText(a))
		}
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
	withDatabase(a)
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

// A Rust app's console commands are part of its own program, so artisan
// builds it, to pick up any change to the code, and runs it.
func TestRustArtisanBuildsThenRunsTheAppsProgram(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "t")
	a, calls, f := rustApp(t)
	withDatabase(a)
	if code := a.Main(words("artisan migrate --force")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if len(*calls) != 0 {
		t.Errorf("docker ran: %q", *calls)
	}
	if len(f.cargo) != 2 || f.cargo[0][0] != "fetch" || f.cargo[1][0] != "build" {
		t.Fatalf("cargo calls: %q", f.cargo)
	}
	if len(f.ran) != 1 {
		t.Fatalf("ran %d programs, want 1", len(f.ran))
	}
	ran := f.ran[0]
	project, _ := filepath.EvalSymlinks(a.Dir)
	want := []string{filepath.Join(project, "target", "debug", "app"), "migrate", "--force"}
	if ran.name != "/usr/bin/sandbox-exec" || profile(t, ran) != sandboxBase+sandboxRun+sandboxArtisan || !slices.Equal(ran.args[len(ran.args)-3:], want) {
		t.Errorf("ran %s %q", ran.name, ran.args)
	}
	if got, _ := envValue(ran.env, "DATABASE_URL"); got != "mariadb://app:p%40ss%20word@127.0.0.1:52011/laravel" {
		t.Errorf("DATABASE_URL=%q", got)
	}
	for _, name := range []string{"GITHUB_TOKEN", "SERVER_PORT"} {
		if _, ok := envValue(ran.env, name); ok {
			t.Errorf("the command was given %s", name)
		}
	}
	tmp, _ := envValue(ran.env, "TMPDIR")
	if tmp == "" || fileExists(tmp) {
		t.Errorf("temp folder %q should be the command's own, and gone afterwards", tmp)
	}
	if f.launched || len(f.terminated) != 0 {
		t.Error("artisan touched the running app")
	}
	if len(f.asked) != 0 {
		t.Errorf("asked the app about a command that isn't make: %q", f.asked)
	}
}

// The build swaps the program on disk, but the app start ran earlier keeps
// the old one, so the database can get ahead of it. artisan says so.
func TestRustArtisanSaysWhenTheRunningAppIsNowTheOldBuild(t *testing.T) {
	const note = "still the old build"
	cases := []struct {
		name    string
		fresh   bool
		running bool
		want    bool
	}{
		{"rebuilt, app running", false, true, true},
		{"rebuilt, app not running", false, false, false},
		{"nothing to build, app running", true, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, _, f := rustApp(t)
			withDatabase(a)
			f.fresh = c.fresh
			if c.fresh {
				writeFile(t, filepath.Join(a.Dir, "target", "debug", "app"), "program")
			}
			if c.running {
				f.pids = []int{42}
			}
			if code := a.Main(words("artisan migrate")); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errText(a))
			}
			if got := strings.Contains(errText(a), note); got != c.want {
				t.Errorf("said so: %v, want %v (stderr %q)", got, c.want, errText(a))
			}
			if len(f.terminated) != 0 || len(f.ran) != 1 {
				t.Errorf("terminated %v, ran %d", f.terminated, len(f.ran))
			}
		})
	}
}

// Developers from PHP type make:model from habit. The message names the
// command alone, so it is clear the whole command is missing, not a flag.
func TestRustArtisanSaysWhenAMakeCommandIsntThere(t *testing.T) {
	a, _, f := rustApp(t)
	withDatabase(a)
	f.askCode = 2
	if code := a.Main(words("artisan make:model TodoItem -mf")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if len(f.ran) != 0 {
		t.Errorf("the command ran: %q", f.ran)
	}
	if got := errText(a); got != "bothy: make:model is not supported by Laravel for Rust (yet)\n" {
		t.Errorf("stderr %q", got)
	}
	if len(f.asked) != 1 || !slices.Equal(f.asked[0].args[len(f.asked[0].args)-2:], []string{"make:model", "--help"}) {
		t.Errorf("asked %q", f.asked)
	}
}

func TestRustArtisanRunsAMakeCommandTheAppHas(t *testing.T) {
	a, _, f := rustApp(t)
	withDatabase(a)
	if code := a.Main(words("artisan make:migration create_widgets_table")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	want := []string{"make:migration", "create_widgets_table"}
	if len(f.asked) != 1 || len(f.ran) != 1 || !slices.Equal(f.ran[0].args[len(f.ran[0].args)-2:], want) {
		t.Errorf("asked %d, ran %q", len(f.asked), f.ran)
	}
}

func TestRustArtisanNeedsTheDatabaseRunning(t *testing.T) {
	a, _, f := rustApp(t)
	if code := a.Main(words("artisan migrate")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if len(f.cargo) != 0 || len(f.ran) != 0 {
		t.Errorf("cargo %q, ran %d", f.cargo, len(f.ran))
	}
	if !strings.Contains(errText(a), "Run bothy start first") {
		t.Errorf("stderr %q", errText(a))
	}
}

func TestRustArtisanStopsWhenTheBuildFails(t *testing.T) {
	a, _, f := rustApp(t)
	withDatabase(a)
	f.buildCode = 101
	if code := a.Main(words("artisan migrate")); code != 101 {
		t.Errorf("exit %d, want 101", code)
	}
	if len(f.ran) != 0 {
		t.Error("the command ran after a failed build")
	}
}

// A failure is the app's to explain, so bothy adds nothing to it.
func TestRustArtisanPassesOnTheExitCode(t *testing.T) {
	a, _, f := rustApp(t)
	withDatabase(a)
	f.runCode = 3
	if code := a.Main(words("artisan make:migration x")); code != 3 {
		t.Errorf("exit %d, want 3", code)
	}
	if strings.Contains(errText(a), "sandbox") {
		t.Errorf("stderr %q", errText(a))
	}
}

// A Rust app's seeders are functions, so the team's TestDataSeeder is one
// called test_data.
func TestRustMfsSeedsWithTestData(t *testing.T) {
	cases := []struct{ args, want string }{
		{"mfs", "migrate:fresh --seed --seeder=test_data"},
		{"mfs --seeder=big_data", "migrate:fresh --seed --seeder=big_data"},
		{"mfs --seeder big_data", "migrate:fresh --seed --seeder big_data"},
		{"mfs --force", "migrate:fresh --seed --seeder=test_data --force"},
	}
	for _, c := range cases {
		a, _, f := rustApp(t)
		withDatabase(a)
		if code := a.Main(words(c.args)); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", c.args, code, errText(a))
		}
		want := words(c.want)
		if len(f.ran) != 1 || !slices.Equal(f.ran[0].args[len(f.ran[0].args)-len(want):], want) {
			t.Errorf("%s: ran %q, want it to end %q", c.args, f.ran, want)
		}
	}
}

func TestRustArtisanDryRun(t *testing.T) {
	a, _, f := rustApp(t)
	a.Output = func([]string) ([]byte, error) {
		t.Error("a dry run asked docker something")
		return nil, nil
	}
	if code := a.Main(words("--dry-run artisan migrate")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(f.cargo) != 0 || len(f.ran) != 0 {
		t.Errorf("cargo %q, ran %d", f.cargo, len(f.ran))
	}
	if !strings.Contains(outText(a), filepath.Join("target", "debug", "app")+" migrate\n") {
		t.Errorf("stdout %q", outText(a))
	}
}

func TestNoSandboxStartRunsTheAppsProgramItself(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "t")
	a, _, f := rustApp(t)
	if code := a.Main(words("--no-sandbox start")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	project, _ := filepath.EvalSymlinks(a.Dir)
	if !slices.Equal(f.launchArgs, []string{filepath.Join(project, "target", "debug", "app")}) {
		t.Errorf("launched %q", f.launchArgs)
	}
	if len(f.cargo) != 2 || f.cargo[1][0] != "build" {
		t.Errorf("cargo calls: %q", f.cargo)
	}
	if _, ok := envValue(f.launchEnv, "GITHUB_TOKEN"); ok {
		t.Error("the app was given GITHUB_TOKEN")
	}
	if !strings.Contains(outText(a), "with no sandbox until the next bothy start or stop") {
		t.Errorf("stdout %q", outText(a))
	}
}

func TestNoSandboxArtisanRunsTheAppsProgramItself(t *testing.T) {
	a, _, f := rustApp(t)
	withDatabase(a)
	f.runCode = 1
	if code := a.Main(words("--no-sandbox artisan migrate")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	project, _ := filepath.EvalSymlinks(a.Dir)
	if len(f.ran) != 1 || f.ran[0].name != filepath.Join(project, "target", "debug", "app") || !slices.Equal(f.ran[0].args, []string{"migrate"}) {
		t.Errorf("ran %q", f.ran)
	}
}

// watchingApp is rustApp ready for bothy watch: the stack up, a resources/
// folder and some source, and counts of npm's builds and the app's starts.
func watchingApp(t *testing.T) (a *App, f *rustFakes, builds, starts *int) {
	t.Helper()
	a, _, f = rustApp(t)
	withDatabase(a)
	writeFile(t, filepath.Join(a.Dir, "resources", "js", "app.tsx"), "x")
	writeFile(t, filepath.Join(a.Dir, "src", "main.rs"), "fn main() {}")
	builds, starts = new(int), new(int)
	a.Npm = func(...string) int { *builds++; return 0 }
	launch := a.Launch
	a.Launch = func(env []string, logPath, name string, args ...string) (func() bool, error) {
		*starts++
		return launch(env, logPath, name, args...)
	}
	a.Now = func() time.Time { return time.Date(2026, 12, 19, 11, 30, 0, 0, time.UTC) }
	a.port = 8000
	return a, f, builds, starts
}

// A compiled app doesn't pick an edit up by itself, so in a Rust app watch
// rebuilds and restarts it when its code changes, beside the asset builds.
func TestRustWatchRebuildsAndRestartsTheAppWhenItsCodeChanges(t *testing.T) {
	a, _, builds, starts := watchingApp(t)
	in := func(parts ...string) string { return filepath.Join(append([]string{a.Dir}, parts...)...) }
	steps := []struct {
		name          string
		change        func()
		builds, start int // totals expected after this step's check
	}{
		{"nothing changed", func() {}, 1, 1},
		{"a source file", func() { writeFile(t, in("src", "models", "user.rs"), "struct User;") }, 1, 2},
		{"a view", func() { writeFile(t, in("resources", "js", "page.tsx"), "y") }, 2, 2},
		{"a new migration", func() { writeFile(t, in("database", "migrations", "x.rs"), "x") }, 2, 3},
		{"the env file", func() { writeFile(t, in(".env"), "APP_ENV=local\n") }, 2, 4},
		{"a new dependency", func() { writeFile(t, in("Cargo.lock"), "x") }, 2, 5},
		{"build output", func() { writeFile(t, in("target", "debug", "deps", "x"), "x") }, 2, 5},
		{"a log file", func() { writeFile(t, in("storage", "logs", "app.log"), "x") }, 2, 5},
		{"code and a view at once", func() {
			writeFile(t, in("src", "main.rs"), "fn main() { run() }")
			writeFile(t, in("resources", "js", "app.tsx"), "changed")
		}, 3, 6},
	}
	i := 0
	wait := func() bool {
		if i > 0 && (*builds != steps[i-1].builds || *starts != steps[i-1].start) {
			t.Errorf("after %q: %d asset builds and %d starts, want %d and %d", steps[i-1].name, *builds, *starts, steps[i-1].builds, steps[i-1].start)
		}
		if i == len(steps) {
			return false
		}
		steps[i].change()
		i++
		return true
	}
	if code := a.watchLoop(in("resources"), wait); code != 0 {
		t.Errorf("exit %d", code)
	}
	for _, want := range []string{
		"11:30:00  src/models/user.rs changed, rebuilding and restarting the app\n",
		"11:30:00  resources/js/page.tsx changed, rebuilding\n",
		"11:30:00  .env changed, rebuilding and restarting the app\n",
	} {
		if !strings.Contains(outText(a), want) {
			t.Errorf("stdout lacks %q:\n%s", want, outText(a))
		}
	}
}

func TestRustWatchNeedsTheStackRunning(t *testing.T) {
	a, _, f := rustApp(t)
	writeFile(t, filepath.Join(a.Dir, "resources", "js", "app.tsx"), "x")
	builds := 0
	a.Npm = func(...string) int { builds++; return 0 }
	if code := a.Main(words("watch")); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if builds != 0 || len(f.cargo) != 0 {
		t.Errorf("%d asset builds, cargo %q", builds, f.cargo)
	}
	if !strings.Contains(errText(a), "Run bothy start first") {
		t.Errorf("stderr %q", errText(a))
	}
}

// The old copy serves until the new one is built, so a build that fails
// leaves it serving, and the fix is to save again.
func TestRustWatchSaysToSaveAgainWhenTheBuildFails(t *testing.T) {
	a, f, _, starts := watchingApp(t)
	a.watching = true
	f.buildCode = 101
	f.pids = []int{42}
	a.restartApp()
	if *starts != 0 || len(f.terminated) != 0 {
		t.Errorf("%d starts, terminated %v", *starts, f.terminated)
	}
	for _, want := range []string{"still the old build", "bothy watch will build again"} {
		if !strings.Contains(errText(a), want) {
			t.Errorf("stderr lacks %q: %q", want, errText(a))
		}
	}
}

// bothy stop in another terminal stops the app. A save after that mustn't
// start it again with no database and no route.
func TestRustWatchLeavesTheAppStoppedOnceTheStackHasGone(t *testing.T) {
	a, f, _, starts := watchingApp(t)
	a.Output = func([]string) ([]byte, error) { return nil, nil }
	a.restartApp()
	if *starts != 0 || len(f.cargo) != 0 {
		t.Errorf("%d starts, cargo %q", *starts, f.cargo)
	}
	if !strings.Contains(errText(a), "isn't running any more") {
		t.Errorf("stderr %q", errText(a))
	}
}

func TestRustWatchDryRun(t *testing.T) {
	a, _, f := rustApp(t)
	if code := a.Main(words("--dry-run watch")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(f.cargo) != 0 || !strings.Contains(outText(a), "cargo build and the app restarted") {
		t.Errorf("cargo %q, stdout %q", f.cargo, outText(a))
	}
}

// The tests are built under the build rules, then run under rules of their
// own against bothy's database, never the developer's.
func TestRustTestBuildsThenRunsTheTestsOnBothysOwnDatabase(t *testing.T) {
	a, calls, f := rustApp(t)
	withDatabase(a)
	pipes := withPipe(a, "", 0)
	if code := a.Main(words("test")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if len(*calls) != 0 || f.launched {
		t.Errorf("docker ran %q, app launched %v", *calls, f.launched)
	}
	if len(*pipes) != 1 || (*pipes)[0].stdin != ciSetupSQL {
		t.Errorf("database setup: %+v", *pipes)
	}
	want := [][]string{{"fetch"}, {"test", "--no-run"}, {"test"}}
	if !reflect.DeepEqual(f.cargo, want) {
		t.Fatalf("cargo calls %q, want %q", f.cargo, want)
	}
	build, run := f.cargoCalls[1], f.cargoCalls[2]
	if profile(t, build) != sandboxBase+sandboxBuild {
		t.Error("the tests weren't built under the build rules")
	}
	if _, ok := envValue(build.env, "DATABASE_URL"); ok {
		t.Error("the build was given the database")
	}
	if profile(t, run) != sandboxBase+sandboxBuild+sandboxRun+sandboxTest {
		t.Error("the tests didn't run under the test rules")
	}
	if got, _ := envValue(run.env, "DATABASE_URL"); got != "mariadb://bothy_ci:bothy_ci@127.0.0.1:52011/bothy_ci" {
		t.Errorf("DATABASE_URL=%q", got)
	}
	project, _ := filepath.EvalSymlinks(a.Dir)
	if got, _ := envValue(run.env, "TMPDIR"); got != filepath.Join(project, "target", "bothy", "test-tmp")+"/" {
		t.Errorf("TMPDIR=%q", got)
	}
	if !strings.Contains(outText(a), "The tests use the bothy_ci database") {
		t.Errorf("stdout %q", outText(a))
	}
}

func TestRustTestfPassesTheFilterToCargo(t *testing.T) {
	a, _, f := rustApp(t)
	withDatabase(a)
	withPipe(a, "", 0)
	if code := a.Main(words("testf auth -- --nocapture")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	want := [][]string{{"fetch"}, {"test", "--no-run", "auth", "--", "--nocapture"}, {"test", "auth", "--", "--nocapture"}}
	if !reflect.DeepEqual(f.cargo, want) {
		t.Errorf("cargo calls %q, want %q", f.cargo, want)
	}
}

func TestRustTestNeedsItsDatabase(t *testing.T) {
	t.Run("the stack isn't running", func(t *testing.T) {
		a, _, f := rustApp(t)
		pipes := withPipe(a, "", 0)
		if code := a.Main(words("test")); code != 1 || len(f.cargo) != 0 || len(*pipes) != 0 {
			t.Errorf("exit %d, cargo %q, pipes %d", code, f.cargo, len(*pipes))
		}
		if !strings.Contains(errText(a), "Run bothy start first") {
			t.Errorf("stderr %q", errText(a))
		}
	})
	t.Run("the test database can't be made", func(t *testing.T) {
		a, _, f := rustApp(t)
		withDatabase(a)
		withPipe(a, "", 1)
		if code := a.Main(words("test")); code != 1 || len(f.cargo) != 0 {
			t.Errorf("exit %d, cargo %q", code, f.cargo)
		}
	})
}

func TestRustTestDryRun(t *testing.T) {
	a, _, f := rustApp(t)
	if code := a.Main(words("--dry-run testf auth")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(f.cargo) != 0 || !strings.Contains(outText(a), "cargo test --no-run auth\ncargo test auth\n") {
		t.Errorf("cargo %q, stdout %q", f.cargo, outText(a))
	}
}

// Horizon is how a PHP developer watches queued jobs run; in a Rust app the
// same command runs the app's own queue worker.
func TestRustHorizonRunsTheQueueWorker(t *testing.T) {
	a, calls, f := rustApp(t)
	withDatabase(a)
	if code := a.Main(words("horizon")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if len(*calls) != 0 || len(f.ran) != 1 || f.ran[0].args[len(f.ran[0].args)-1] != "queue:work" {
		t.Errorf("docker ran %q, ran %q", *calls, f.ran)
	}
}

// bothy keeps no note that start --lan opened the app, so before a restart
// watch asks whether the running copy answers on the network, and keeps it so.
func TestRustWatchKeepsAnOpenAppOpen(t *testing.T) {
	for _, open := range []bool{true, false} {
		a, f, _, _ := watchingApp(t)
		a.LanOpen = func(int) bool { return open }
		a.restartApp()
		want := map[bool]string{true: "0.0.0.0", false: "127.0.0.1"}[open]
		if got, _ := envValue(f.launchEnv, "SERVER_HOST"); got != want {
			t.Errorf("open %v: SERVER_HOST=%q, want %q", open, got, want)
		}
	}
}

// The app is outside Docker, so it can't use redis, the S3 server or the
// mail catcher by their service names, and their ports change with every
// start. bothy tells it.
func TestRustAppIsToldWhereItsServicesAre(t *testing.T) {
	ps := string(signpostPs("8000")) +
		`{"Service":"redis","Labels":"","Publishers":[{"URL":"127.0.0.1","TargetPort":6379,"PublishedPort":52012}]}` + "\n" +
		`{"Service":"minio","Labels":"","Publishers":[{"URL":"127.0.0.1","TargetPort":9000,"PublishedPort":52013},{"URL":"127.0.0.1","TargetPort":9001,"PublishedPort":52014}]}` + "\n" +
		`{"Service":"mail","Labels":"","Publishers":[{"URL":"127.0.0.1","TargetPort":1025,"PublishedPort":52015},{"URL":"127.0.0.1","TargetPort":8025,"PublishedPort":52016}]}` + "\n"
	want := map[string]string{
		"DATABASE_URL": "mariadb://app:p%40ss%20word@127.0.0.1:52011/laravel",
		"REDIS_URL":    "redis://127.0.0.1:52012",
		"AWS_ENDPOINT": "http://127.0.0.1:52013",
		"MAIL_HOST":    "127.0.0.1",
		"MAIL_PORT":    "52015",
	}
	for _, cmd := range []string{"start", "artisan migrate"} {
		a, _, f := rustApp(t)
		withDatabase(a)
		database := a.Output
		a.Output = func(args []string) ([]byte, error) {
			if slices.Contains(args, "ps") {
				return []byte(ps), nil
			}
			return database(args)
		}
		if code := a.Main(words(cmd)); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", cmd, code, errText(a))
		}
		env := f.launchEnv
		if len(f.ran) > 0 {
			env = f.ran[0].env
		}
		for name, value := range want {
			if got, _ := envValue(env, name); got != value {
				t.Errorf("%s: %s=%q, want %q", cmd, name, got, value)
			}
		}
		if cmd == "start" && !strings.Contains(outText(a), "bothy also sets REDIS_URL, AWS_ENDPOINT, MAIL_HOST, MAIL_PORT") {
			t.Errorf("stdout %q", outText(a))
		}
	}
}

// An app that calls an outside service says so in compose.dev.yml, with a
// label on its signpost. bothy reads it back from Docker, opens the app's
// sandbox to the internet, and says so every time.
func TestRustAppWithTheInternetLabelCanReachTheInternet(t *testing.T) {
	labelled := strings.Replace(string(signpostPs("8000")), "traefik.enable=true,", "traefik.enable=true,bothy.internet=true,", 1)
	for _, c := range []struct {
		cmd      string
		ps       string
		internet bool
	}{
		{"start", labelled, true},
		{"artisan migrate", labelled, true},
		{"start", string(signpostPs("8000")), false},
		{"artisan migrate", strings.Replace(labelled, "bothy.internet=true", "bothy.internet=truly", 1), false},
	} {
		a, _, f := rustApp(t)
		withDatabase(a)
		database := a.Output
		a.Output = func(args []string) ([]byte, error) {
			if slices.Contains(args, "ps") {
				return []byte(c.ps), nil
			}
			return database(args)
		}
		if code := a.Main(words(c.cmd)); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", c.cmd, code, errText(a))
		}
		rules := f.launchArgs
		if len(f.ran) > 0 {
			rules = append([]string{f.ran[0].name}, f.ran[0].args...)
		}
		if got := strings.Contains(rules[2], sandboxInternet) && strings.Contains(rules[2], sandboxTrust); got != c.internet {
			t.Errorf("%s: internet rules %v, want %v", c.cmd, got, c.internet)
		}
		if got := strings.Contains(errText(a), "the app can reach the internet"); got != c.internet {
			t.Errorf("%s: said so %v, want %v (stderr %q)", c.cmd, got, c.internet, errText(a))
		}
	}
}
