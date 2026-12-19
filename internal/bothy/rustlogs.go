package bothy

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// bothy logs in a Laravel for Rust app. The app runs on the Mac, and its
// appserver container is a signpost that never logs anything, so "appserver"
// means the app's own output: the file start sends it to. Other services
// are still docker's, and with no service named both are shown, as compose
// shows every service.
const (
	appLogPrefix = "app  | "
	appLogWait   = 250 * time.Millisecond
)

// logsWanted is what bothy logs was asked for in a Rust app.
type logsWanted struct {
	compose    []string // the arguments for docker compose logs, without appserver
	app        bool     // the app's output is wanted
	containers bool     // so are docker's logs
	follow     bool
	tail       int  // the last lines wanted, or -1 for all
	prefix     bool // lines start with the service's name
}

// parseLogs reads the arguments of docker compose logs: which services are
// named, and the three options the app's output honours too (-f, --tail and
// --no-log-prefix).
func parseLogs(args []string) logsWanted {
	w := logsWanted{tail: -1, prefix: true}
	named := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := strings.Cut(arg, "=")
		switch {
		case name == "--tail" || name == "-n":
			if !hasValue && i+1 < len(args) {
				i++
				value = args[i]
				w.compose = append(w.compose, arg)
				arg = value
			}
			if n, err := strconv.Atoi(value); err == nil && n >= 0 {
				w.tail = n
			}
		case arg == "--since" || arg == "--until" || arg == "--index":
			// these take a value, which isn't a service's name
			w.compose = append(w.compose, arg)
			if i+1 < len(args) {
				i++
				arg = args[i]
			}
		case arg == "--follow", strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "f"):
			w.follow = true
		case arg == "--no-log-prefix":
			w.prefix = false
		case !strings.HasPrefix(arg, "-"):
			named++
			if arg == appService {
				w.app = true
				continue
			}
			w.containers = true
		}
		w.compose = append(w.compose, arg)
	}
	if named == 0 {
		w.app, w.containers = true, true
	}
	return w
}

// appLogPath is the file bothy start sends a Rust app's output to.
func (a *App) appLogPath() string {
	return filepath.Join(realPath(a.Dir), "target", appDir, "app.log")
}

func (a *App) rustLogs(args []string) int {
	w := parseLogs(args)
	docker := compose(append([]string{"logs"}, w.compose...)...)
	if !w.app {
		return a.Run(docker)
	}
	path := a.appLogPath()
	if a.dryRun {
		if w.containers {
			a.Run(docker)
		}
		fmt.Fprintf(a.Stdout, "# and the app's own output, from %s\n", path)
		return 0
	}
	prefix := ""
	if w.prefix {
		prefix = appLogPrefix
	}
	if !w.follow {
		code := 0
		if w.containers {
			code = a.Run(docker)
		}
		if !fileExists(path) {
			fmt.Fprintln(a.Stderr, "bothy: the app has no output yet (bothy start runs it)")
			return code
		}
		a.appLog(path, prefix, w.tail, nil)
		return code
	}

	stop := make(chan struct{})
	wait := func() bool {
		select {
		case <-stop:
			return false
		case <-time.After(appLogWait):
			return true
		}
	}
	if w.containers {
		// docker follows its services until ctrl-c; the app's output is
		// followed beside it, and stops with it
		done := make(chan struct{})
		go func() {
			a.appLog(path, prefix, w.tail, wait)
			close(done)
		}()
		code := a.Run(docker)
		close(stop)
		<-done
		return code
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	defer signal.Stop(sigs)
	go func() {
		<-sigs
		close(stop)
	}()
	a.appLog(path, prefix, w.tail, wait)
	return 0
}

// appLog prints the app's output from the file at path, each line behind
// prefix: its last tail lines, or all of it when tail is below 0. With a
// wait it then follows the file, printing what the app adds each time wait
// returns true, until wait returns false. A file that shrinks was started
// afresh by bothy start, so it is read from the top again.
func (a *App) appLog(path, prefix string, tail int, wait func() bool) {
	data, _ := os.ReadFile(path)
	seen := int64(len(data))
	lines := strings.SplitAfter(string(data), "\n")
	rest := lines[len(lines)-1] // a last line the app hasn't finished
	lines = lines[:len(lines)-1]
	if tail >= 0 && len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	for _, line := range lines {
		fmt.Fprint(a.Stdout, prefix, line)
	}
	if wait == nil && rest != "" {
		fmt.Fprintln(a.Stdout, prefix+rest)
	}
	for wait != nil && wait() {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if info.Size() < seen {
			seen, rest = 0, ""
		}
		if info.Size() == seen {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		more := make([]byte, info.Size()-seen)
		n, _ := f.ReadAt(more, seen)
		f.Close()
		seen += int64(n)
		added := strings.SplitAfter(rest+string(more[:n]), "\n")
		rest = added[len(added)-1]
		for _, line := range added[:len(added)-1] {
			fmt.Fprint(a.Stdout, prefix, line)
		}
	}
}
