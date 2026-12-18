# Technical Overview

Last updated: 2026-12-18

## What This Is

A small Go command-line tool that turns short commands (`bothy start`, `bothy artisan migrate`) into `docker compose -f compose.dev.yml ...` calls for the Laravel app in the current folder, and runs one shared Traefik proxy so each app is served at `https://<app>.bothy.localhost`.

The README covers what each command does for a user. This file covers how the code is put together.

## Stack

- Go 1.27 (`go.mod` says 1.27.3; releases are built with the latest stable Go)
- One dependency: `github.com/mattn/go-isatty` (terminal detection)
- Standard library only for flags (`flag.FlagSet`), HTTP, gzip and tests
- At run time it shells out to `docker`, and where needed `mkcert`, `npm`, `git`, `cloudflared`, and `cargo` through `/usr/bin/sandbox-exec`

## Directory Structure

```
main.go                  Entry point: hands the embedded skills to bothy.Main
claudefiles.go           //go:embed claude (must sit at the repo root)
claude/skills/           The agent skills built into the binary
  bothy/                   working in an app run by bothy, with reference/rust/compose.dev.yml for a Rust app
  bothy-lando-migrate/     moving an app off lando, with reference/ files it copies
internal/bothy/          All the code, one package
  sandbox/                 the macOS sandbox rules bothy cargo runs under, built into the binary
Makefile                 make install: build from a clone, stamped as a source build
.github/workflows/release.yml   Test, build four binaries and publish on a v*.*.* tag
```

## How a Command Runs

`bothy.Main` (`app.go`) builds an `App` and calls `App.Main`, which parses the one global flag (`--dry-run`), looks the command up in the `commands` table and calls its `cmdX(a *App, args []string) int`. The return value is the exit code.

- **The `commands` table in `app.go` is the list of commands.** Each row has the name, usage, help summary, whether it needs a `compose.dev.yml` in the current folder, and the function. Help is printed from it.
- **`App` holds everything that touches the outside world as a field:** `Run`, `Output` and `Pipe` run docker three ways (attached, captured, redirected); `Mkcert`, `Npm`, `Git` and `Cloudflared` run those tools and are nil when one isn't installed; `Host` runs any program on the Mac with a given environment (`bothy cargo` uses it), with `CargoPath`, `SandboxExec`, `GOOS` and `XcodeDir` beside it; `Now`, `LanAddress` and `TryBinary` are swappable for the same reason. Tests replace them.
- **`--dry-run` swaps `App.Run` for a function that prints the docker command.** Commands that do more than call `Run` check `a.dryRun` themselves and print what they would do.
- **`App.Interactive` is true when stdin and stdout are both terminals.** Without a terminal, `compose exec` gets `-T`, and nothing prompts: a command either carries on with a warning or refuses, depending on what is at stake.

## Conventions Hard-Coded

| What | Value | Where |
| --- | --- | --- |
| Compose file | `compose.dev.yml` in the current folder; parents are not searched | `app.go` |
| App service | `appserver` | `compose.go` |
| Database service | `database`, MariaDB, credentials read from its own `MARIADB_*` environment | `database.go` |
| Project name | ends in `-dev`; the only marker `bothy volumes` has | `volumes.go` |
| Default seeder | `TestDataSeeder` | `compose.go` |
| Address | `*.bothy.localhost`, one level only (wildcard certificate) | `certs.go` |
| Bind address | `BOTHY_BIND`, always set by `start` and `rebuild` | `compose.go` |
| Watched folder | `resources/` | `watch.go` |
| Rust app | a `Cargo.toml` in the current folder | `rust.go` |
| Rust app's port | `SERVER_PORT`, always set by `start` and `rebuild`: 8000 or the next free port | `rust.go` |

## No State

bothy keeps no record of what is running. `ls`, `poweroff`, `info` and `volumes` ask Docker each time and parse its JSON output (`projects.go`, `info.go`, `volumes.go`). A project counts as bothy's when it was started from a `compose.dev.yml`; a volume when its project name ends in `-dev`.

What it does write:

