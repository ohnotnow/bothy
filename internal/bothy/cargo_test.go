package bothy

import (
	"os"
	"path/filepath"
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
	if !strings.Contains(sandboxDeps, "(allow network-outbound)") {
		t.Error("dependency rules don't open the network")
	}
	if !strings.Contains(sandboxBase, "(deny default)") {
		t.Error("base rules don't deny by default")
	}
}
