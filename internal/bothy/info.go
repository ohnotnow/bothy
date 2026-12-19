package bothy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
)

// Ports that are not web pages, so info prints host:port instead of a URL.
var plainPorts = map[int]bool{3306: true, 6379: true, 1025: true}

type published struct {
	Service string
	Host    string
	Port    int
	Target  int
	Open    bool // published on every interface, not only loopback
}

// wildcard reports whether docker published a port on every interface.
func wildcard(host string) bool {
	return host == "" || host == anyAddr || host == "::"
}

// routed is a hostname the proxy sends to one of the app's services.
type routed struct {
	Service string
	Host    string
}

// label is what info calls a routed hostname: "app" for the app server,
// otherwise the service's name (e.g. the mail catcher at mail-<app>).
func (r routed) label() string {
	if r.Service == appService {
		return "app"
	}
	return r.Service
}

// traefikHost finds the hostnames in traefik router rules: Host(`x`).
var traefikHost = regexp.MustCompile("Host\\(`([^`]+)`\\)")

// parsePublished reads `docker compose ps --format json`, which prints one
// JSON object per line, and returns each port published on the host and
// every hostname the proxy routes to the app's services, the app server's
// first.
func parsePublished(out []byte) ([]published, []routed, error) {
	type row struct {
		Service    string
		Labels     string
		Publishers []struct {
			URL           string
			TargetPort    int
			PublishedPort int
		}
	}
	// Current compose prints one object per line; older versions printed one
	// JSON array.
	var rows []row
	if trimmed := bytes.TrimSpace(out); len(trimmed) > 0 && trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return nil, nil, fmt.Errorf("reading docker compose ps output: %w", err)
		}
	} else {
		sc := bufio.NewScanner(bytes.NewReader(out))
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024) // label lists make long lines
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var r row
			if err := json.Unmarshal(line, &r); err != nil {
				return nil, nil, fmt.Errorf("reading docker compose ps output: %w", err)
			}
			rows = append(rows, r)
		}
		if err := sc.Err(); err != nil {
			return nil, nil, err
		}
	}

	var found []published
	var hosts []routed
	seenHost := map[string]bool{}
	seenPort := map[string]int{} // index into found
	for _, r := range rows {
		for _, m := range traefikHost.FindAllStringSubmatch(r.Labels, -1) {
			if !seenHost[m[1]] {
				seenHost[m[1]] = true
				hosts = append(hosts, routed{r.Service, m[1]})
			}
		}
		for _, p := range r.Publishers {
			if p.PublishedPort == 0 {
				continue // exposed inside Docker only
			}
			// The same port on IPv4 and IPv6 is one line, open if either
			// family is open: 127.0.0.1 on one and :: on the other is open.
			key := fmt.Sprintf("%s/%d/%d", r.Service, p.TargetPort, p.PublishedPort)
			if i, ok := seenPort[key]; ok {
				found[i].Open = found[i].Open || wildcard(p.URL)
				continue
			}
			seenPort[key] = len(found)
			found = append(found, published{r.Service, p.URL, p.PublishedPort, p.TargetPort, wildcard(p.URL)})
		}
	}
	sort.SliceStable(hosts, func(i, j int) bool {
		return hosts[i].Service == appService && hosts[j].Service != appService
	})
	return found, hosts, nil
}

// address renders a published port the way a person would use it. lan is
// the host to show for a port open to the network.
func (p published) address(lan string) string {
	host := p.Host
	if wildcard(host) {
		host = lan
	}
	if plainPorts[p.Target] {
		return fmt.Sprintf("%s:%d", host, p.Port)
	}
	return fmt.Sprintf("http://%s:%d", host, p.Port)
}

// dbDetails asks the database container for the login a GUI client needs.
// It is a local development password, so printing it is fine. Returns "" if
// it can't get all three.
func (a *App) dbDetails() string {
	db, user, password, ok := a.dbLogin()
	if !ok {
		return ""
	}
	return fmt.Sprintf("database %s, user %s, password %s", db, user, password)
}

// dbLogin asks the database container for its database's name and the login
// the app uses. ok is false if it can't get them.
func (a *App) dbLogin() (db, user, password string, ok bool) {
	script := `printf '%s\n%s\n%s\n' "$MARIADB_DATABASE" "$MARIADB_USER" "$MARIADB_PASSWORD"`
	out, err := a.Output(compose("exec", "-T", dbService, "sh", "-c", script))
	if err != nil {
		return "", "", "", false
	}
	f := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(f) != 3 || f[0] == "" || f[1] == "" {
		return "", "", "", false
	}
	return f[0], f[1], f[2], true
}

