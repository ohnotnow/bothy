package bothy

// cmdAudit checks the app's dependencies against the published security
// advisories: composer audit in a PHP app, cargo audit in a Laravel for Rust
// app. Both still work by their own names; this is one name for either, for
// a developer moving between the two kinds of app.
func cmdAudit(a *App, args []string) int {
	if a.isRustApp() {
		return cmdCargo(a, append([]string{"audit"}, args...))
	}
	return cmdComposer(a, append([]string{"audit"}, args...))
}
