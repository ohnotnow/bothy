package bothy

import (
	"strings"
	"testing"
)

// In a PHP app bothy audit is composer audit in the app container.
func TestAuditInAPhpAppRunsComposerAudit(t *testing.T) {
	a, calls, _, _ := fakeApp(t, true)
	if code := a.Main(words("audit --locked")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(*calls) != 1 || !strings.HasSuffix(strings.Join((*calls)[0], " "), "appserver composer audit --locked") {
		t.Errorf("calls: %q", *calls)
	}
}
