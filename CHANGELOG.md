# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.14.1] - 2026-12-25
### Changed
- The shared proxy runs Traefik v3.7.23, up from v3.7.18. The newer releases fix ten security advisories, all in Traefik features bothy's own setup doesn't use. Your proxy is recreated on the next `bothy start`.
- The release workflow uses the latest major versions of its GitHub Actions, runs `go mod verify`, and uses govulncheck v1.11.0.
- The README asks for issues rather than pull requests.

## [0.14.0] - 2026-12-19
### Added
- `bothy cargo <args>` for Laravel for Rust apps: runs cargo on the Mac inside macOS's sandbox, with rules built into bothy. Dependency commands (`add`, `remove`, `update`, `fetch`) get the network and may write `Cargo.toml`, `Cargo.lock` and cargo's downloads; `fmt` may write the app's files; everything else (`build`, `check`, `clippy` ...) runs after a `cargo fetch`, with no network, writing only `target/`. None of them can read `.env` (or its relatives, such as `.env.testing`) or the rest of your home folder, or reach Docker's socket, and each run gets a temp folder of its own. Cargo gets only the environment variables it needs. `run`, `test`, `fix` and commands that reach outside the app are refused for now. On Linux cargo runs unsandboxed, with a warning.
- `bothy start`, `rebuild` and `info` understand a Laravel for Rust app (a `Cargo.toml` in the folder). The app runs on the Mac, so `start` picks the port it will listen on (8000, or the next free one), starts the database and a "signpost" container whose labels point the proxy at that port, builds the app with cargo in bothy's sandbox, and starts it in the background in a sandbox of its own (the app folder and `.env` readable, `storage/` writable, this Mac's network only), so `start` ends with a working app as it does for PHP. If the app's home page answers 500 when `start` checks the proxy's route (on a fresh database, usually migrations that haven't run), `start` warns and shows the end of the app's output. A second `start` rebuilds and swaps the running app. `stop`, `rebuild`, `destroy` and `poweroff` stop the app first. `info` shows the port and whether anything is listening on it. The `bothy` skill carries a reference `compose.dev.yml` for a Rust app.
- `bothy artisan <command>` and `bothy mfs` work in a Laravel for Rust app. The app's console commands (`migrate`, `route:list`, `queue:work` ...) are part of its own program, so `artisan` builds the app first, to run the code as it is now, then runs the program with that command, in the same sandbox and with the same database as the running app, plus write access to `database/` for `make:migration`. It needs the stack up. When the build changed the program and the app is running, it says the running app is still the old build until `bothy watch` or `bothy start` swaps it. A `make:` command the app doesn't have gets a plain answer, such as "make:model is not supported by Laravel for Rust (yet)". `mfs` runs `migrate:fresh --seed --seeder=test_data`, the Rust form of the team's `TestDataSeeder`; `--seeder=name` picks another.
- `bothy test` and `bothy testf <filter>` work in a Laravel for Rust app: `cargo test` in the sandbox, against a database of bothy's own (`bothy_ci`, the one `bothy ci` uses) through a login that can't reach the developer's database. The test programs are built under the build rules, then run with what the running app gets. `bothy horizon` runs the app's queue worker (`queue:work`) in the foreground.
- `bothy start --lan` and `rebuild --lan` open a Laravel for Rust app to the network: the app itself listens on every interface, under sandbox rules that allow it, and `info` shows the address to use. A restart by `bothy watch` keeps it open; the next `start` without `--lan` closes it.
- In a Rust app `composer`, `tinker`, `shell` and `pest` say what to use in their place, where they used to fail trying to run PHP in the signpost container. `lint` and `pint` run `bothy cargo fmt`, the Rust app's style fixer, with Pint's `--test` as fmt's `--check`.
- `bothy cshare` works for a Laravel for Rust app: the tunnel goes to the port the app listens on on the Mac, and it refuses if the app isn't running there.
- `bothy cshare` warns when the app has a `public/hot` file, PHP or Rust: while Vite's dev server file exists, pages load their scripts from the developer's Mac and don't work for a visitor.
- `bothy logs` in a Laravel for Rust app shows the app's own output. `appserver` means the app there, since the signpost container logs nothing: `bothy logs appserver` reads the file `start` sends the app's output to, with `-f`, `--tail` and `--no-log-prefix` working, and `bothy logs` with no service shows docker's logs and then the app's.
- `bothy watch` in a Laravel for Rust app also rebuilds and restarts the app when its code changes (`src/`, `database/`, `build.rs`, `Cargo.toml`, `Cargo.lock` or `.env`), beside rebuilding the assets when `resources/` changes. It needs the stack up. The old copy serves until the new one is built, and carries on if the build fails.
- `bothy --no-sandbox <command>` runs cargo and a Rust app's program without the macOS sandbox, for that one command, in case a new Laravel for Rust needs something the rules don't allow yet. It needs a terminal, so an agent can't use it, and bothy says each time that the sandbox is off.
- The `bothy` skill tells agents to use `bothy cargo` in a Rust app, and not to work round a refusal or a sandbox block.
- A Laravel for Rust app can be allowed to reach the internet while it runs, for an AI service or single sign-on: add the label `bothy.internet=true` to `appserver` in its `compose.dev.yml`. The sandbox then also lets it check HTTPS certificates with macOS's trust service, which laravel-rust's HTTP client needs. Without it the app reaches only the Mac. bothy reads the label from the running stack, so it takes effect at the next `start`, and says each time it runs the app that the internet is open. `bothy test` stays offline.
- `bothy ci` works in a Laravel for Rust app, with Rust's counterparts of its checks: env keys as before, no stray `dbg!(` in `src/`, `cargo audit`, `cargo fmt --check`, `cargo clippy -- -D warnings`, and `bothy test` on the `bothy_ci` database. Each cargo step runs through `bothy cargo`, in its sandbox.
- `bothy audit` checks the app's dependencies against the published security advisories, whichever kind of app it is: `composer audit` in a PHP app, `cargo audit` in a Laravel for Rust app. `bothy cargo audit` works too, under sandbox rules of its own: the dependency rules plus writes to cargo-audit's advisory database, and macOS's certificate checks. cargo-audit is installed by the developer (`cargo install cargo-audit --locked`); without it bothy says so.
- The reference `compose.dev.yml` for a Rust app gains redis, a mail catcher (mailpit), and an optional S3 server (RustFS, with its bucket made on start), as the PHP one has. A Rust app runs outside Docker, so bothy tells it where they are when it runs it: `REDIS_URL`, `MAIL_HOST` and `MAIL_PORT`, and `AWS_ENDPOINT`, beside `DATABASE_URL`, whatever `.env` says. Laravel for Rust ships no SMTP mailer, so the app needs one added before mail reaches the catcher.

### Changed
- `bothy <command> --help` (or `-h`) prints that command's line from the help and runs nothing, in or out of an app folder. Before, most commands refused it as an argument they don't take, `version` ignored it, and `info` complained about a missing `compose.dev.yml`. Commands that pass their arguments on (`artisan`, `composer`, `cargo`, `pest` ...) still hand `--help` to that program.
- The files a PHP app needs to run under bothy (`compose.dev.yml` and the `docker/` folder) moved from the `bothy-lando-migrate` skill into the `bothy` skill, as `reference/php/`, beside the Rust app's `reference/rust/`. The migration skill works from them there. `install-skills` never deletes anything, so a machine with the migration skill installed keeps its old copies: delete `~/.claude/skills/bothy-lando-migrate/reference/`.

## [0.13.1] - 2026-12-15
### Changed
- The `bothy-lando-migrate` skill handles PHP 8.6, whose base image has no pcov yet: it checks the image, leaves the pcov lines out of the development Dockerfile when pcov is missing, and tells the developer the app has no code coverage until it returns.

## [0.13.0] - 2026-12-11
### Changed
- `start`, `stop`, `rebuild`, `destroy` and `poweroff` pass `--remove-orphans` to docker compose, so renaming or removing a service in `compose.dev.yml` no longer leaves its old container running.
- The `bothy-lando-migrate` skill no longer trusts a `.env.example` still holding the Laravel template's `127.0.0.1` for the redis and mail hosts, and asks the developer instead. Once the app is up it checks the hosts the running app really uses with `bothy artisan tinker --execute`, along with the cache store, which catches a leftover `CACHE_DRIVER` line.

## [0.12.0] - 2026-11-30
### Added
- `bothy cshare [email...]`, which puts the app on a public Cloudflare address until ctrl-c, for showing work to someone outside your network. It runs `cloudflared tunnel --url` (a quick tunnel, no account needed) to the app server's loopback port. Email addresses limit who can open the address, with a code Cloudflare emails them. It needs a terminal, and the `bothy` skill tells agents never to run it.

## [0.11.0] - 2026-11-26
### Added
- `bothy pest`, which runs `vendor/bin/pest` with its arguments, so Pest's own flags and `--help` work. Like `test`, it refuses while Laravel's config is cached.
- `bothy lint` (or `bothy pint`), which runs `vendor/bin/pint` with its arguments. An app without Pint gets the same message as in `bothy ci`.

### Changed
- The `bothy-lando-migrate` skill no longer rewrites an app's agent guidance (`.ai/guidelines/`, `CLAUDE.md`, `AGENTS.md`) or offers to regenerate it with Boost.
- The `bothy` skill lets agents run `bothy artisan tinker --execute '...'` for debugging, with the quoting to use, no printing of secrets, and the same go-ahead as `bothy mfs` for database writes. Interactive `bothy tinker` stays the developer's.

## [0.10.1] - 2026-11-25
### Changed
- The proxy's compose file is now a file in the repo, built into the binary, so Dependabot can offer updates to the pinned Traefik image. bothy behaves as before.

## [0.10.0] - 2026-11-25
### Added
- `db-export` and `db-import` check that a dump inside the app folder is ignored by git and by `.dockerignore`. On a terminal they offer to add the missing lines; without one they print a warning for an agent to pass on. The export or import goes ahead either way.
- `TECHNICAL_OVERVIEW.md`, `CLAUDE.md` and this changelog.

### Changed
- The `bothy-lando-migrate` skill writes `**/*.sql` and `**/*.sql.gz` into `.dockerignore`, where a bare `*.sql` only covers the top of the folder.
- The `bothy` skill tells agents to pass the dump warning on to the developer.

## [0.9.0] - 2026-11-25
### Added
- `bothy logs`, which passes its arguments to `docker compose logs`.

## [0.8.0] - 2026-11-25
### Changed
- `install-skills` installs only the `bothy` skill. `--all` adds `bothy-lando-migrate`, which is then kept up to date until its folder is deleted.

## [0.7.0] - 2026-11-25
### Added
- `bothy ci`: the team's usual CI checks run locally (env keys, stray `dd`/`dump`, `composer audit`, Pint, and the tests against MariaDB in a `bothy_ci` database of its own).

### Fixed
- `test` and `testf` refuse to run while Laravel's config is cached, which would have pointed the tests at the developer's own database.

## [0.6.0] - 2026-11-24
### Added
- The `bothy-lando-migrate` skill, which takes an agent through moving an app from lando to bothy.
- `info` shows the console login for a RustFS (S3) service.

### Changed
- The `bothy` skill lets agents start, stop and rebuild stacks when the developer asks, and has them ask before wiping the database.

## [0.5.0] - 2026-11-23
### Added
- `bothy assets`: `npm run build` on the host, once, exiting with npm's exit code.

### Changed
- `info` shows the machine's local network address for a port opened with `--lan`.

## [0.4.1] - 2026-11-22
### Added
- `start --lan` and `rebuild --lan` open the app server and mail catcher to the network. Without the flag bothy sets `BOTHY_BIND=127.0.0.1`.
- `info` marks ports that are open to the network, and `start` warns when one is open without `--lan`.

### Changed
- The `bothy` skill keeps agents off every command that wipes the database, and the README gains a `permissions.deny` example.

### Fixed
- `db-export` creates its file readable only by its owner.
- `poweroff` stops the projects Docker listed even when `COMPOSE_PROJECT_NAME` is set in the shell.

## [0.4.0] - 2026-11-21
### Added
- `bothy watch`: `npm run build` on the host, then again whenever a file under `resources/` changes.

### Changed
- `info` labels each routed address with its service, so a mail catcher at `mail-<app>` no longer shows as a second app.

### Removed
- `bothy npm`. Run npm directly in the app folder.

## [0.3.0] - 2026-11-18
### Added
- The agent skill is built into the binary. `bothy install-skills` installs it, and `bothy version` says whether the installed copy is up to date.

### Changed
- `mfs` runs `migrate:fresh --seed --seeder=TestDataSeeder` in one call, and `--seeder` picks another seeder.

## [0.2.0] - 2026-11-18
### Added
- `bothy self-update`, which checks the download against `SHA256SUMS` and puts the old binary back if the new one won't run.
- `bothy version` says when a newer release is out.
- `make install`, for building from a clone.

## [0.1.1] - 2026-11-17
### Changed
- `db-import` checks the dump and backs up the current database before wiping it, and asks first when the database is over 1 GB.

## [0.1.0] - 2026-11-17
### Added
- First release: `start`, `stop`, `rebuild`, `destroy`, `artisan`, `tinker`, `composer`, `test`, `testf`, `mfs`, `horizon`, `npm`, `shell`, `mysql`, `db-import`, `db-export`, `info`, `ls`, `poweroff`, `volumes` and `--dry-run`.
- A shared Traefik proxy serving each app at `https://<app>.bothy.localhost`, with a mkcert certificate that renews itself.
- An agent skill for working in an app run by bothy.

[Unreleased]: https://github.com/ohnotnow/bothy/compare/v0.14.1...HEAD
[0.14.1]: https://github.com/ohnotnow/bothy/compare/v0.14.0...v0.14.1
[0.14.0]: https://github.com/ohnotnow/bothy/compare/v0.13.1...v0.14.0
[0.13.1]: https://github.com/ohnotnow/bothy/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/ohnotnow/bothy/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/ohnotnow/bothy/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/ohnotnow/bothy/compare/v0.10.1...v0.11.0
[0.10.1]: https://github.com/ohnotnow/bothy/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/ohnotnow/bothy/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/ohnotnow/bothy/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/ohnotnow/bothy/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/ohnotnow/bothy/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/ohnotnow/bothy/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/ohnotnow/bothy/compare/v0.4.1...v0.5.0
[0.4.1]: https://github.com/ohnotnow/bothy/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/ohnotnow/bothy/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/ohnotnow/bothy/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/ohnotnow/bothy/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/ohnotnow/bothy/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/ohnotnow/bothy/releases/tag/v0.1.0
