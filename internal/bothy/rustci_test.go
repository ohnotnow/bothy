package bothy

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// rustCiApp is rustApp with the stack running, a database, matching .env
// files and clean source, ready for bothy ci.
func rustCiApp(t *testing.T) (*App, *rustFakes) {
	t.Helper()
	a, _, f := rustApp(t)
	withDatabase(a)
	withPipe(a, "", 0)
	database := a.Output
	a.Output = func(args []string) ([]byte, error) {
		if slices.Contains(args, "--services") {
			return []byte("appserver\ndatabase\n"), nil
		}
		return database(args)
	}
	writeFile(t, filepath.Join(a.Dir, ".env.example"), "APP_NAME=x\n")
	writeFile(t, filepath.Join(a.Dir, ".env"), "APP_NAME=y\n")
	writeFile(t, filepath.Join(a.Dir, "src", "main.rs"), "fn main() {\n    debug!(\"fine\");\n}\n")
	return a, f
}

// In a Rust app ci runs the counterparts of the PHP checks, all through
// bothy cargo and bothy test, plus clippy.
func TestRustCiRunsTheRustChecks(t *testing.T) {
	a, f := rustCiApp(t)
	if code := a.Main(words("ci")); code != 0 {
		t.Fatalf("exit %d, stderr %q\n%s", code, errText(a), outText(a))
	}
	want := [][]string{
		{"audit"},
		{"fmt", "--check"},
		{"fetch"}, {"clippy", "--", "-D", "warnings"},
		{"fetch"}, {"test", "--no-run"}, {"test"},
	}
	if !reflect.DeepEqual(f.cargo, want) {
		t.Errorf("cargo calls %q, want %q", f.cargo, want)
	}
	for _, name := range []string{"env keys", "stray dbg!", "cargo audit", "cargo fmt", "clippy", "tests"} {
		if !strings.Contains(outText(a), "passed   "+name) {
			t.Errorf("summary lacks %q:\n%s", name, outText(a))
		}
	}
}

func TestRustCiFindsAStrayDbg(t *testing.T) {
	a, _ := rustCiApp(t)
	writeFile(t, filepath.Join(a.Dir, "src", "models", "user.rs"), "fn x() {\n    let y = dbg!(1);\n}\n")
	if code := a.Main(words("ci")); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	for _, want := range []string{"src/models/user.rs:2: let y = dbg!(1);", "FAILED   stray dbg!"} {
		if !strings.Contains(outText(a), want) {
			t.Errorf("stdout lacks %q:\n%s", want, outText(a))
		}
	}
}

// One failed check doesn't stop the rest, as for a PHP app.
func TestRustCiKeepsGoingAfterAFailure(t *testing.T) {
	a, f := rustCiApp(t)
	host := a.Host
	a.Host = func(env []string, name string, args ...string) int {
		if slices.Contains(args, "clippy") {
			f.cargo = append(f.cargo, []string{"clippy"})
			return 101
		}
		return host(env, name, args...)
	}
	if code := a.Main(words("ci")); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(outText(a), "FAILED   clippy") || !strings.Contains(outText(a), "passed   tests") {
		t.Errorf("stdout:\n%s", outText(a))
	}
}

func TestRustCiDryRun(t *testing.T) {
	a, f := rustCiApp(t)
	if code := a.Main(words("--dry-run ci")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(f.cargo) != 0 {
		t.Errorf("cargo ran: %q", f.cargo)
	}
	for _, want := range []string{"cargo audit", "cargo fmt --check", "cargo clippy -- -D warnings", "cargo test --no-run"} {
		if !strings.Contains(outText(a), want) {
			t.Errorf("stdout lacks %q:\n%s", want, outText(a))
		}
	}
}