- **Its config folder** (`os.UserConfigDir()/bothy`, on a Mac `~/Library/Application Support/bothy`): `proxy-compose.yml`, `traefik-dynamic.yml` and `certs/`. All three are rewritten or renewed by `start`, so hand edits don't last.
- **The system temp folder:** the backup `db-import` takes before a wipe, and a fresh folder for each `bothy cargo` run, removed when it ends.
- **The app's `target/` folder:** `bothy cargo` creates it before running cargo.
- **`~/.claude/skills/`:** only through `install-skills`.
- **The app's `.gitignore` and `.dockerignore`:** only when `db-export` or `db-import` asks and the developer says yes.

## The Proxy and the Certificate

`start` calls `ensureProxy` (`proxy.go`) before bringing the app up:

1. `ensureCert` (`certs.go`) makes the `*.bothy.localhost` certificate with mkcert if there is none, or a new one when less than 30 days are left.
2. `writeProxyFiles` writes the proxy's compose file (a copy of `internal/bothy/proxy-compose.yml`, built into the binary) and Traefik's settings (a constant in `proxy.go`), and reports whether either changed.
3. If the proxy is running and nothing changed, it is left alone. If something changed it is recreated, because Traefik only reads the certificate at start. If it isn't running, bothy asks Docker which containers hold ports 80 and 443 and refuses if any do (usually lando's proxy).

The Traefik image is pinned by version and digest in `proxy-compose.yml`. That is a file of its own, not a Go string, so that Dependabot's `docker-compose` entry (`.github/dependabot.yml`) can see the image and offer updates. Nothing tests the proxy in CI, so a Traefik update wants a real `bothy start` before it is merged. After a release with a new image, each developer's proxy is recreated on their next `bothy start`.

Apps join the proxy through Traefik labels and the external `bothy` network in their own `compose.dev.yml`. HTTPS and the redirect from HTTP are set on the proxy's entrypoints, so the labels never mention TLS.

## Where Things Live

| File | Purpose |
| --- | --- |
| `app.go` | `App`, the `commands` table, global flag, help, `askYes` |
| `compose.go` | The thin commands: start, stop, rebuild, destroy, artisan, composer, test, testf, pest, lint, mfs, horizon, logs, shell; `--lan`; the cached-config refusal |
| `docker.go` | Running docker for real; finding mkcert |
| `proxy.go`, `certs.go` | The shared Traefik proxy and its certificate |
| `info.go`, `lan.go` | `info`: published ports, routed hostnames, the database and S3 logins, the LAN address picker |
| `database.go` | `mysql`, `db-import` (validate, back up, wipe, load), `db-export` |
| `ignore.go` | The check that a dump in the app folder is ignored by git and `.dockerignore` |
| `ci.go` | `ci`: the five checks, the `bothy_ci` database and user, the summary |
| `watch.go` | `assets` and `watch`: npm on the host, polling `resources/` |
| `cshare.go` | `cshare`: a Cloudflare quick tunnel to the app server's loopback port |
| `cargo.go`, `sandbox/*.sb` | `cargo`: which rules each cargo command gets, the sandbox's paths and temp folder, the filtered environment |
| `rust.go` | Laravel for Rust apps: spotting one, picking the app's port and reading it back from the signpost, the wait for the proxy's route |
| `rustapp.go`, `sandbox/run.sb` | Running a Rust app: build, start it in the background in its sandbox, give it its port and database, stop it again |
| `projects.go`, `volumes.go` | `ls`, `poweroff`, `volumes` |
| `skills.go` | `install-skills`, and the skills line in `version` |
| `update.go` | `version`, `self-update`, the release lookup and the binary swap |

## Behaviour Worth Knowing Before Changing It

