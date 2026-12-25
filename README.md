# bothy

> **Heads up:** bothy is a very new project, written in a few days for one team's way of working. It runs Docker commands on your machine and sets up a local certificate authority, so read what it does before you trust it, and expect rough edges.

A small command-line helper for running Laravel apps locally with Docker Compose, without needing to remember compose's flags.

## What it does

bothy turns short commands into `docker compose -f compose.dev.yml ...` calls for the app in the current folder.

It also runs one shared [Traefik](https://traefik.io/) proxy, so every app is served at `https://<app>.bothy.localhost` with a locally trusted certificate, and several apps can be up at once.

It is built for a particular setup (Laravel on a FrankenPHP image, MariaDB, a `compose.dev.yml` per app) and doesn't try to be a general-purpose tool.

## Prerequisites

- macOS with [Docker Desktop](https://www.docker.com/products/docker-desktop/) (Linux builds exist but are untested, see below)
- [mkcert](https://github.com/FiloSottile/mkcert), installed with Homebrew (see below)
- An app with a `compose.dev.yml` set up the way bothy expects (see [The compose.dev.yml bothy expects](#the-composedevyml-bothy-expects))
- Go 1.27 or later, only if you build bothy from source

## Getting started

### Install bothy

Download the binary for your machine with curl, make it executable, and put it somewhere on your PATH:

```bash
# Apple Silicon; use bothy-darwin-amd64 on an Intel Mac
curl -L -o bothy https://github.com/ohnotnow/bothy/releases/latest/download/bothy-darwin-arm64
chmod +x bothy
```

The binaries aren't signed. A copy downloaded with a web browser from the [releases page](https://github.com/ohnotnow/bothy/releases) is likely to be blocked by macOS; curl doesn't mark the file that way.

After that, `bothy self-update` fetches and installs new releases (see [Updating](#updating)).

There are Linux builds too (`bothy-linux-amd64`, `bothy-linux-arm64`), but bothy has only been used on macOS so far. On Linux, expect file-ownership problems with the app's project folder: it is mounted into a container that runs as a different user, and that isn't solved yet.

### Build from source

If your Mac won't run the downloaded binary (managed Macs often refuse unsigned ones), build it yourself. You need Go 1.27 or later (`brew install go`).

Clone the repo and run `make install`:

```bash
git clone https://github.com/ohnotnow/bothy.git
cd bothy
make install
```

That puts `bothy` in `~/.local/bin`, the folder the [XDG Base Directory spec](https://specifications.freedesktop.org/basedir-spec/latest/) names for a user's own programs. If that folder isn't on your PATH yet, `make install` prints the line to add to `~/.zshrc`. To install somewhere else, run `make install PREFIX=/somewhere` and it goes in `/somewhere/bin`.

The binary records its version from git and the date it was built, so `bothy version` can tell you when there is a newer release. To update, run `git pull` and `make install` again. `bothy self-update` leaves a binary built this way alone.

`go install github.com/ohnotnow/bothy@latest` also works, and puts `bothy` in `~/go/bin`. A binary built that way says `dev` in `bothy version`, can't tell you about new releases, and is updated by running the same command again.

### Set up mkcert (once per Mac)

bothy serves apps over HTTPS, with a certificate made by mkcert. mkcert creates a certificate authority that only your Mac trusts, and uses it to sign certificates.

```bash
brew install mkcert nss
mkcert -install
```

`nss` lets Firefox trust the certificates as well as Safari and Chrome. `mkcert -install` asks for your password, because it adds the new certificate authority to your keychain. Restart Firefox afterwards if it was open.

> **Never share mkcert's `rootCA-key.pem`.** It lives in the folder that `mkcert -CAROOT` prints, and whoever has it can intercept every secure connection your Mac makes.

After that, bothy makes its own `*.bothy.localhost` certificate the first time you run `bothy start`, and renews it by itself once it has less than 30 days left. Neither step asks for your password.

### Install the Claude Code skills

bothy carries two [Claude Code](https://claude.com/claude-code) skills. They're built into the binary, so they always match the bothy you have.

- **`bothy`** tells an agent how to work in an app run by bothy: which commands run artisan, composer and the tests, and which ones to leave to you.
- **`bothy-lando-migrate`** takes an agent through moving an app's local development from lando to bothy. It writes the app's `compose.dev.yml` and a development-only Dockerfile, and leaves the app's own Dockerfile, CI and deploy files alone, apart from two small fixes it offers. It is optional: you only need it while you have apps left to move.

```bash
bothy install-skills          # the bothy skill
bothy install-skills --all    # and bothy-lando-migrate
```

They go into `~/.claude/skills/`. Once `bothy-lando-migrate` is installed, a plain `bothy install-skills` keeps it up to date along with the other. When you have no apps left to move, delete `~/.claude/skills/bothy-lando-migrate/` and it stays gone.

`install-skills` never deletes anything, and asks before replacing a copy you've changed (`d` at the prompt shows the difference). `--dry-run` shows what it would do, `--force` replaces without asking, and `--dir` installs under another folder, e.g. `--dir ~/.config/opencode` for another agent. `bothy version` says whether your installed copies are up to date.

### Keep agents off the commands that stop stacks or wipe data

The `bothy` skill tells an agent to start or stop stacks only when you ask, not to wipe the database without checking, and never to run `bothy watch` or `bothy cshare`. If you'd rather an agent never ran them at all, deny those commands in `~/.claude/settings.json`:

```json
{
  "permissions": {
    "deny": [
      "Bash(bothy start *)",
      "Bash(bothy stop *)",
      "Bash(bothy rebuild *)",
      "Bash(bothy destroy *)",
      "Bash(bothy poweroff *)",
      "Bash(bothy watch *)",
      "Bash(bothy cshare *)",
      "Bash(bothy db-import *)",
      "Bash(bothy mfs *)",
      "Bash(bothy artisan migrate:fresh *)",
      "Bash(bothy artisan migrate:refresh *)",
      "Bash(bothy artisan migrate:reset *)",
      "Bash(bothy artisan db:wipe *)"
    ]
  }
}
```

Merge the `deny` list into any you already have. Each rule also matches the bare command (`bothy mfs` with no arguments) and catches it inside a chain such as `cd app && bothy mfs`. A deny at user level wins over an allow in a project's own `.claude/settings.json`, so an app can't loosen it. The artisan lines are there because an agent refused `bothy mfs` will often try `bothy artisan migrate:fresh` next.

Agents may run `bothy assets`, which runs the app's `npm run build` on your Mac. If you want to stop an agent changing what that build runs, also add this to the `deny` list:

```json
      "Edit(**/package.json)"
```

It covers Claude's Write tool too, and a plain `sed` on the file, but it applies in every project: an agent can't edit any `package.json` while it's there.

These rules match the text of the command, so they stop the casual attempt, not a determined one: `bothy shell`, `bothy tinker` and `sh -c '...'` can still run anything. See Claude Code's [permissions documentation](https://code.claude.com/docs/en/permissions).

### Start an app

```bash
cd ~/code/myapp
bothy start
```

`start` prints where everything is:

```
app          https://myapp.bothy.localhost
sendmailhog  https://mail-myapp.bothy.localhost
appserver    http://127.0.0.1:54123
database     127.0.0.1:54187  (database myapp, user myapp, password secret)
sendmailhog  http://127.0.0.1:54124
```

Set `APP_URL=https://myapp.bothy.localhost` in the app's `.env` so links built outside a web request (queued mail, artisan commands) point at the right address.

If you still use lando, its proxy holds ports 80 and 443. Run `lando poweroff` first.

## Usage

bothy only runs in a folder with a `compose.dev.yml` (`bothy cargo` needs a `Cargo.toml` instead). It doesn't look in parent folders.

| Command | What it runs |
| --- | --- |
| `bothy <command> --help` | that command's line from the help; for a command that passes its arguments on (`artisan`, `composer`, `cargo`, `pest` ...), the other program's help |
| `bothy start [--lan]` | starts the proxy if needed, then `up -d --build --remove-orphans`, then shows `info`; `--lan` opens the app to the network (see [Opening an app to the network](#opening-an-app-to-the-network)) |
| `bothy stop` | `down --remove-orphans` (keeps the database) |
| `bothy rebuild [--lan]` | `down --remove-orphans`, `build --pull` (fresh base images), `up -d --remove-orphans`; keeps the database |
| `bothy destroy` | `down -v --remove-orphans`, deleting the app's volumes including the database; asks first |
| `bothy info` | the app's address and the ports Docker gave its services |
| `bothy logs [args]` | `logs [args]`: what every service has logged so far, or e.g. `bothy logs -f appserver` to follow one service, `bothy logs --tail 50 database` for its last lines. In a Rust app `appserver` means the app's own output |
| `bothy artisan <args>` | `php artisan <args>` in the `appserver` container. In a Rust app, one of the app's own commands (see [Running a Rust app's commands](#running-a-rust-apps-commands)) |
| `bothy tinker` | `php artisan tinker` |
| `bothy composer <args>` | `composer <args>` in `appserver` |
| `bothy audit [args]` | checks the app's dependencies against the published security advisories: `composer audit [args]` in `appserver`, or in a Rust app `cargo audit [args]` (see [Rust apps and bothy cargo](#rust-apps-and-bothy-cargo)) |
| `bothy cargo <args>` | `cargo <args>` on this machine, inside a macOS sandbox, for a Laravel for Rust app (see [Rust apps and bothy cargo](#rust-apps-and-bothy-cargo)) |
| `bothy test [args]` | `php artisan test [args]`. In a Rust app, `cargo test [args]` against a database of bothy's own (see [Testing a Rust app](#testing-a-rust-app)) |
| `bothy testf <filter> [args]` | `php artisan test --filter <filter> [args]`. In a Rust app, `cargo test <filter> [args]` |
| `bothy pest [args]` | `vendor/bin/pest [args]`, so Pest's own flags and `bothy pest --help` work |
| `bothy lint [args]` (or `pint`) | `vendor/bin/pint [args]`: fixes the code style; `--test` only checks, `--dirty` only looks at files with uncommitted changes. An app without Pint gets the command to add it. In a Rust app, `bothy cargo fmt`, with `--test` as fmt's `--check` (there is no `--dirty`) |
| `bothy ci` | the team's usual CI checks, before you push (see [Checking before you push](#checking-before-you-push)) |
| `bothy mfs [args]` | wipes the database: `migrate:fresh --seed --seeder=TestDataSeeder [args]`; `--seeder=OtherSeeder` picks another seeder. In a Rust app the default is `test_data` |
| `bothy horizon` | Horizon in the foreground (ctrl-c to stop). In a Rust app, the app's queue worker (`queue:work`) |
| `bothy assets` | `npm run build` on this machine (not in a container), once; exits with npm's exit code |
| `bothy watch [--every N]` | `npm run build` on this machine (not in a container), then again whenever a file under `resources/` changes; checks every second, or every N seconds (e.g. `0.5`); ctrl-c to stop. In a Rust app it also rebuilds and restarts the app when its code changes |
| `bothy cshare [email...]` | `cloudflared tunnel --url ...` on this machine: puts the app on a public Cloudflare address until ctrl-c; emails limit who can open it (see [Sharing an app with someone else](#sharing-an-app-with-someone-else)) |
| `bothy shell` (or `ssh`) | a bash shell in `appserver` |
| `bothy mysql` (or `database`) | a MariaDB client on the app's database, as root |
| `bothy db-import <file>` | backs up the database, wipes it, then loads a `.sql` or `.sql.gz` dump (see [The database](#the-database)) |
| `bothy db-export [file]` | dumps the database, by default to `<folder>-<date>-<time>.sql.gz`; never overwrites |

These work from any folder:

| Command | What it does |
| --- | --- |
| `bothy ls` | lists running bothy projects |
| `bothy poweroff` | stops every running bothy project and the proxy |
| `bothy volumes` | lists every bothy volume and its size, running or not |
| `bothy version` | prints the version, and says if a newer release is out |
| `bothy self-update` | replaces bothy with the latest release, after asking (see [Updating](#updating)) |
| `bothy install-skills [--all]` | installs the Claude Code skill for this bothy; `--all` adds the lando migration skill (see [Install the Claude Code skills](#install-the-claude-code-skills)) |

Put `--dry-run` before any command to see the docker commands without running them:

```bash
bothy --dry-run mfs
```

### Rust apps and bothy cargo

A Laravel for Rust app is built on your Mac, not in a container: your editor's rust-analyzer builds it there anyway, and the binary cargo makes is a Mac program. Building runs code from the app's dependencies (build scripts and macros), so `bothy cargo` runs cargo inside macOS's own sandbox (`/usr/bin/sandbox-exec`), with rules built into bothy. Under every set of rules cargo can't read `.env` (or its relatives, such as `.env.testing`), `~/.ssh` or the rest of your home folder, can't write to `.git` or your editor settings, and can't start other apps. It gets a fresh temp folder of its own for each run.

| Commands | Network | Writes |
| --- | --- | --- |
| `add`, `remove`, `update`, `fetch`, `generate-lockfile` | on | `Cargo.toml`, `Cargo.lock` and cargo's download folders in `~/.cargo` |
| `fmt` | off | the app's files, except `.git`, `.env` and editor settings |
| `audit` | on | as the dependency commands, plus the advisory database in `~/.cargo/advisory-db` |
| everything else (`build`, `check`, `clippy`, `doc` ...) | off | `target/` only |

The dependency commands download crates but run none of their code, which is why they are the only ones with the network. Before a build, bothy runs `cargo fetch` under the dependency rules, so the build itself needs no network.

bothy also passes cargo only the environment variables it needs (`PATH`, `HOME`, locale, terminal, `CARGO_*` and `RUST*` settings), leaving out anything named like a token, secret, password or credential. API keys in your shell don't reach dependency code.

It refuses `run`, `test` and `bench` (they run the app's code, which needs its `.env` and database: `bothy start` runs the app, `bothy artisan` runs its commands and `bothy test` runs its tests), `fix` and `clippy --fix` (they compile and then rewrite your source), and commands that reach outside the app (`install`, `publish`, `login`, `new` ...).

`cargo audit` reads `Cargo.lock` and checks it against the RustSec advisory database, which it downloads from GitHub, and against crates.io for yanked versions. It runs none of the app's code. It is a program of its own, which you install once with `cargo install cargo-audit --locked`; until then bothy says so. `bothy audit` runs it too, so the same command works in a PHP app and a Rust app.

A sandbox refusal can look like something else: "Operation not permitted" on a path, "File exists", "too many open files", or a missing executable. bothy doesn't add anything to cargo's own message, so keep these in mind when a failure makes no sense.

On Linux there is no sandbox-exec, so `bothy cargo` runs cargo unsandboxed and says so.

### Starting a Rust app

A Rust app runs on your Mac, so its `compose.dev.yml` holds only the services around it (see [the compose file](#the-composedevyml-bothy-expects)). In a folder with a `Cargo.toml`, `bothy start`:

- picks the port the app will listen on: 8000, or the next free one if something is using it. You never type the port, since you use the `bothy.localhost` address, so bothy ignores any `SERVER_PORT` in your shell or `.env`
- starts the database and a "signpost": a container that does nothing but carry the labels telling the bothy proxy to send `https://<app>.bothy.localhost` to that port on your Mac
- builds the app with `cargo fetch` and `cargo build`, under the same rules as `bothy cargo`, in your terminal, so you see any compile error. If the build fails, the app isn't started
- starts the program cargo built in the background and waits until it is listening, then for the proxy to have its route

Waiting for the route means asking for the app's home page, which makes it the app's first request. If that answers 500, `start` still ends with the app running, but warns you and shows the end of the app's output. On a fresh database that is usually migrations that haven't run (the sessions table is missing), so run `bothy artisan migrate`.

```
The app's database is laravel on 127.0.0.1:54187 (bothy sets DATABASE_URL, whatever .env says)
The app is running. Its output is in /Users/you/code/myapp/target/bothy/app.log

app       https://myapp.bothy.localhost  (the app runs on this Mac, on port 8000)
database  127.0.0.1:54187  (database laravel, user laravel, password laravel)
```

The app runs in a sandbox of its own, narrower than a terminal's: it can read the app folder and its `.env`, write to `storage/`, and talk and listen on this Mac only, so it can reach its database but not the internet (unless the app asks for it: see [Letting a Rust app reach the internet](#letting-a-rust-app-reach-the-internet)). It gets the same short list of environment variables as cargo, plus `SERVER_PORT`, `SERVER_HOST=127.0.0.1` and the addresses of the services around it: a `DATABASE_URL` built from the database container's own login and port, a `REDIS_URL` for redis, `MAIL_HOST` and `MAIL_PORT` for the mail catcher, and an `AWS_ENDPOINT` if the app has the S3 server. The app is outside Docker, so it can't use those services by name, and their ports change with every start; bothy sets these whatever `.env` says. Everything else the app needs belongs in `.env`.

Mail needs one more thing. Laravel for Rust ships no SMTP mailer, so mail only reaches the mail catcher if the app has one added, with `MAIL_MAILER=smtp` in `.env`. The catcher's page is at `https://mail-<app>.bothy.localhost`. Closing the terminal doesn't stop it; `bothy stop` does, before it stops the database.

Rust is compiled, so an edit to the app's code does nothing until the app is rebuilt and restarted. (A PHP edit takes effect on the next request.) `bothy watch` does that for you. As well as rebuilding the assets when `resources/` changes, in a Rust app it runs `cargo build` and swaps the running app whenever something changes in `src/`, `database/`, `build.rs`, `Cargo.toml`, `Cargo.lock` or `.env`. It needs the stack up, so run `bothy start` first. The old copy serves until the new one has built, and carries on serving if the build fails: fix the error and save again. Without a watch running, a second `bothy start` does the same swap once.

bothy keeps no note of the port or of the app: `bothy info` reads the port back from the signpost, and `bothy stop` finds the app by asking the Mac which processes are running that app's program. A second `bothy start` keeps the port; `bothy stop` then `bothy start` picks afresh.

`bothy logs appserver` shows the app's output, and `-f` follows it. In a Rust app `appserver` means the app, since the signpost container never logs anything. `bothy logs` with no service shows docker's logs for the other services and then the app's, and `bothy logs database` is docker's as usual. Of docker's options, the app's output honours `-f`, `--tail` and `--no-log-prefix`.

### Running a Rust app's commands

A Laravel for Rust app has no separate `artisan`: `migrate`, `route:list`, `queue:work` and the rest are commands of the app's own program, the one cargo builds. `bothy artisan <command>` builds the app first (`cargo fetch` and `cargo build`, which take a moment when nothing has changed), so the command runs your code as it is now, then runs the program with that command in your terminal. `bothy artisan list` shows the commands the app has.

```bash
bothy artisan migrate
bothy artisan migrate:status
```

The command runs in the same sandbox as the running app, with the same environment and `DATABASE_URL`, so it needs the database up: run `bothy start` first. Unlike the running app it can also write under `database/`, which is where `make:migration` puts a new migration. A command that writes anywhere else in the app fails with "Operation not permitted".

Laravel for Rust has few `make:` commands so far. For one the app doesn't have, bothy says so plainly:

```
$ bothy artisan make:model TodoItem -mf
bothy: make:model is not supported by Laravel for Rust (yet)
```

A build made by `bothy artisan` doesn't change the running app, which carries on with the program it started with until `bothy watch` or the next `bothy start` swaps it. When the build changed the program and the app is running, bothy says so.

`bothy mfs` runs `migrate:fresh --seed --seeder=test_data`. A Rust app's seeders are functions, so the team's `TestDataSeeder` is a function called `test_data`; `bothy mfs --seeder=name` picks another.

`bothy horizon` runs the app's queue worker the same way, as `bothy artisan queue:work`, in your terminal until ctrl-c. It isn't restarted when the code changes: stop it and run it again.

### Testing a Rust app

`bothy test` runs `cargo test`, and `bothy testf <filter>` runs only the tests whose names contain the filter. Anything after that goes to cargo, so `bothy test -- --nocapture` shows what the tests print.

```
$ bothy test
The tests use the bothy_ci database on 127.0.0.1:54187 (yours isn't touched)
```

The tests never see your development database. bothy points them at a database of its own in the app's MariaDB, `bothy_ci`, through a login that can reach only databases whose names start `bothy_ci`. Laravel for Rust then runs each test in a numbered copy of the database it is given (`bothy_ci_1`, `bothy_ci_2` ...), one for each test running at once, and makes them as it needs them. The first run creates the database and the login; `bothy destroy` removes them with everything else. It needs the stack up.

The test programs are built first, under the same rules as `bothy cargo build`. Running them then gets what the running app gets: `.env` (or `.env.testing` when the app has one), `storage/` and this Mac's network.

The commands that run PHP in the app container have nothing to run in a Rust app, so each says what to use in its place: `composer` (`bothy cargo add` and friends), `pest` (`bothy test`), `shell` and `tinker`. `lint` and `pint` run `bothy cargo fmt` instead, `audit` runs `cargo audit`, and `ci` runs Rust's counterparts of its checks (see [Checking before you push](#checking-before-you-push)).

### Letting a Rust app reach the internet

A Rust app can reach only your Mac while it runs. An app that has to call an outside service, such as an AI API or single sign-on, says so in its `compose.dev.yml`, with one more label on `appserver`:

```yaml
    labels:
      - bothy.internet=true
```

From the next `bothy start`, the app can connect to any address, and so can the commands `bothy artisan` and `bothy horizon` run. bothy prints a line saying so every time. It is all or nothing: macOS's sandbox can't allow by site name. `bothy test` is unchanged, and its tests reach this Mac only.

The label is in the compose file so that it is committed and reviewed with the app, and so that someone who clones the app has nothing to remember. bothy reads it from the running stack, not from the file, so an edit to the file changes nothing until the next `bothy start`.

With the internet open, code inside the app, its dependencies included, can read `.env` and send it anywhere. Treat adding the label as you would adding a dependency, and look at the diff.

### If the sandbox gets in the way

Laravel for Rust changes quickly, and one day a new version may need something bothy's rules don't allow yet, such as a temp file somewhere new. Until a bothy release catches up, `--no-sandbox` runs one command without the sandbox:

```bash
bothy --no-sandbox artisan queue:work
```

It goes before the command, like `--dry-run`, and covers that command only: cargo, and the app's program when `start` or `artisan` runs it. bothy says so each time. An app started this way has no sandbox, so it can reach the internet, until the next `bothy start` or `bothy stop`. Everything else stays as it was: cargo and the app still get only the short list of environment variables, and the commands `bothy cargo` refuses stay refused.

It needs a terminal, so an agent can't use it. It is for a developer who has seen what failed and chosen to run that one command without the rules. If you find you need it, the rules need a fix, so say so.

### Updating

`bothy self-update` downloads the latest release for your machine, checks it against the release's `SHA256SUMS` file, and swaps it in. It shows the release notes and asks first; `--yes` skips the question, and `--check` only reports, exiting 0 when you're up to date, 1 when a newer release is out and 2 when it couldn't find out.

After the swap it runs the new binary once. If that fails, which is what happens on a Mac that blocks downloaded binaries, it puts the old one back and points you at [Build from source](#build-from-source).

A binary built from source isn't replaced: update it with `git pull` and `make install`.

A new release may carry changed skills too. After updating, `bothy install-skills --dry-run` shows whether it has.

### Checking before you push

`bothy ci` runs, on your Mac, the checks the team's GitLab pipelines run in their test stage, so a forgotten `composer update` shows up quickly, not after a push and a long wait. With the stack up, it checks:

1. **env keys:** `.env` and `.env.example` have the same keys, both ways. The pipelines can't see your own `.env`, so this is bothy's stand-in for their env checks: it catches a key added to one file and not the other. bothy's own `BOTHY_*` keys are left out. It prints key names only, never values.
2. **stray dd/dump:** no `dd(` or `dump(` under `app/`, the same search as CI's, except that this one really fails.
3. **composer audit**
4. **pint:** `pint --test`. An app without Pint fails this check, with the command to add it.
5. **tests:** `php artisan test` against MariaDB, in parallel when paratest is installed.

Every check runs, then a summary lists each one; it exits 1 if any failed.

In a Laravel for Rust app the same idea runs with Rust's tools, each through `bothy cargo` and so in its sandbox:

1. **env keys:** as above.
2. **stray dbg!:** no `dbg!(` under `src/`, Rust's answer to `dd(`.
3. **cargo audit:** needs cargo-audit installed (see [Rust apps and bothy cargo](#rust-apps-and-bothy-cargo)); without it this check fails with the command to install it.
4. **cargo fmt:** `cargo fmt --check`, Pint's `--test`.
5. **clippy:** `cargo clippy -- -D warnings`, so a warning fails the check. PHP apps have no counterpart here.
6. **tests:** `bothy test`, on the same `bothy_ci` database.

The tests run in a database of bothy's own, `bothy_ci`, which `bothy ci` creates in the app's MariaDB along with a `bothy_ci` user that can only reach that database and the copies parallel testing makes. It says so on the run that creates them, and `bothy destroy` removes them. Your own database and its data aren't touched: a test pointed at it by mistake gets "access denied". Tests that pass under `bothy test` (in-memory SQLite) can fail here; that is usually a real difference between the two databases, such as a query on a column that doesn't exist, which SQLite lets through.

`bothy ci`, `bothy test`, `bothy testf` and `bothy pest` refuse to run while Laravel's config is cached (`bootstrap/cache/config.php`). With a cached config Laravel ignores the tests' own database settings, so they would run against your database and wipe it. `bothy artisan config:clear` removes the cache.

It is nearly as good as CI, not CI: it skips CI's checks against the QA and production settings held in GitLab, and doesn't build the image.

### The database

To use a GUI database client, `bothy info` shows the port and login. The port is random unless you pin it by setting `BOTHY_FORWARD_DB_PORT` in the app's `.env`, if the app's `compose.dev.yml` uses it as below.

`bothy db-import` checks the dump before it touches anything: it refuses an empty file, and reads a `.gz` all the way through, so a truncated download fails before the wipe. Then it backs up the current database to the system's temp folder and prints the path, so if the import goes wrong, `bothy db-import <that path>` puts it back. If the database is over 1 GB it asks whether to skip the backup, and without a terminal to ask on it refuses to run.

The temp folder clears itself, so copy the backup somewhere else if you want to keep it. On macOS that is `$TMPDIR`, where files are removed after a few days unused. On Linux it is usually `/tmp`, which many systems empty on reboot.

A dump inside the app folder can be committed to git, or copied into the next image built from the folder. So when `db-export` writes one there, or `db-import` reads one, bothy checks that git ignores it, and that `.dockerignore` has the lines `**/*.sql` and `**/*.sql.gz` (a bare `*.sql` there only covers the top of the folder). If not, it asks whether to add the missing lines; for `.gitignore` they are `*.sql` and `*.sql.gz`. Without a terminal, which is how an agent runs it, it prints a warning and changes nothing. The export or import goes ahead whatever you answer.

The git check needs git and a repo. The `.dockerignore` check runs when the folder has a `Dockerfile` or a `.dockerignore`, and only looks for those two lines: it doesn't work out what the file's other patterns match. A dump outside the app folder isn't checked, and one with a name that doesn't end in `.sql` or `.sql.gz` gets the warning without the offer.

### Opening an app to the network

By default an app's ports are only reachable from your own Mac. To try it from another device, such as your phone over Tailscale, run `bothy start --lan`. That opens the app server and the mail catcher on every interface, and `start` lists what it opened. The next `bothy start` without `--lan` closes them again; so does a `bothy rebuild` without it.

`--lan` works by setting `BOTHY_BIND=0.0.0.0` for compose, and the app's `compose.dev.yml` decides which ports follow it (see [below](#the-composedevyml-bothy-expects)). Without `--lan`, bothy sets `BOTHY_BIND=127.0.0.1`, so a value left in your shell or the app's `.env` can't open anything. Other services, the database included, stay on loopback. If you want one of them on the network, change its line in `compose.dev.yml` yourself.

The `*.bothy.localhost` addresses only work on your own Mac, so from another device use your Mac's address and the port `bothy info` shows for `appserver`.

A Rust app runs on your Mac, so for one `--lan` makes the app itself listen on every interface, not `127.0.0.1` alone, under sandbox rules that allow it. What it may connect to stays this Mac only. `bothy info` shows the address to use, such as `http://192.168.1.20:8000`. If `bothy watch` restarts the app it stays open, and the next `bothy start` without `--lan` closes it. The app has to be running with `APP_ENV=local`: in any other environment Laravel for Rust answers "400 Bad Request" to an address that isn't the one in `APP_URL`, which goes for `bothy cshare`'s address as well.

`bothy info` marks any port published on every interface "(open to the network)" and shows it on your Mac's address on the local network, the one another device on the same Wi-Fi would use. It picks the first private address on an interface that is up, passing over VPN tunnels (Tailscale's too) and virtual machine bridges, and shows `127.0.0.1` if it finds none. `start` warns if something is open without `--lan`, which usually means a line in `compose.dev.yml` that leaves out the address.

### Sharing an app with someone else

To show your work to someone who isn't on your network, such as the developer who wrote the app, run `bothy cshare` with the stack up:

```bash
bothy cshare                      # anyone who has the address can open it
bothy cshare jenny@example.com    # only Jenny, with a code Cloudflare emails her
```

It runs [cloudflared](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/) on your Mac (`brew install cloudflared`), which opens a Cloudflare quick tunnel to the app server's port (for a Rust app, the port the app listens on on your Mac). That needs no Cloudflare account and no login. cloudflared prints a random address such as `https://four-random-words.trycloudflare.com`, which works a few seconds later and stops working when you press ctrl-c. The next run gets a new address. Nothing on your Mac is opened to the network and nothing is left running, so `--lan` isn't needed.

With email addresses, a visitor has to type in their own address and then a code Cloudflare emails them. They don't need a Cloudflare account. Give several addresses, or everyone at a domain with `'*@example.com'` (in quotes, so the shell leaves the `*` alone).

What goes out is your development app as it stands: debug pages, the seeded logins and whatever data you last loaded. So:

- **Without an email address the random address is the only protection.** Give one whenever the database holds a copy of real data.
- **Cloudflare can read the traffic.** The visitor's HTTPS connection ends at Cloudflare, which passes the requests on to your Mac. The email addresses you give go to Cloudflare too.
- **Only the app server is shared.** The mail catcher, the database and the app's other services stay on your Mac.

The app needs to trust proxies, as it already does for bothy's own proxy; its links then use the shared address. Links built from `APP_URL` outside a request, such as those in queued mail, still point at `<app>.bothy.localhost`.

If the app has a `public/hot` file, left by Vite's dev server, bothy warns you: while it exists Laravel points every page at the dev server on your Mac for its scripts, so a visitor gets a page that doesn't work. Stop the dev server, or delete the file, and run `bothy assets`.

Quick tunnels are meant for this kind of short look: Cloudflare gives no uptime guarantee, allows 200 requests at a time, and doesn't pass Server-Sent Events. cloudflared needs to reach Cloudflare on port 7844, and a VPN can block that; if its connectivity checks say so, try with the VPN off.

`cshare` needs a terminal, so an agent can't run it.

### Addresses

The app itself is at `<app>.bothy.localhost`. Other services can have an address of their own too: give them Traefik labels and the `bothy` network as for `appserver`, with router and service names that won't clash with another app's. Converted apps put the mail catcher at `mail-<app>.bothy.localhost`, the same naming as the team's QA servers. `bothy info` lists each address under its service's name, and the app's as `app`. For an S3 server (RustFS) it also shows the console's login, read from the container's `RUSTFS_ACCESS_KEY` and `RUSTFS_SECRET_KEY`.

The certificate is a wildcard, and wildcards only cover one level, so the extra part goes in front with a dash (`mail-myapp`), never as a dot: `mail.myapp.bothy.localhost` fails with a certificate error.

## The compose.dev.yml bothy expects

bothy hard-codes a few conventions. An app's `compose.dev.yml` needs:

- a project name ending in `-dev`, e.g. `name: myapp-dev` (this is how `bothy volumes` recognises its own volumes)
- the PHP service named `appserver`
- a MariaDB 10 service named `database`, configured with the `MARIADB_*` environment variables, with its data in a named volume. Without one, MariaDB's image puts it in an anonymous volume, and the next `up` after `bothy stop` starts with an empty database
- three Traefik labels and the external `bothy` network on `appserver`, to be served by the proxy
- every published port on an explicit address: `${BOTHY_BIND:-127.0.0.1}` for `appserver` and the mail catcher, so `--lan` can open them, and `127.0.0.1` for everything else. A port with no address is published on every interface

Trimmed to the parts bothy cares about:

```yaml
name: myapp-dev

services:
  appserver:
    ports:
      - "${BOTHY_BIND:-127.0.0.1}::6060"   # Docker picks a free port; --lan opens it
    labels:
      - traefik.enable=true
      - traefik.http.routers.myapp.rule=Host(`myapp.bothy.localhost`)
      - traefik.http.services.myapp.loadbalancer.server.port=6060
    networks:
      - default
      - bothy

  database:
    image: mariadb:10.11
    volumes:
      - database:/var/lib/mysql      # named, so stop and rebuild keep the data
    ports:
      - "127.0.0.1:${BOTHY_FORWARD_DB_PORT:-}:3306"   # always loopback

volumes:
  database:

networks:
  bothy:
    external: true                    # created by the bothy proxy
```

A Laravel for Rust app differs in one service. `appserver` is not the app but a signpost: a container that does nothing, whose labels give the proxy the app's address on your Mac in place of a container port. `bothy start` sets `SERVER_PORT`. It publishes no port of its own. The app reaches the other services from outside Docker, so each needs a port published on `127.0.0.1`: the database as above, redis on `"127.0.0.1::6379"`, the mail catcher's SMTP port on `"127.0.0.1::1025"`, and the optional S3 server on `"127.0.0.1::9000"`. bothy finds them by those container ports.

```yaml
  appserver:
    image: registry.k8s.io/pause:3.10.2@sha256:f548e0e8e3dc1896ca956272154dde3314e8cc4fde0a57577ee9fa1c63f5baf4
    labels:
      - traefik.enable=true
      - traefik.http.routers.myapp.rule=Host(`myapp.bothy.localhost`)
      - traefik.http.services.myapp.loadbalancer.server.url=http://host.docker.internal:${SERVER_PORT:-8000}
    networks:
      - bothy
```

Both whole files are in the `bothy` skill: `reference/php/`, which also holds the `docker/` files a PHP app's development image is built from, and `reference/rust/compose.dev.yml`.

If your app's image inherits a healthcheck that only runs every 30 seconds, Traefik won't route to the app until it first reports healthy. Adding `healthcheck: {start_period: 30s, start_interval: 1s, interval: 30s}` to `appserver` fixes that.

## Contributing

Found a bug, or have an idea? Please [open an issue](https://github.com/ohnotnow/bothy/issues). Pull requests are switched off for this repo.

To work on your own copy, clone the repo (see [Build from source](#build-from-source)) and run `go vet ./...` and `go test ./...` to check your changes.

## Licence

MIT. See [LICENSE](LICENSE).
