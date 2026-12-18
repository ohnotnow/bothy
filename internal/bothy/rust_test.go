package bothy

import (
	"errors"
	"os"
	"path/filepath"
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

// rustApp is fakeApp in a Laravel for Rust app folder, with every port free,
// no pauses, and SERVER_PORT put back when the test ends.
func rustApp(t *testing.T) (*App, *[][]string) {
	t.Helper()
	t.Setenv(portEnv, "")
	a, calls, _, _ := fakeApp(t, true)
	writeFile(t, filepath.Join(a.Dir, "Cargo.toml"), "[package]\nname = \"app\"\n")
	a.PortFree = func(int) bool { return true }
	a.Sleep = func(time.Duration) {}
	return a, calls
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
	a, calls := rustApp(t)
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if got := os.Getenv(portEnv); got != "8000" {
		t.Errorf("%s=%q, want 8000", portEnv, got)
	}
	if len(*calls) != 1 || strings.Join((*calls)[0], " ") != "compose -f compose.dev.yml up -d --build --remove-orphans" {
		t.Errorf("calls: %q", *calls)
	}
}

func TestRustStartSkipsPortsInUse(t *testing.T) {
	a, _ := rustApp(t)
	a.PortFree = func(port int) bool { return port >= 8002 }
	if code := a.Main(words("start")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := os.Getenv(portEnv); got != "8002" {
		t.Errorf("%s=%q, want 8002", portEnv, got)
	}
}

func TestRustStartWithNoFreePort(t *testing.T) {
	a, calls := rustApp(t)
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
	a, _ := rustApp(t)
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
		a, _ := rustApp(t)
		if code := a.Main([]string{cmd, "--lan"}); code != 1 {
			t.Errorf("%s --lan: exit %d, want 1", cmd, code)
		}
		if !strings.Contains(errText(a), "--lan doesn't work for a Laravel for Rust app yet") {
			t.Errorf("%s --lan: stderr %q", cmd, errText(a))
		}
	}
}

func TestRustStartWaitsForTheProxysRoute(t *testing.T) {
	a, _ := rustApp(t)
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
	if !strings.Contains(outText(a), "https://app.bothy.localhost  (the app runs on this Mac, on port 8000: nothing is listening there yet)") {
		t.Errorf("stdout %q", outText(a))
	}
}

func TestRustStartSaysWhenTheProxyHasNoRoute(t *testing.T) {
	a, _ := rustApp(t)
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
	a, _ := rustApp(t)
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
	a, _ := rustApp(t)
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
	a, calls := rustApp(t)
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
	a, _ := rustApp(t)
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
