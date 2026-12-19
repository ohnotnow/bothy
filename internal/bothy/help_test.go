package bothy

import (
	"strings"
	"testing"
)

// --help on one of bothy's own commands prints that command's line and runs
// nothing, even outside an app folder.
func TestCommandHelpPrintsTheCommandsLine(t *testing.T) {
	cases := map[string]string{
		"ls --help":      "Usage: bothy ls\n",
		"volumes -h":     "Usage: bothy volumes\n",
		"version --help": "Usage: bothy version\n",
		"info --help":    "Usage: bothy info\n",
		"start --help":   "Usage: bothy start [--lan]\n",
		"cshare --help":  "Usage: bothy cshare [email...]\n",
	}
	for args, want := range cases {
		t.Run(args, func(t *testing.T) {
			a, calls, stdout, stderr := fakeApp(t, false)
			if code := a.Main(words(args)); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if !strings.HasPrefix(stdout.String(), want) || len(*calls) != 0 {
				t.Errorf("stdout %q, docker %q", stdout.String(), *calls)
			}
		})
	}
}

// A command that passes its arguments on leaves --help to that program.
func TestPassThroughCommandsLeaveHelpToTheirProgram(t *testing.T) {
	a, calls, stdout, _ := fakeApp(t, true)
	if code := a.Main(words("artisan migrate --help")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(*calls) != 1 || !strings.HasSuffix(strings.Join((*calls)[0], " "), "php artisan migrate --help") || strings.Contains(stdout.String(), "Usage: bothy") {
		t.Errorf("docker %q, stdout %q", *calls, stdout.String())
	}
}
