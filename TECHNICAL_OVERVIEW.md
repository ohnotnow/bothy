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
  bothy/                   working in an app run by bothy, with the files an app needs: reference/php/ and reference/rust/
  bothy-lando-migrate/     moving an app off lando, working from the bothy skill's reference/php/
internal/bothy/          All the code, one package
  sandbox/                 the macOS sandbox rules bothy cargo runs under, built into the binary
Makefile                 make install: build from a clone, stamped as a source build
.github/workflows/release.yml   Test, build four binaries and publish on a v*.*.* tag
```

## How a Command Runs

`bothy.Main` (`app.go`) builds an `App` and calls `App.Main`, which parses the one global flag (`--dry-run`), looks the command up in the `commands` table and calls its `cmdX(a *App, args []string) int`. The return value is the exit code.

- **The `commands` table in `app.go` is the list of commands.** Each row has the name, usage, help summary, whether it needs a `compose.dev.yml` in the current folder, and the function. Help is printed from it.
- **`App` holds everything that touches the outside world as a field:** `Run`, `Output` and `Pipe` run docker three ways (attached, captured, redirected); `Mkcert`, `Npm`, `Git` and `Cloudflared` run those tools and are nil when one isn't installed; `Host` runs any program on the Mac with a given environment (`bothy cargo` uses it) and `Quiet` does the same with its output discarded, with `CargoPath`, `SandboxExec`, `GOOS` and `XcodeDir` beside it; `Now`, `LanAddress` and `TryBinary` are swappable for the same reason. Tests replace them.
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
| Watched for a Rust app's code | `src/`, `database/`, `build.rs`, `Cargo.toml`, `Cargo.lock`, `.env` | `watch.go` |
| Rust app | a `Cargo.toml` in the current folder | `rust.go` |
| Rust app's port | `SERVER_PORT`, always set by `start` and `rebuild`: 8000 or the next free port | `rust.go` |
| Rust app's internet | the label `bothy.internet=true` on a running service, by convention `appserver` | `rust.go` |
| Rust app's services | a port published for container port 3306 on `database` becomes `DATABASE_URL`, 6379 on any service `REDIS_URL`, 9000 on any service `AWS_ENDPOINT`, 1025 on any service `MAIL_HOST` and `MAIL_PORT` | `rustapp.go` |

## No State

bothy keeps no record of what is running. `ls`, `poweroff`, `info` and `volumes` ask Docker each time and parse its JSON output (`projects.go`, `info.go`, `volumes.go`). A project counts as bothy's when it was started from a `compose.dev.yml`; a volume when its project name ends in `-dev`.

What it does write:

- **Its config folder** (`os.UserConfigDir()/bothy`, on a Mac `~/Library/Application Support/bothy`): `proxy-compose.yml`, `traefik-dynamic.yml` and `certs/`. All three are rewritten or renewed by `start`, so hand edits don't last.
- **The system temp folder:** the backup `db-import` takes before a wipe, and a fresh folder for each `bothy cargo` run and each `bothy artisan` command in a Rust app, removed when it ends.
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
| `info.go`, `lan.go` | `info`: published ports, routed hostnames, the database and S3 logins, the LAN address picker, and whether a Rust app answers there |
| `database.go` | `mysql`, `db-import` (validate, back up, wipe, load), `db-export` |
| `ignore.go` | The check that a dump in the app folder is ignored by git and `.dockerignore` |
| `ci.go` | `ci`: the five checks (six in a Rust app, `rustCiChecks`, each a `bothy cargo` or `bothy test` call), the `bothy_ci` database and user, the summary |
| `audit.go` | `audit`: `composer audit` in a PHP app, `bothy cargo audit` in a Rust app |
| `watch.go` | `assets` and `watch`: npm on the host, polling `resources/`; in a Rust app, the rebuild and restart when its code changes |
| `cshare.go` | `cshare`: a Cloudflare quick tunnel to the app server's loopback port |
| `cargo.go`, `sandbox/*.sb` | `cargo`: which rules each cargo command gets, the sandbox's paths and temp folder, the filtered environment. `sandbox/test.sb` is for running a Rust app's tests |
| `rust.go` | Laravel for Rust apps: spotting one, picking the app's port and reading it back from the signpost, the wait for the proxy's route |
| `rustapp.go`, `sandbox/run.sb`, `sandbox/artisan.sb` | Running a Rust app: build, start it in the background in its sandbox, give it its port and database, stop it again; `artisan`, `mfs`, `horizon`, `test` and `testf` for a Rust app |
| `rustlogs.go` | `logs` in a Rust app: which services were named, and printing and following the app's own output |
| `projects.go`, `volumes.go` | `ls`, `poweroff`, `volumes` |
| `skills.go` | `install-skills`, and the skills line in `version` |
| `update.go` | `version`, `self-update`, the release lookup and the binary swap |

## Behaviour Worth Knowing Before Changing It

- **`BOTHY_BIND` is set on every `start` and `rebuild`,** to `127.0.0.1` without `--lan`, so a value left in the shell or the app's `.env` can't open an app to the network.
- **A Rust app reaches the internet only if its compose file says so.** `internet()` looks for the label `bothy.internet=true` in `compose ps`, so the answer comes from the running containers, as the app's port does: editing `compose.dev.yml` does nothing until a `start` re-creates the signpost. `sandboxedApp` then adds `sandbox/internet.sb` (any address plus the name lookup socket, never a bare allow) and `sandbox/trust.sb` and prints a line on stderr, on `start`, `watch`'s restarts, `artisan` and `horizon`. `test` runs through `runCargo`, not `sandboxedApp`, and stays offline. This is the one place a file in the project widens the sandbox, which the foundation note warns about: an agent can edit it, but the effect waits for the developer's next `start`, where bothy announces it.
- **`--lan` for a Rust app opens the app itself.** `runApp` gives it `SERVER_HOST=0.0.0.0` and adds `sandbox/lan.sb`, which allows listening on any address; connecting out stays localhost only. bothy keeps no note of it, so before `watch` restarts the app, `restartApp` asks `LanOpen` whether the running copy answers at the Mac's local network address and keeps it that way; with no such address (offline) the restart closes it. `info` uses the same question to show `http://<address>:<port>`. laravel-rust's `TrustHosts` middleware answers 400 to a host that isn't `APP_URL`'s unless `APP_ENV` is `local` or `testing` (`laravel-rust-http` `src/http/middleware/hosts.rs`), so `--lan` and `cshare` need a local environment.
- **Commands that run PHP in the app container are stopped in a Rust app.** `Main` looks the command up in `phpOnly` (`rust.go`) before running it and prints what to use instead, exit 1: `composer`, `tinker`, `shell`, `ssh`, `pest`, `lint`, `pint`, `ci`.
- **Every `up` and `down` of an app passes `--remove-orphans`** (`start`, `stop`, `rebuild`, `destroy`, `poweroff`). The compose file is the source of truth, so a container in the project that it no longer names, such as a renamed service's old one, is stale and goes. Without the flag compose leaves it running and only warns.
- **`test`, `testf`, `pest` and `ci` refuse while `bootstrap/cache/config.php` exists.** With a cached config Laravel ignores the tests' database settings and would wipe the developer's database. Any new command that runs the tests needs the same `refuseCachedConfig` call.
- **`lint` and `ci` only know Pint.** An app without `vendor/bin/pint` fails both with the same message (`pintMissing`); there is deliberately no php-cs-fixer fallback.
- **`ci` runs the tests as a MariaDB user that can only reach `bothy_ci` databases,** passing the connection as environment variables on the `exec`. A test pointed at the real database gets "access denied".
- **`db-import` checks the whole dump before it wipes anything,** reading a `.gz` to the end, then backs up. Over 1 GB it asks, and without a terminal it refuses.
- **`dumpTo` never overwrites, writes with mode 0600, and removes a half-written file.**
- **The ignore check never stops an export or import.** For `.gitignore` it asks git (`check-ignore --no-index`); for `.dockerignore` it only looks for bothy's own two lines.
- **`self-update` refuses dev and source builds, verifies the download against `SHA256SUMS`, renames the new binary into place, runs it once and puts the old one back if that fails.** macOS kills a binary overwritten in place, hence the rename (the Makefile does the same).
- **`install-skills` never deletes and never prompts without a terminal.** An optional skill is only added with `--all`, then kept up to date by plain runs.
- **`cshare` is the one command that puts an app on the public internet.** It refuses without a terminal, takes only email addresses (each becomes cloudflared's `--allowed-mail`), always tunnels to `127.0.0.1`, and runs in the foreground so ctrl-c ends the share. The port is the one Docker published for `appserver`, or for a Rust app the signpost's port (`appPort`), refused when `PortFree` says nothing listens there. It warns, without stopping, when `public/hot` exists. bothy passes cloudflared's output through and doesn't read the address from it.
- **`bothy cargo` runs `sandbox-exec -p <rules> -D NAME=value ... cargo <args>`.** The rules are `sandbox/base.sb` followed by `build.sb`, `deps.sb` or `fmt.sb` (`cargo audit` gets `deps.sb` + `audit.sb`, which adds writes to `~/.cargo/advisory-db`, + `trust.sb`); Seatbelt reads them in order and a later rule wins. Every path passed with `-D` has its symlinks resolved, because the rules match real paths (`/private/var`, not `/var`). Builds get `CARGO_NET_OFFLINE=true` after a `cargo fetch` under the dependency rules. `CARGO_TARGET_DIR` is always `<app>/target`, and the folder must exist first: cargo makes it through a temporary sibling and a rename, which the rules refuse. `cargo add` writes `Cargo.toml` the same way, hence the `(prefix ".../Cargo.")` rule. The dependency rules open the network as `(remote ip "*:*")` plus the name lookup socket, never a bare `(allow network-outbound)`: that also covers unix sockets, Docker's included, and a test fails if one appears in any rules file. `.env` and anything else in the app folder whose name starts `.env` is unreadable, except `.env.example`. On macOS a missing sandbox-exec is a refusal, never an unsandboxed run, unless the developer passed `--no-sandbox`; on any other system cargo runs unsandboxed with a warning.
- **A Rust app's port lives in the signpost's label, nowhere else.** The app runs on the Mac, and its `appserver` service is a pause container whose `loadbalancer.server.url` label gives the proxy `http://host.docker.internal:<port>`. `start` and `rebuild` pick the port and pass it to compose as `SERVER_PORT`; `info` (and later whatever runs the app) reads it back with `compose ps`. A running signpost's port is kept, because the app may be listening on it, so only `stop` then `start` moves it. `portFree` tries to connect before it tries to listen: Go's listener sets `SO_REUSEADDR`, and on a Mac that lets it bind `127.0.0.1:8001` while another program listens on `*:8001`.
- **`start` runs a Rust app in the background, and nothing records that it did.** After `compose up --wait` (the app needs its database ready), `runApp` runs `cargo fetch` and `cargo build` through `runCargo`, the same code and rules as `bothy cargo`, then starts `target/debug/<package name>` under `sandbox-exec` with `base.sb` + `run.sb`, in a session of its own (`Setsid`) so it outlives bothy and the terminal, with its output in `target/bothy/app.log` and its temp folder in `target/bothy/tmp`. No build runs under `run.sb`: dependency build code only ever runs under `build.sb`, with no `.env` and no network. The app's environment is `cargoEnv` plus `SERVER_PORT`, `SERVER_HOST=127.0.0.1` and `DATABASE_URL` (from `dbLogin` and the database's published port). To stop it, `stopProgram` runs `pgrep -f -x <program path>`, which matches a process whose whole command line is that path, sends SIGTERM and waits. `stop`, `rebuild`, `destroy` and `poweroff` call it before `compose down`; `start` calls it after a successful build, so the old copy serves until the new one is built. The package name is read from `Cargo.toml`'s `[package]` section, so a workspace or a renamed `[[bin]]` isn't supported.
- **A Rust app is told where its services are every time it is run.** It is outside Docker, so compose's service names mean nothing to it and the published ports change on each start. `serviceEnv` reads `compose ps` once and builds `DATABASE_URL` (login from `dbLogin`), `REDIS_URL` and `AWS_ENDPOINT`, the names laravel-rust reads (`laravel-rust-core` `src/config/redis.rs`, `filesystems.rs`). `start`, `watch`'s restarts, `artisan` and `horizon` all pass them through `sandboxedApp`; the process environment beats `.env` in laravel-rust. `test` passes only its own `DATABASE_URL`. `MAIL_HOST` and `MAIL_PORT` (a port published for container port 1025) are PHP Laravel's names: laravel-rust 0.4 has no SMTP mailer of its own (`log`, `resend`, `ses` and `failover` only), so they are for whichever SMTP mailer the app adds, and the `smtp-for-laravel` crate reads exactly those.
- **`artisan` in a Rust app runs the app's own program, after a build.** `cmdArtisan` hands a Rust app to `rustArtisan`, and `mfs` goes through `cmdArtisan`. It refuses when `serviceEnv` finds no running database, then shares two steps with `start`: `buildApp` (`cargo fetch` and `cargo build` through `runCargo`) and `sandboxedApp` (the `cargoEnv` environment with `DATABASE_URL`, and the `sandbox-exec` command line with `base.sb` and the rules it is given: `run.sb` for the running app, `run.sb` + `artisan.sb` for a command, which adds writes under `database/` for `make:migration` and `schema:dump`). The program runs in the foreground through `Host`, with a temp folder of its own in the system temp folder and no `SERVER_PORT`. For a `make:` command it first runs `<command> --help` through `Quiet`, which discards the output: the program exits 2 for a command it doesn't have, and bothy then prints "make:model is not supported by Laravel for Rust (yet)", naming the command alone, and runs nothing. Nothing in bothy lists which `make:` commands exist, so it can't go stale as laravel-rust adds them. When the program's modification time changed across the build and `Pgrep` finds the app running, it says the running copy is still the old build. The running app is left alone: its process keeps the program it started with, and `stopProgram`'s `pgrep -f -x <program path>` doesn't match a command line with arguments, so `stop` never ends a `bothy artisan queue:work` in another terminal. For a Rust app `mfs` passes `--seeder=test_data` in place of `--seeder=TestDataSeeder`: a Rust seeder is a function, and its name is the function's name. `horizon` in a Rust app is `rustArtisan` with `queue:work`.
- **`test` in a Rust app is three cargo steps, on bothy's own database.** `rustTest` runs the `ciSetupSQL` that `bothy ci` uses, so the `bothy_ci` database and login exist, then `cargo fetch` (dependency rules), `cargo test --no-run <args>` (build rules) and `cargo test <args>` under `testRules`: `build.sb` + `run.sb` + `test.sb`, which adds reading `.env.testing`. The second step builds every test program, so the third only runs them, and dependency build code never runs with `.env` or the network. The last step alone gets `DATABASE_URL` for `bothy_ci` (a `cargoStep`'s `env`, put in place with `setEnv`). laravel-rust's `refresh_database` never uses the database it is pointed at: each test borrows a numbered copy (`bothy_ci_1` ...), created on demand, which the login's grant on `bothy\_ci%` allows, and marks it in use with a lock file under the temp folder. So that step's `TMPDIR` is `target/bothy/test-tmp`, shared by every test run of the app, where a fresh folder per run would let two runs take the same copy. `testf` passes its filter as cargo's first argument.
- **`logs` in a Rust app treats `appserver` as the app.** `parseLogs` reads `docker compose logs`' arguments for the services named and for `-f`, `--tail` and `--no-log-prefix`. Other services go to docker untouched. `appserver` is taken out of what docker is given, and `appLog` prints `target/bothy/app.log` in its place, each line behind `app  | `. With no service named both run: docker first, then the app, or side by side when following, the app's part in a goroutine that stops when docker does. `appLog` follows by checking the file's size four times a second; a file that shrank was begun again by `start`, so it is read from the top. `--since`, `--until` and `-t` only reach docker.
- **`watch` in a Rust app runs two jobs in one polling loop.** `watchLoop` keeps a list of `watched` jobs: the assets (`resources/`, `npm run build`) and, when `a.port` is set, the app (`rustWatched`, `restartApp`). Each job's files are stamped before it runs, so a file saved during a long build is caught by the next check. `restartApp` asks Docker for the signpost's port again before each rebuild: if the stack has been stopped it says so and starts nothing, so a save after `bothy stop` can't leave an app running with no database or route. Otherwise it calls `runApp`, the same build and swap a second `start` does, so the old copy serves until the new one is built and a failed build leaves it serving. `cmdWatch` refuses in a Rust app whose stack isn't up, and sets `a.watching`, which only changes the advice after a failed build (save again, not `bothy start`). Of `.env` only the date and size are read. Stopping the watch leaves the app running, as `start` left it.
- **`--no-sandbox` is a global flag for one command, and refuses without a terminal.** `Main` sets `a.noSandbox` only when `a.Interactive`, because an agent would reach for it at the first refusal. `sandboxedCargo` then runs cargo itself and `sandboxedApp` returns the bare program, so it also works on a Mac with no sandbox-exec. Nothing else changes: the `cargoEnv` filter, `CARGO_TARGET_DIR`, the private temp folder, `CARGO_NET_OFFLINE` for builds and the refused cargo commands all stay. bothy prints a line each time. The hint after a failed sandboxed command deliberately doesn't name the flag: the hint also follows every ordinary compile error. Nothing records that an app was started this way: it has no sandbox until the next `start` or `stop`.
- **Traefik takes a couple of seconds to pick a new signpost up.** Until then the address answers 404; once it has the route, and until the app runs, it answers 502. `start` polls for anything but 404 for up to eight seconds (`routeReady`), with a `GET /` that reaches the app once it is running, over HTTPS to `127.0.0.1:443` with the app's hostname, checking the certificate. A check it can't make (no connection, an untrusted certificate) is reported and is not treated as a missing route. That `GET /` is the app's first request, so `started` warns when it answered 500, with the end of `app.log` and a nudge towards `bothy artisan migrate`; the exit code stays 0, as the app is running. Only 500 counts: a 502 is the proxy's own answer, not the app's.
- **HTTPS out of the sandbox needs macOS's trust service.** `rustls-platform-verifier`, used by cargo-audit and by laravel-rust's HTTP client (reqwest 0.13's `rustls-no-provider` feature pulls it in), checks certificates by asking `trustd` over mach. `sandbox/trust.sb` allows those lookups, and goes wherever the internet is open to such code: `cargo audit` and an app with the internet label. Without it every HTTPS connection fails with "invalid peer certificate: OSStatus -26276". cargo carries its own certificate list, so the dependency rules don't need it. Checked by running cargo-audit under `base.sb` + `run.sb` + `internet.sb`, with and without `trust.sb`.
- **Seatbelt's refusals are misleading,** so try a rule change by hand, inside and outside the sandbox, before trusting it. Seen while writing the rules: blocked file watching shows as "EMFILE: too many open files", a blocked `open` as "kLSNoExecutableErr: The executable is missing", an unreadable `~/.config/git/ignore` as a cargo fingerprint error, xcrun's blocked cache file as a "couldn't create cache file" warning on every build, and clang's blocked temp file as "unable to make temporary file" (seen twice: compiling assembly, and linking a test program, whose command line is long enough that clang writes it to a `response-<hex>.txt` file there). That last one is why `base.sb` allows files named like `x-900e2b.s` in the system temp folder: compiling an assembly file needs a temp file, and inside the sandbox Apple's `cc` puts it there whatever `TMPDIR` says, so a from-scratch build of `ring` or `aws-lc-sys` failed without it. Seatbelt's regex has no `{6}` counts; a rule using one matches nothing and gives no error. Cargo replays a cached warning on later builds, so touch a file to see whether one is really gone. A quick probe: `sandbox-exec -p "$(cat base.sb build.sb)" -D ... /bin/sh -c '( : < .env ) && echo allowed'`.
- **Terminal detection uses go-isatty,** because `/dev/null` is a character device and fools a plain stat check.
- **Port checks ask Docker,** because macOS refuses an ordinary user a test bind below port 1024.

## Testing

- Framework: the standard `testing` package, nothing else
- Pattern: `fakeApp` (`app_test.go`) builds an `App` in a temp folder with fake `Run`, `Output` and `Mkcert`, and returns the recorded docker calls with the stdout and stderr buffers. Tests call `a.Main([]string{...})` and assert on the docker arguments, the output and the files left behind. No test needs Docker.
- `cargoApp` (`cargo_test.go`) records `Host` calls instead of running cargo, so the cargo tests need neither cargo nor a Mac. `rustApp` (`rust_test.go`) does the same for a Rust app's `start`, `stop`, `artisan` and `mfs`, with fakes for cargo, the app's launch and pgrep. They check the rules, arguments and environment bothy passes, not what Seatbelt does with them: that was checked by hand (see above).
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
