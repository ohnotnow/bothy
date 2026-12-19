package bothy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// A Laravel for Rust app runs on the Mac, not in a container. Its
// compose.dev.yml holds the services around it, and gives appserver, which
// in a PHP app is the app itself, to a "signpost": a container that does
// nothing but carry the proxy's labels, with the app's address on the Mac in
// its loadbalancer.server.url label. bothy keeps no state, so the port the
// app listens on lives in that label: start picks it and hands it to compose
// as SERVER_PORT, and everything else reads it back from Docker.
const (
	portEnv      = "SERVER_PORT"
	firstAppPort = 8000
	appPortTries = 100
	// how long start waits for the proxy to pick up the app's route
	routeTries = 16
	routeWait  = 500 * time.Millisecond
)

// phpOnly are the commands that run PHP in the app container, and what bothy
// says in their place in a Laravel for Rust app, whose appserver container
// is a signpost with nothing in it to run.
var phpOnly = map[string]string{
	"composer": "composer is for PHP apps. A Laravel for Rust app's packages are crates: bothy cargo add, bothy cargo remove and bothy cargo update.",
	"tinker":   "tinker is not supported by Laravel for Rust (yet)",
	"shell":    noShell,
	"ssh":      noShell,
	"pest":     "pest is for PHP apps. bothy test runs a Laravel for Rust app's tests.",
	"lint":     noPint,
	"pint":     noPint,
	"ci":       "bothy ci doesn't cover Laravel for Rust apps yet. bothy test runs the tests, bothy cargo fmt --check checks the formatting, and bothy cargo clippy checks the code.",
}

const (
	noShell = "there is no app container to open a shell in: a Laravel for Rust app runs on this Mac. bothy mysql opens its database."
	noPint  = "pint is for PHP apps. bothy cargo fmt formats a Laravel for Rust app's code, and bothy cargo clippy checks it."
)

// isRustApp reports whether the app folder holds a Laravel for Rust app.
func (a *App) isRustApp() bool {
	return fileExists(filepath.Join(a.Dir, "Cargo.toml"))
}

// signpostURL matches the label a signpost names the app's address with.
var signpostURL = regexp.MustCompile(`loadbalancer\.server\.url=http://host\.docker\.internal:(\d+)`)

// signpostPort reads `docker compose ps --format json` and returns the port
// a running signpost points at, or 0 when there is none.
func signpostPort(ps []byte) int {
	m := signpostURL.FindSubmatch(ps)
	if m == nil {
		return 0
	}
	port, _ := strconv.Atoi(string(m[1]))
	return port
}

// appPort asks Docker which port the running signpost points at: 0 when the
// stack isn't up or has no signpost.
func (a *App) appPort() int {
	out, err := a.Output(compose("ps", "--format", "json"))
	if err != nil {
		return 0
	}
	return signpostPort(out)
}

// internetLabel is the label a Rust app's compose.dev.yml gives its signpost
// when the app has to reach the internet while it runs. Without it the app
// can reach only this machine.
const internetLabel = "bothy.internet=true"

// internetAllowed matches internetLabel as one whole label in the output of
// `docker compose ps --format json`, where a service's labels are a
// comma-separated list inside a JSON string.
var internetAllowed = regexp.MustCompile(`[",]` + regexp.QuoteMeta(internetLabel) + `[",]`)

// internet reports whether the app may reach the internet. It asks Docker
// for the running stack's labels, as it does for the app's port, so an edit
// to compose.dev.yml changes nothing until the developer's next start.
func (a *App) internet() bool {
	out, err := a.Output(compose("ps", "--format", "json"))
	return err == nil && internetAllowed.Match(out)
}

// prepareRust readies start or rebuild for a Rust app: it picks the port the
// app will listen on and sets SERVER_PORT for compose. bothy always sets it,
// as it does BOTHY_BIND, so a value in the shell or the app's .env can't
// point the proxy somewhere else.
func (a *App) prepareRust() int {
	port := firstAppPort
	if a.dryRun {
		fmt.Fprintf(a.Stdout, "# %s is %d, or the next free port if something is using it:\n", portEnv, port)
	} else if port = a.pickAppPort(); port == 0 {
		fmt.Fprintf(a.Stderr, "bothy: no free port for the app from %d to %d\n", firstAppPort, firstAppPort+appPortTries-1)
		return 1
	}
	a.port = port
	if err := os.Setenv(portEnv, strconv.Itoa(port)); err != nil {
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return 1
	}
	return 0
}

// pickAppPort returns the port a running signpost already points at, since
// the app may be listening on it, or else the first free port from 8000;
// 0 when there is none.
func (a *App) pickAppPort() int {
	if port := a.appPort(); port != 0 {
		return port
	}
	for port := firstAppPort; port < firstAppPort+appPortTries; port++ {
		if a.PortFree == nil || a.PortFree(port) {
			return port
		}
	}
	return 0
}

// portFree reports whether nothing on this machine is listening on port. It
// tries to connect before it tries to listen: a program listening on every
// address doesn't stop a second one listening on 127.0.0.1 alone.
func portFree(port int) bool {
	addr := net.JoinHostPort(loopback, strconv.Itoa(port))
	if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		conn.Close()
		return false
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// routeReady waits for the proxy to learn the route to host, which takes it
// a couple of seconds after the signpost starts. Until the app is running a
// route answers 502 (nothing behind it), and a missing one answers 404. It
// reports false only when the proxy still has no route at the end, and
// returns the status of the last answer (0 when it couldn't ask).
func (a *App) routeReady(host string) (bool, int) {
	if a.RouteStatus == nil || host == "" {
		return true, 0
	}
	var err error
	var status int
	for i := 0; i < routeTries; i++ {
		if status, err = a.RouteStatus(host); err == nil && status != http.StatusNotFound {
			return true, status
		}
		a.sleep(routeWait)
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: couldn't check that the proxy has a route to %s: %v\n", host, err)
		return true, 0
	}
	return false, status
}

// routeStatus asks the bothy proxy on this machine for https://host/ and
// returns the HTTP status. It connects to 127.0.0.1 whatever host resolves
// to, and checks the certificate as a browser would.
func routeStatus(host string) (int, error) {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, net.JoinHostPort(loopback, "443"))
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get("https://" + host + "/")
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

func (a *App) sleep(d time.Duration) {
	if a.Sleep != nil {
		a.Sleep(d)
		return
	}
	time.Sleep(d)
}

// started ends start and rebuild: it prints the app's addresses, after
// waiting, for a Rust app, until the proxy has its route. The wait's GET /
// is the app's first request, so a 500 there (on a fresh database, usually
// the sessions table missing) is worth a warning, though the app is running.
func (a *App) started() int {
	routed, status, host := true, 0, ""
	if a.port != 0 {
		if _, hosts, ok := a.composePs(); ok && len(hosts) > 0 && hosts[0].Service == appService {
			host = hosts[0].Host
			routed, status = a.routeReady(host)
		}
	}
	fmt.Fprintln(a.Stdout)
	code := a.info()
	if !routed {
		fmt.Fprintf(a.Stderr, "bothy: the proxy has no route to %s, so that address won't work. Run bothy stop, then bothy start.\n", host)
		return 1
	}
	if status == http.StatusInternalServerError {
		log := a.appLogPath()
		fmt.Fprintf(a.Stderr, "bothy: the app is running, but https://%s/ answered 500 Internal Server Error. On a fresh database that is usually migrations that haven't run: bothy artisan migrate. The end of the app's output (%s):\n%s", host, log, logTail(log))
	}
	return code
}
