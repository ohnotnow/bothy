package bothy

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseLogs(t *testing.T) {
	cases := []struct {
		args string
		want logsWanted
	}{
		{"", logsWanted{app: true, containers: true, tail: -1, prefix: true}},
		{"appserver", logsWanted{app: true, tail: -1, prefix: true}},
		{"--tail 50 appserver", logsWanted{compose: words("--tail 50"), app: true, tail: 50, prefix: true}},
		{"-f database", logsWanted{compose: words("-f database"), containers: true, follow: true, tail: -1, prefix: true}},
		{"--tail=5 --follow appserver database", logsWanted{compose: words("--tail=5 --follow database"), app: true, containers: true, follow: true, tail: 5, prefix: true}},
		{"-n 3 -t", logsWanted{compose: words("-n 3 -t"), app: true, containers: true, tail: 3, prefix: true}},
		{"--since 10m", logsWanted{compose: words("--since 10m"), app: true, containers: true, tail: -1, prefix: true}},
		{"--no-log-prefix --tail all appserver", logsWanted{compose: words("--no-log-prefix --tail all"), app: true, tail: -1}},
	}
	for _, c := range cases {
		var args []string
		if c.args != "" {
			args = words(c.args)
		}
		if got := parseLogs(args); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q:\n got %+v\nwant %+v", c.args, got, c.want)
		}
	}
}

// logsApp is rustApp with three lines of output from the app.
func logsApp(t *testing.T) (*App, *[][]string, string) {
	t.Helper()
	a, calls, _ := rustApp(t)
	project, _ := filepath.EvalSymlinks(a.Dir)
	path := filepath.Join(project, "target", "bothy", "app.log")
	writeFile(t, path, "one\ntwo\nthree\n")
	return a, calls, path
}

// In a Rust app appserver is a signpost that logs nothing, so the name
// means the app's own output.
func TestRustLogsAppserverIsTheAppsOutput(t *testing.T) {
	a, calls, _ := logsApp(t)
	if code := a.Main(words("logs --tail 2 appserver")); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errText(a))
	}
	if len(*calls) != 0 {
		t.Errorf("docker ran: %q", *calls)
	}
	if got := outText(a); got != "app  | two\napp  | three\n" {
		t.Errorf("stdout %q", got)
	}
}

func TestRustLogsWithNoServiceShowsDockersAndTheApps(t *testing.T) {
	a, calls, _ := logsApp(t)
	if code := a.Main(words("logs")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if want := [][]string{words("compose -f compose.dev.yml logs")}; !reflect.DeepEqual(*calls, want) {
		t.Errorf("docker calls %q, want %q", *calls, want)
	}
	if got := outText(a); got != "app  | one\napp  | two\napp  | three\n" {
		t.Errorf("stdout %q", got)
	}
}

func TestRustLogsOfAnotherServiceAreDockers(t *testing.T) {
	a, calls, _ := logsApp(t)
	if code := a.Main(words("logs -f database")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if want := [][]string{words("compose -f compose.dev.yml logs -f database")}; !reflect.DeepEqual(*calls, want) {
		t.Errorf("docker calls %q, want %q", *calls, want)
	}
	if outText(a) != "" {
		t.Errorf("stdout %q", outText(a))
	}
}

func TestRustLogsBeforeTheAppHasRun(t *testing.T) {
	a, _, path := logsApp(t)
	os.Remove(path)
	if code := a.Main(words("logs appserver")); code != 0 {
		t.Errorf("exit %d", code)
	}
	if !strings.Contains(errText(a), "the app has no output yet") {
		t.Errorf("stderr %q", errText(a))
	}
}

func TestRustLogsDryRun(t *testing.T) {
	a, _, path := logsApp(t)
	if code := a.Main(words("--dry-run logs --tail 5")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	want := "docker compose -f compose.dev.yml logs --tail 5\n# and the app's own output, from " + path + "\n"
	if got := outText(a); got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
}

func TestAppLogFollowsWhatTheAppAdds(t *testing.T) {
	a, _, path := logsApp(t)
	add := func(s string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(s)
		f.Close()
	}
	steps := []func(){
		func() { add("four\n") },
		func() { add("fi") }, // a line the app hasn't finished
		func() { add("ve\nsix\n") },
		func() {},                              // nothing new
		func() { writeFile(t, path, "new\n") }, // bothy start began the file again
	}
	i := 0
	wait := func() bool {
		if i == len(steps) {
			return false
		}
		steps[i]()
		i++
		return true
	}
	a.appLog(path, "app  | ", 1, wait)
	want := "app  | three\napp  | four\napp  | five\napp  | six\napp  | new\n"
	if got := outText(a); got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
}

func TestAppLogShowsAnUnfinishedLastLine(t *testing.T) {
	a, _, path := logsApp(t)
	writeFile(t, path, "one\ntw")
	a.appLog(path, "", -1, nil)
	if got := outText(a); got != "one\ntw\n" {
		t.Errorf("stdout %q", got)
	}
}