- **`BOTHY_BIND` is set on every `start` and `rebuild`,** to `127.0.0.1` without `--lan`, so a value left in the shell or the app's `.env` can't open an app to the network.
- **Every `up` and `down` of an app passes `--remove-orphans`** (`start`, `stop`, `rebuild`, `destroy`, `poweroff`). The compose file is the source of truth, so a container in the project that it no longer names, such as a renamed service's old one, is stale and goes. Without the flag compose leaves it running and only warns.
- **`test`, `testf`, `pest` and `ci` refuse while `bootstrap/cache/config.php` exists.** With a cached config Laravel ignores the tests' database settings and would wipe the developer's database. Any new command that runs the tests needs the same `refuseCachedConfig` call.
- **`lint` and `ci` only know Pint.** An app without `vendor/bin/pint` fails both with the same message (`pintMissing`); there is deliberately no php-cs-fixer fallback.
- **`ci` runs the tests as a MariaDB user that can only reach `bothy_ci` databases,** passing the connection as environment variables on the `exec`. A test pointed at the real database gets "access denied".
- **`db-import` checks the whole dump before it wipes anything,** reading a `.gz` to the end, then backs up. Over 1 GB it asks, and without a terminal it refuses.
- **`dumpTo` never overwrites, writes with mode 0600, and removes a half-written file.**
- **The ignore check never stops an export or import.** For `.gitignore` it asks git (`check-ignore --no-index`); for `.dockerignore` it only looks for bothy's own two lines.
- **`self-update` refuses dev and source builds, verifies the download against `SHA256SUMS`, renames the new binary into place, runs it once and puts the old one back if that fails.** macOS kills a binary overwritten in place, hence the rename (the Makefile does the same).
- **`install-skills` never deletes and never prompts without a terminal.** An optional skill is only added with `--all`, then kept up to date by plain runs.
- **`cshare` is the one command that puts an app on the public internet.** It refuses without a terminal, takes only email addresses (each becomes cloudflared's `--allowed-mail`), always tunnels to `127.0.0.1`, and runs in the foreground so ctrl-c ends the share. bothy passes cloudflared's output through and doesn't read the address from it.
- **`bothy cargo` runs `sandbox-exec -p <rules> -D NAME=value ... cargo <args>`.** The rules are `sandbox/base.sb` followed by `build.sb`, `deps.sb` or `fmt.sb`; Seatbelt reads them in order and a later rule wins. Every path passed with `-D` has its symlinks resolved, because the rules match real paths (`/private/var`, not `/var`). Builds get `CARGO_NET_OFFLINE=true` after a `cargo fetch` under the dependency rules. `CARGO_TARGET_DIR` is always `<app>/target`, and the folder must exist first: cargo makes it through a temporary sibling and a rename, which the rules refuse. `cargo add` writes `Cargo.toml` the same way, hence the `(prefix ".../Cargo.")` rule. The dependency rules open the network as `(remote ip "*:*")` plus the name lookup socket, never a bare `(allow network-outbound)`: that also covers unix sockets, Docker's included, and a test fails if one appears in any rules file. `.env` and anything else in the app folder whose name starts `.env` is unreadable, except `.env.example`. On macOS a missing sandbox-exec is a refusal, never an unsandboxed run; on any other system cargo runs unsandboxed with a warning.
- **A Rust app's port lives in the signpost's label, nowhere else.** The app runs on the Mac, and its `appserver` service is a pause container whose `loadbalancer.server.url` label gives the proxy `http://host.docker.internal:<port>`. `start` and `rebuild` pick the port and pass it to compose as `SERVER_PORT`; `info` (and later whatever runs the app) reads it back with `compose ps`. A running signpost's port is kept, because the app may be listening on it, so only `stop` then `start` moves it. `portFree` tries to connect before it tries to listen: Go's listener sets `SO_REUSEADDR`, and on a Mac that lets it bind `127.0.0.1:8001` while another program listens on `*:8001`.
- **`start` runs a Rust app in the background, and nothing records that it did.** After `compose up --wait` (the app needs its database ready), `runApp` runs `cargo fetch` and `cargo build` through `runCargo`, the same code and rules as `bothy cargo`, then starts `target/debug/<package name>` under `sandbox-exec` with `base.sb` + `run.sb`, in a session of its own (`Setsid`) so it outlives bothy and the terminal, with its output in `target/bothy/app.log` and its temp folder in `target/bothy/tmp`. No build runs under `run.sb`: dependency build code only ever runs under `build.sb`, with no `.env` and no network. The app's environment is `cargoEnv` plus `SERVER_PORT`, `SERVER_HOST=127.0.0.1` and `DATABASE_URL` (from `dbLogin` and the database's published port). To stop it, `stopProgram` runs `pgrep -f -x <program path>`, which matches a process whose whole command line is that path, sends SIGTERM and waits. `stop`, `rebuild`, `destroy` and `poweroff` call it before `compose down`; `start` calls it after a successful build, so the old copy serves until the new one is built. The package name is read from `Cargo.toml`'s `[package]` section, so a workspace or a renamed `[[bin]]` isn't supported.
- **Traefik takes a couple of seconds to pick a new signpost up.** Until then the address answers 404; once it has the route, and until the app runs, it answers 502. `start` polls for anything but 404 for up to eight seconds (`routeReady`), with a `GET /` that reaches the app once it is running, over HTTPS to `127.0.0.1:443` with the app's hostname, checking the certificate. A check it can't make (no connection, an untrusted certificate) is reported and is not treated as a missing route.
- **Seatbelt's refusals are misleading,** so try a rule change by hand, inside and outside the sandbox, before trusting it. Seen while writing the rules: blocked file watching shows as "EMFILE: too many open files", a blocked `open` as "kLSNoExecutableErr: The executable is missing", an unreadable `~/.config/git/ignore` as a cargo fingerprint error, xcrun's blocked cache file as a "couldn't create cache file" warning on every build, and clang's blocked temp file as "unable to make temporary file". That last one is why `base.sb` allows files named like `x-900e2b.s` in the system temp folder: compiling an assembly file needs a temp file, and inside the sandbox Apple's `cc` puts it there whatever `TMPDIR` says, so a from-scratch build of `ring` or `aws-lc-sys` failed without it. Seatbelt's regex has no `{6}` counts; a rule using one matches nothing and gives no error. Cargo replays a cached warning on later builds, so touch a file to see whether one is really gone. A quick probe: `sandbox-exec -p "$(cat base.sb build.sb)" -D ... /bin/sh -c '( : < .env ) && echo allowed'`.
- **Terminal detection uses go-isatty,** because `/dev/null` is a character device and fools a plain stat check.
- **Port checks ask Docker,** because macOS refuses an ordinary user a test bind below port 1024.