// s3Login asks a service for the login of an S3 server (RustFS) running in
// it, for its web console. Asking the container's own environment finds it
// whatever the app calls the service. A local development password, like the
// database's. Returns "" for a service that isn't one, or has no shell.
func (a *App) s3Login(service string) string {
	script := `printf '%s\n%s\n' "$RUSTFS_ACCESS_KEY" "$RUSTFS_SECRET_KEY"`
	out, err := a.Output(compose("exec", "-T", service, "sh", "-c", script))
	if err != nil {
		return ""
	}
	f := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(f) != 2 || f[0] == "" || f[1] == "" {
		return ""
	}
	return fmt.Sprintf("user %s, password %s", f[0], f[1])
}

func cmdInfo(a *App, args []string) int {
	if len(args) > 0 {
		return a.usageError("info takes no arguments")
	}
	return a.info()
}

// composePs asks Docker for the app's published ports and routed hostnames.
// It reports a failure itself and returns false.
func (a *App) composePs() ([]published, []routed, bool) {
	out, err := a.Output(compose("ps", "--format", "json"))
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: asking docker for the app's ports: %v\n", err)
		return nil, nil, false
	}
	ps, hosts, err := parsePublished(out)
	if err != nil {
		fmt.Fprintf(a.Stderr, "bothy: %v\n", err)
		return nil, nil, false
	}
	return ps, hosts, true
}

func (a *App) info() int {
	ps, hosts, ok := a.composePs()
	if !ok {
		return 1
	}
	if len(ps)+len(hosts) == 0 {
		fmt.Fprintf(a.Stdout, "%s has nothing running with a port (bothy start starts it).\n", filepath.Base(a.Dir))
		return 0
	}
	lan := a.lanHost(ps)
	w := tabwriter.NewWriter(a.Stdout, 0, 0, 2, ' ', 0)
	for _, h := range hosts {
		extra := ""
		if h.Service == appService && a.isRustApp() {
			extra = a.macPortNote()
		}
		if h.Service != appService {
			if l := a.s3Login(h.Service); l != "" {
				extra = "  (" + l + ")"
			}
		}
		fmt.Fprintf(w, "%s\thttps://%s%s\n", h.label(), h.Host, extra)
	}
	for _, p := range ps {
		extra := ""
		if p.Service == dbService {
			if d := a.dbDetails(); d != "" {
				extra = "  (" + d + ")"
			}
		}
		if p.Open {
			extra = "  (open to the network)" + extra
		}
		fmt.Fprintf(w, "%s\t%s%s\n", p.Service, p.address(lan), extra)
	}
	w.Flush()
	a.bindNote(ps)
	return 0
}

// macPortNote says where a Laravel for Rust app runs, for the line with its
// address: on this Mac, on the port the signpost points at.
func (a *App) macPortNote() string {
	port := a.appPort()
	if port == 0 {
		return ""
	}
	if a.PortFree != nil && a.PortFree(port) {
		return fmt.Sprintf("  (the app runs on this Mac, on port %d: nothing is listening there yet)", port)
	}
	if a.LanOpen != nil && a.LanOpen(port) && a.LanAddress != nil {
		return fmt.Sprintf("  (the app runs on this Mac, on port %d, open to the network at http://%s:%d)", port, a.LanAddress(), port)
	}
	return fmt.Sprintf("  (the app runs on this Mac, on port %d)", port)
}

// lanHost is the host info shows for ports open to the network: this
// machine's local network address, so it can be typed into a phone, or
// 127.0.0.1 when there isn't one (offline, say). Only looked up when a port
// is open.
func (a *App) lanHost(ps []published) string {
	if a.LanAddress == nil || !slices.ContainsFunc(ps, func(p published) bool { return p.Open }) {
		return loopback
	}
	if addr := a.LanAddress(); addr != "" {
		return addr
	}
	return loopback
}

// bindNote follows start's and rebuild's addresses with what the developer
// needs to know about the network: a warning when something is open without
// --lan, or what --lan opened and that the next plain start closes it.
func (a *App) bindNote(ps []published) {
	if a.bind == "" {
		return // plain info: the labels are enough
	}
	var open []string
	for _, p := range ps {
		if p.Open && !slices.Contains(open, p.Service) {
			open = append(open, p.Service)
		}
	}
	if a.bind == anyAddr && a.port != 0 {
		open = append(open, "the app") // a Rust app, which listens on the Mac itself
	}
	list := strings.Join(open, ", ")
	switch {
	case a.bind == loopback && len(open) > 0:
		fmt.Fprintf(a.Stderr, "\nbothy: warning: open to the network without --lan: %s (%s publishes on every interface, not %s)\n", list, ComposeFile, loopback)
	case a.bind == anyAddr && len(open) == 0:
		fmt.Fprintf(a.Stderr, "\nbothy: --lan opened nothing: %s doesn't publish a port on ${%s}.\n", ComposeFile, bindEnv)
	case a.bind == anyAddr:
		fmt.Fprintf(a.Stdout, "\nOpen to the network until the next start without --lan: %s.\n", list)
	}
}
