package bothy

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// cshareApp is fakeApp with a running stack (psOutput: the app server on
// 127.0.0.1:54123) and a Cloudflared that records its calls and returns code.
func cshareApp(t *testing.T, code int) (*App, *[][]string, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	a, _, stdout, stderr := fakeApp(t, true)
	a.Output = fakeOutput([]byte(psOutput))
	var calls [][]string
	a.Cloudflared = func(args ...string) int {
		calls = append(calls, args)
		return code
	}
	return a, &calls, stdout, stderr
}

func TestCshareTunnelsToTheAppServersPort(t *testing.T) {
	a, calls, stdout, _ := cshareApp(t, 0)
	if code := a.Main(words("cshare")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if want := [][]string{words("tunnel --url http://127.0.0.1:54123")}; !reflect.DeepEqual(*calls, want) {
		t.Errorf("cloudflared calls = %v, want %v", *calls, want)
	}
	if !strings.Contains(stdout.String(), "Anyone who has the address") {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestCshareLimitsTheAddressToTheEmailsGiven(t *testing.T) {
	a, calls, stdout, _ := cshareApp(t, 0)
	if code := a.Main(words("cshare jenny@example.com *@example.org")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	want := [][]string{words("tunnel --url http://127.0.0.1:54123 --allowed-mail jenny@example.com --allowed-mail *@example.org")}
	if !reflect.DeepEqual(*calls, want) {
		t.Errorf("cloudflared calls = %v, want %v", *calls, want)
	}
	if !strings.Contains(stdout.String(), "Only jenny@example.com, *@example.org can open it") {
		t.Errorf("stdout = %q", stdout.String())
	}
	if strings.Contains(stdout.String(), "Anyone") {
		t.Errorf("stdout says anyone can open it: %q", stdout.String())
	}
}

func TestCshareUsesLoopbackWhenThePortIsOpenToTheNetwork(t *testing.T) {
	a, calls, _, _ := cshareApp(t, 0)
	a.Output = fakeOutput([]byte(`{"Service":"appserver","Publishers":[{"URL":"0.0.0.0","TargetPort":6060,"PublishedPort":54200}]}`))
	if code := a.Main(words("cshare")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if want := [][]string{words("tunnel --url http://127.0.0.1:54200")}; !reflect.DeepEqual(*calls, want) {
		t.Errorf("cloudflared calls = %v, want %v", *calls, want)
	}
}

func TestCsharePassesCloudflaredsExitCodeBack(t *testing.T) {
	a, _, _, _ := cshareApp(t, 3)
	if code := a.Main(words("cshare")); code != 3 {
		t.Errorf("exit %d, want 3", code)
	}
}

func TestCshareRejectsAnythingButEmails(t *testing.T) {
	for _, args := range []string{"cshare --bg", "cshare 8080", "cshare jenny@example.com --url=http://elsewhere@example.com"} {
		t.Run(args, func(t *testing.T) {
			a, calls, _, _ := cshareApp(t, 0)
			if code := a.Main(words(args)); code != exitUsage {
				t.Errorf("exit %d, want %d", code, exitUsage)
			}
			if len(*calls) != 0 {
				t.Errorf("cloudflared ran: %v", *calls)
			}
		})
	}
}

func TestCshareRefuses(t *testing.T) {
	cases := []struct {
		name   string
		change func(a *App)
		want   string
	}{
		{"without a terminal", func(a *App) { a.Interactive = false }, "needs a terminal"},
		{"without cloudflared", func(a *App) { a.Cloudflared = nil }, "brew install cloudflared"},
		{"when the stack isn't running", func(a *App) { a.Output = fakeOutput(nil) }, "bothy start starts it"},
		{"when only other services publish a port", func(a *App) {
			a.Output = fakeOutput([]byte(`{"Service":"database","Publishers":[{"URL":"127.0.0.1","TargetPort":3306,"PublishedPort":4406}]}`))
		}, "no appserver running"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, calls, _, stderr := cshareApp(t, 0)
			tc.change(a)
			if code := a.Main(words("cshare")); code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stderr = %q, want it to mention %q", stderr.String(), tc.want)
			}
			if len(*calls) != 0 {
				t.Errorf("cloudflared ran: %v", *calls)
			}
		})
	}
}

func TestCshareDryRun(t *testing.T) {
	a, calls, stdout, _ := cshareApp(t, 0)
	a.Interactive = false // an agent may look, though it can't share
	if code := a.Main(words("--dry-run cshare jenny@example.com")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(*calls) != 0 {
		t.Errorf("cloudflared ran: %v", *calls)
	}
	want := "cloudflared tunnel --url http://127.0.0.1:PORT --allowed-mail jenny@example.com  # PORT is the one Docker gave appserver\n"
	if stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
}

// rustCshareApp is rustApp with the stack up, its signpost pointing at port
// 8000, the app listening there, and a Cloudflared that records its calls.
func rustCshareApp(t *testing.T) (*App, *[][]string) {
	t.Helper()
	a, _, _ := rustApp(t)
	withDatabase(a)
	a.PortFree = func(int) bool { return false }
	var calls [][]string
	a.Cloudflared = func(args ...string) int {
		calls = append(calls, args)
		return 0
	}
	return a, &calls
}

// A Rust app runs on the Mac, so the tunnel goes to the port it listens on,
// which is the one its signpost points at.
func TestCshareTunnelsToARustAppsOwnPort(t *testing.T) {
	a, calls := rustCshareApp(t)
	if code := a.Main(words("cshare jenny@example.com")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if want := [][]string{words("tunnel --url http://127.0.0.1:8000 --allowed-mail jenny@example.com")}; !reflect.DeepEqual(*calls, want) {
		t.Errorf("cloudflared calls = %v, want %v", *calls, want)
	}
}

func TestCshareRefusesARustAppThatIsntThere(t *testing.T) {
	t.Run("the stack isn't running", func(t *testing.T) {
		a, calls := rustCshareApp(t)
		a.Output = fakeOutput(nil)
		if code := a.Main(words("cshare")); code != 1 || len(*calls) != 0 || !strings.Contains(errText(a), "bothy start starts it") {
			t.Errorf("exit %d, calls %v, stderr %q", code, *calls, errText(a))
		}
	})
	t.Run("the app isn't listening", func(t *testing.T) {
		a, calls := rustCshareApp(t)
		a.PortFree = func(int) bool { return true }
		if code := a.Main(words("cshare")); code != 1 || len(*calls) != 0 || !strings.Contains(errText(a), "nothing is listening on port 8000") {
			t.Errorf("exit %d, calls %v, stderr %q", code, *calls, errText(a))
		}
	})
}

// While public/hot exists Laravel sends pages to Vite's dev server for
// their scripts, which only works on the developer's own Mac.
func TestCshareWarnsAboutViteDevServerFile(t *testing.T) {
	a, calls, _, stderr := cshareApp(t, 0)
	writeFile(t, filepath.Join(a.Dir, "public", "hot"), "http://localhost:5173")
	if code := a.Main(words("cshare")); code != 0 || len(*calls) != 1 {
		t.Errorf("exit %d, calls %v", code, *calls)
	}
	if !strings.Contains(stderr.String(), "public/hot exists") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestCshareDryRunForARustApp(t *testing.T) {
	a, _ := rustCshareApp(t)
	if code := a.Main(words("--dry-run cshare")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if want := "cloudflared tunnel --url http://127.0.0.1:PORT  # PORT is the one the app listens on\n"; outText(a) != want {
		t.Errorf("stdout = %q, want %q", outText(a), want)
	}
}