## Testing

- Framework: the standard `testing` package, nothing else
- Pattern: `fakeApp` (`app_test.go`) builds an `App` in a temp folder with fake `Run`, `Output` and `Mkcert`, and returns the recorded docker calls with the stdout and stderr buffers. Tests call `a.Main([]string{...})` and assert on the docker arguments, the output and the files left behind. No test needs Docker.
- `cargoApp` (`cargo_test.go`) records `Host` calls instead of running cargo, so the cargo tests need neither cargo nor a Mac. They check the rules, arguments and environment bothy passes, not what Seatbelt does with them: that was checked by hand (see above).
- Helpers: `fakeOutput` (answers `docker compose ls` with the proxy running), `withPipe` and `importApp` (`database_test.go`), `fstest.MapFS` standing in for the embedded skills (`skills_test.go`)
- `main_test.go` lists the real embedded skill files, so a stray or missing one fails
- Run: `go vet ./...` and `go test ./...`; `staticcheck ./...` and `govulncheck ./...` if installed

## Build and Release

- `go build -o bothy .` gives a `dev` build: no release check, no self-update.
- `make install` stamps `Version` (from `git describe`), `Built` and `FromSource=yes` through `-ldflags`, and installs to `~/.local/bin`.
- Pushing a `v*.*.*` tag runs `release.yml`: vet, test and govulncheck first, then four binaries (darwin and linux, amd64 and arm64) with `Version` stamped, plus `SHA256SUMS`. Release notes are generated by GitHub.
- `assetName` in `update.go` must stay in step with the build list in `release.yml`.
- Only macOS is tested. The Linux binaries are built and untried.

## Local Development

```bash
go build -o bothy . && ./bothy --dry-run start   # see the docker commands without running them
go vet ./... && go test ./...
make install                                     # replace the installed bothy with this clone's
```

After changing a skill under `claude/`, rebuild and run `bothy install-skills --dry-run` to see what would change in `~/.claude`.
