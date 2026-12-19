package bothy

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// cmdCshare puts the app on a public address until ctrl-c, so someone outside
// the developer's own network can look at it: a Cloudflare quick tunnel
// (`cloudflared tunnel --url`) to the port Docker gave the app server on
// loopback, or for a Rust app the port the app itself listens on. Nothing
// else is opened, and nothing is left behind when it stops.
//
// Each argument is an email address cloudflared limits the address to
// (--allowed-mail): a visitor then has to enter a code Cloudflare emails them.
func cmdCshare(a *App, emails []string) int {
	for _, e := range emails {
		if strings.HasPrefix(e, "-") || !strings.Contains(e, "@") {
			return a.usageError("cshare only takes the email addresses allowed to open the app, e.g. bothy cshare jenny@example.com")
		}
	}
	tunnel := func(port string) []string {
		args := []string{"tunnel", "--url", "http://" + loopback + ":" + port}
		for _, e := range emails {
			args = append(args, "--allowed-mail", e)
		}
		return args
	}
	if a.dryRun {
		whose := "Docker gave " + appService
		if a.isRustApp() {
			whose = "the app listens on"
		}
		fmt.Fprintln(a.Stdout, "cloudflared "+shellJoin(tunnel("PORT"))+"  # PORT is the one "+whose)
		return 0
	}
	if !a.Interactive {
		fmt.Fprintln(a.Stderr, "bothy: cshare puts the app on the public internet until ctrl-c, so it needs a terminal")
		return 1
	}
	if a.Cloudflared == nil {
		fmt.Fprintln(a.Stderr, "bothy: cshare runs cloudflared, and it isn't on your PATH (brew install cloudflared)")
		return 1
	}
	port := 0
	if a.isRustApp() {
		// the app runs on this Mac, on the port its signpost points at
		if port = a.appPort(); port == 0 {
			fmt.Fprintf(a.Stderr, "bothy: %s isn't running (bothy start starts it)\n", filepath.Base(a.Dir))
			return 1
		}
		if a.PortFree != nil && a.PortFree(port) {
			fmt.Fprintf(a.Stderr, "bothy: nothing is listening on port %d, where the app should be. Run bothy start again.\n", port)
			return 1
		}
	} else {
		ps, _, ok := a.composePs()
		if !ok {
			return 1
		}
		i := slices.IndexFunc(ps, func(p published) bool { return p.Service == appService })
		if i < 0 {
			fmt.Fprintf(a.Stderr, "bothy: %s has no %s running with a published port (bothy start starts it)\n", filepath.Base(a.Dir), appService)
			return 1
		}
		port = ps[i].Port
	}
	// Laravel, PHP and Rust alike, points its pages at Vite's dev server
	// while this file exists, and a visitor can't reach that
	if fileExists(filepath.Join(a.Dir, "public", "hot")) {
		fmt.Fprintln(a.Stderr, "bothy: public/hot exists, so the app's pages load their scripts from Vite's dev server on this Mac, which a visitor can't reach. Stop the dev server (or delete public/hot) and run bothy assets.")
	}

	fmt.Fprintf(a.Stdout, "Sharing %s on a public Cloudflare address until you press ctrl-c.\n", filepath.Base(a.Dir))
	if len(emails) == 0 {
		fmt.Fprintln(a.Stdout, "Anyone who has the address cloudflared prints below can open it.")
	} else {
		fmt.Fprintf(a.Stdout, "Only %s can open it, with a code Cloudflare emails them.\n", strings.Join(emails, ", "))
	}
	fmt.Fprintln(a.Stdout)
	return a.Cloudflared(tunnel(fmt.Sprint(port))...)
}

// findCloudflared returns a function that runs cloudflared attached to the
// terminal, or nil if it isn't on PATH.
func findCloudflared() func(args ...string) int {
	path, err := exec.LookPath("cloudflared")
	if err != nil {
		return nil
	}
	return func(args ...string) int {
		cmd := exec.Command(path, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return runToEnd("cloudflared", cmd)
	}
}
