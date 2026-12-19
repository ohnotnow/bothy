---
name: bothy
description: Working in a Laravel app that runs under bothy (a compose.dev.yml in the project folder, no .lando.yml in use), PHP or Laravel for Rust. Use when you need to run artisan, composer, cargo, tests or tinker in such an app, or when setting up a developer's machine for one.
---

# bothy

bothy is a small wrapper over `docker compose -f compose.dev.yml`. Each
command is one compose call, apart from `assets` and `watch`, which run npm
on the Mac, `cargo`, which runs cargo there in a sandbox, and `cshare`,
which runs cloudflared there;
`bothy --dry-run <command>` prints the exact docker command instead of
running it.

## The rules for agents

- **Start, stop and rebuild stacks only when the developer asks.** That is
  `bothy start`, `stop`, `rebuild` and `poweroff`. If the stack is not
  running, say so and offer to start it. `bothy destroy` deletes the
  database: leave it to the developer.
- **Don't wipe the database on a whim.** That means `bothy mfs`, `bothy
  db-import`, and artisan's own `migrate:fresh`, `migrate:refresh`,
  `migrate:reset` and `db:wipe`. In a session where you are doing the coding
  and the developer has said a fresh database is fine, go ahead. In a more
  collaborative one, the developer may be partway through testing with data
  they set up by hand, or have loaded a real dump, and none of these keep a
  copy: ask first. Plain `bothy artisan migrate` (forward migrations only)
  is always fine.
- If a command is refused by a permission rule, don't look for another way
  to run it: tell the developer the command and let them run it.
- **To build the front-end assets, run `bothy assets`.** It runs `npm run
  build` once on the developer's Mac, outside any container, and exits with
  npm's exit code, so you can see whether the build worked. The app's
  `package.json` decides what that build runs: don't change its `build`
  script, or anything it calls, without the developer's say-so.
- **Never run `bothy watch`.** It is the same build, repeated whenever
  `resources/` changes, and it runs until stopped. Use `bothy assets`.
- **Never run `bothy cshare`.** It puts the developer's app, debug pages and
  data included, on a public address. It refuses to run without a terminal;
  don't look for a way round that, and don't run `cloudflared` yourself. If
  the developer wants to share the app, tell them the command.
- **Before installing or updating packages** (npm, composer, uv or any
  other), look for the developer's own guidance on package-manager versions
  and supply-chain settings, such as their global `CLAUDE.md`. This skill
  deliberately has none. If you find none either, say so to the developer
  before going ahead, rather than guessing at settings.
- **In a Laravel for Rust app (a `Cargo.toml` in the app folder), run cargo
  only as `bothy cargo <args>`, never bare `cargo`.** bothy runs it in a
  macOS sandbox that keeps dependency code away from the network (except
  for `add`, `remove`, `update` and `fetch`) and from the developer's
  files. If `bothy cargo` refuses a command (`run`, `test`, `fix`,
  `clippy --fix`, `install` and others), tell the developer; don't run it
  with bare `cargo` instead. Fix what clippy reports by editing the code.
- **In a Rust app, some commands run in a macOS sandbox:** `bothy cargo`,
  `test` and `testf`, `artisan`, `mfs` and `horizon`, and the app that
  `bothy start` runs. bothy doesn't say when the sandbox has blocked
  something, and a block often shows up as an odd error: "Operation not
  permitted", "File exists" or "too many open files" where none makes sense,
  or a file reported missing that is there. If something fails in a way the
  code doesn't explain, it *might* be the sandbox: tell the developer what
  failed rather than working round it. An ordinary error from the app (a
  missing seeder, a failed migration, a compile error) is the app's, not the
  sandbox's. `bothy --no-sandbox` is the developer's way to run one command
  without the sandbox. It refuses to run without a terminal: don't try it,
  and don't look for a way round that.
- Run bothy from the app's top folder. It refuses to run anywhere without a
  `compose.dev.yml` (`bothy cargo` without a `Cargo.toml`), and does not
  search parent folders.
- Run things inside the stack through bothy, not raw `docker` or
  `docker compose`.
- **Never read, copy or print mkcert's `rootCA-key.pem`** (in the folder
  `mkcert -CAROOT` names). Whoever has it can intercept every secure
  connection this Mac makes. bothy's own certificate files don't need
  touching either; bothy renews them itself.

## Commands you can use

| Command | Runs in the stack |
| --- | --- |
| `bothy artisan <args>` | `php artisan <args>` in `appserver` (in a Rust app, one of the app's own commands: see below) |
| `bothy composer <args>` | `composer <args>` in `appserver` |
| `bothy audit [args]` | checks the dependencies for known security problems: `composer audit`, or in a Rust app `cargo audit` (read-only) |
| `bothy cargo <args>` | `cargo <args>` on the Mac in a sandbox, for a Laravel for Rust app: `build`, `check`, `clippy`, `fmt`, `add`, `update` and the like |
| `bothy test [args]` | `php artisan test [args]` (in a Rust app, `cargo test [args]`) |
| `bothy testf <filter> [args]` | `php artisan test --filter <filter> [args]` (in a Rust app, `cargo test <filter> [args]`) |
| `bothy pest [args]` | `vendor/bin/pest [args]`, for Pest's own flags; `bothy pest --help` lists them |
| `bothy lint [args]` (or `pint`) | `vendor/bin/pint [args]`, which rewrites files to fix their style; `--test` only checks, `--dirty` only touches files with uncommitted changes (in a Rust app, `cargo fmt`; `--test` only checks) |
| `bothy ci` | the team's usual CI checks (below) |
| `bothy db-export [file]` | dumps the database to a file (default `<folder>-<date>-<time>.sql.gz`; never overwrites) |
| `bothy logs --tail <n> [service]` | the last lines a service logged, e.g. `bothy logs --tail 50 appserver` (read-only) |
| `bothy info` | the app's addresses and ports, which Docker picks at random (read-only) |
| `bothy ls` | lists running bothy projects (read-only) |
| `bothy volumes` | lists every bothy volume and its size, running or not (read-only) |

`bothy tinker`, `shell` (alias `ssh`), `mysql` (alias `database`) and `horizon` are
interactive or run until stopped, so they are for the developer, not for you.
The same goes for `bothy logs -f` (or `--follow`), which never ends. Give
`bothy logs` a `--tail` and a service name: without them it prints
everything every service has logged since it started.

For debugging, such as an Eloquent query or checking a `config()` value, run
tinker with `--execute` instead: `bothy artisan tinker --execute '...'`.
Always wrap the code in single quotes, with double quotes for PHP strings
inside:

```bash
bothy artisan tinker --execute 'User::where("is_admin", true)->count();'
```

Never print credentials or other secrets (API keys,
passwords, anything that comes from `.env`). A write to the database through
tinker needs the same go-ahead as `bothy mfs` (see the rules above).

`bothy test`, `testf`, `pest` and `ci` refuse to run while Laravel's config is cached
(`bootstrap/cache/config.php`): with a cached config the tests ignore their
own database settings and would wipe the developer's database. Don't clear
the cache yourself, by `config:clear`, `optimize:clear` or deleting the file:
the developer may have cached it on purpose while trying something. Stop,
tell them, and ask them to run `bothy artisan config:clear`.

`bothy ci` runs what the team's GitLab pipelines check:
`.env` and `.env.example` have the same keys, no stray `dd(` or `dump(` in
`app/`, `composer audit`, `pint --test`, and the tests against MariaDB in a
database of bothy's own (`bothy_ci`), so the developer's data is never
touched. Run it only when the developer asks; before a push is a good
moment to offer it. It is their call because its first run makes a database
and a user in their MariaDB, and its output can be very long (one
misconfiguration can fail hundreds of tests). Every check runs and a summary
comes last; it exits 1 if any failed. A test that fails here but passes under
`bothy test` (in-memory SQLite) is usually a real difference between the
two databases, and worth telling the developer about, not working round.
The env check prints key names only; never go and read `.env` to look at
the values. In a Rust app `bothy ci` runs Rust's counterparts: no stray
`dbg!(` in `src/`, `cargo audit`, `cargo fmt --check`, `cargo clippy`
with warnings failing, and `bothy test`. The same rules apply.

The database commands take the credentials from the database container's own
environment (`MARIADB_ROOT_PASSWORD`, `MARIADB_DATABASE`), so there is no
password to look up. Don't go looking in `compose.dev.yml` or `.env` for one.
(`bothy info` does print the app's database login, for the developer's GUI
client. It is a local development password.)

`bothy db-export` and `db-import` warn when the dump is inside the app folder
and `.gitignore` or `.dockerignore` doesn't ignore it. A dump there can be
committed, or copied into the next image built from the folder, and it may
hold real people's data. If you see that warning, tell the developer in your
reply, with the lines it says to add: it is easy to miss in your command
output. Don't change the ignore files yourself unless they ask.

Without a terminal (as when an agent runs it), bothy adds `-T` to `exec` by
itself. You do not need to.

npm runs on the Mac, not through bothy: run `npm` directly in the app's
folder (but see the package-manager rule above).

## Laravel for Rust apps

A Rust app (a `Cargo.toml` in the app folder) runs on the developer's Mac,
not in a container. Its `compose.dev.yml` has the database and a "signpost":
an `appserver` service that does nothing but carry the proxy's labels, which
point at the port on the Mac the app listens on. `bothy start` picks that
port (8000, or the next free one), builds the app with cargo and starts it
in the background, in a sandbox. `bothy info` shows the port and whether
anything is listening there. The app's output is in
`target/bothy/app.log`, and `bothy logs --tail 50 appserver` shows the end
of it: in a Rust app `appserver` means the app, not the signpost.
If `bothy start` warns that the app answered 500, the app is running but
its home page fails. Read the output bothy shows. On a fresh database it is
usually migrations that haven't run: `bothy artisan migrate:status` shows
them, and running them follows the rule above about migrations.

- After changing the app's Rust code, nothing changes in the running app
  until it is rebuilt. Check your work with `bothy cargo check` or `bothy
  cargo clippy`. If the developer has `bothy watch` running, it rebuilds
  and restarts the app when you save. Otherwise running the new code means
  `bothy start` again, which is the developer's call like any other start.
- `bothy artisan <command>` runs one of the app's own console commands:
  `migrate`, `migrate:status`, `route:list` and so on (`bothy artisan list`
  shows them). They are part of the app's program, so bothy builds the app
  first and the command runs your latest code. It needs the stack up, and
  it does not change the running app: that still takes `bothy start`.
- The command runs in the app's sandbox, which can write only to
  `storage/` and `database/`, so `bothy artisan make:migration <name>`
  works. Laravel for Rust has few `make:` commands so far: for one it
  lacks, bothy says "make:model is not supported by Laravel for Rust (yet)",
  and you write the file yourself.
- If bothy says the app was rebuilt but the running copy is still the old
  build, tell the developer: `bothy watch` swaps it if they have one
  running, and otherwise it takes `bothy start`.
- `bothy mfs` works too, seeding with the app's `test_data` seeder (the
  Rust form of `TestDataSeeder`); `--seeder=name` picks another. It wipes
  the database, so the rule above about not wiping it on a whim applies.
- `bothy test [args]` runs the app's tests with `cargo test`, and `bothy
  testf <filter>` only the tests whose names contain the filter. They run
  in the sandbox against a database of bothy's own (`bothy_ci`), so the
  developer's data is never touched, and they need the stack up. Don't run
  `cargo test` or `cargo run` yourself.
- `bothy composer`, `shell`, `tinker` and `pest` are for PHP apps. In a
  Rust app each stops and says what to use in its place: `bothy cargo add`
  for packages, `bothy test` for tests. `bothy lint` works in a Rust app: it runs `bothy cargo fmt`, and
  `bothy lint --test` only checks.
- `bothy mysql`, `db-import` and `db-export` work as for a PHP app.
- `bothy audit` (or `bothy cargo audit`) runs `cargo audit`, which checks
  `Cargo.lock` against the published security advisories. It needs
  cargo-audit installed; if bothy says it isn't, tell the developer the
  command it gives rather than installing it yourself.
- To set a Rust app up for bothy, start from `reference/rust/compose.dev.yml`
  beside this file and replace `{{app}}` with the folder's name. It has the
  database, redis, a mail catcher and the signpost. The S3 server sits between MINIO marker
  comments: keep it (and `minio:` under `volumes:`) only if the app stores
  files in S3, and remove the marker comments either way. Leave any
  compose file the app already has alone unless the developer says it can go.
- The app runs outside Docker, so it can't reach those services by name.
  bothy passes it `DATABASE_URL`, `REDIS_URL`, `MAIL_HOST` and `MAIL_PORT`,
  and (with the S3 server) `AWS_ENDPOINT` each time it runs it, whatever
  `.env` says. The other
  settings are the developer's to put in `.env`, and the reference file
  lists the S3 ones. Tell them which lines; don't edit `.env` yourself.
- The app can reach only the developer's Mac while it runs, unless its
  `compose.dev.yml` has the label `bothy.internet=true` on `appserver`.
  **Never add or remove that label yourself.** If the app needs an outside
  service and can't reach it, tell the developer what failed: opening the
  app to the internet is their decision, and it takes their `bothy start`
  to come into effect.
- Laravel for Rust ships no SMTP mailer. Mail reaches the mail catcher
  (`https://mail-<app>.bothy.localhost`) only if the app has an SMTP mailer
  added and `MAIL_MAILER=smtp` in `.env`. If it hasn't, say so; adding a
  dependency is the developer's decision.
  The app needs `database-mysql` among laravel-rust's features in
  `Cargo.toml`, and `middleware.trust_proxies(["*"]);` in `src/app.rs`, so
  that its links are https behind the proxy.

## The reference files

The files an app needs to run under bothy are beside this file:

- `reference/php/`: `compose.dev.yml` and the `docker/` files a PHP app's
  development image is built from. An app coming from lando is set up from
  these by the `bothy-lando-migrate` skill (`bothy install-skills --all`
  installs it), which says how to fill them in. For a PHP app that never
  used lando the same rules apply: `{{app}}` is the folder's name, each
  optional service sits between marker comments and stays only if the app
  uses it, `{{cache}}` and `{{mail}}` are the host names in the app's
  `.env.example`, and `docker/dev.Dockerfile` wants the app's PHP version.
- `reference/rust/compose.dev.yml`: the same for a Laravel for Rust app
  (see above).

Never overwrite a file the app already has without showing the developer
the difference and asking.

## Checklist: a developer's machine

Work through these when helping someone start on a bothy app:

- [ ] Docker Desktop is installed and running (`docker compose version`).
- [ ] `bothy` is on their PATH (`bothy version`).
- [ ] The app has a `compose.dev.yml`, and `bothy --dry-run start` shows the
      command it would run.
- [ ] lando's proxy is not running (`lando poweroff`). It holds ports 80 and
      443, which the shared bothy proxy needs; `bothy start` says so if they
      are taken.
- [ ] mkcert is set up: `brew install mkcert nss`, then `mkcert -install`
      (asks for their password, as it adds a local certificate authority to
      the keychain; restart Firefox afterwards). bothy makes and renews the
      `*.bothy.localhost` certificate itself, with no password needed.
- [ ] `APP_URL` in the app's `.env` is `https://<app>.bothy.localhost`, so
      links built outside a request (queued mail, artisan) are right.
- [ ] **Only loopback by default.** In `compose.dev.yml`, the app server's
      and mail catcher's ports are published on `${BOTHY_BIND:-127.0.0.1}`
      (e.g. `"${BOTHY_BIND:-127.0.0.1}::6060"`), and every other service's on
      `127.0.0.1`. The developer opens the first two to the network with
      `bothy start --lan`, and the next plain `bothy start` closes them
      again. If `bothy info` marks a port "(open to the network)" and the
      developer didn't ask for that, tell them which service and which line.
- [ ] **Deny rules for the commands agents must not run.** bothy's README
      ("Keep agents off the commands that stop stacks or wipe data") has a
      `permissions.deny` list for `~/.claude/settings.json`. Offer it to the
      developer and let them add it themselves; don't edit their settings.
- [ ] **Asset watching.** The team does not use the vite dev server. Instead
      the developer runs `bothy watch`, which runs `npm run build` once, then
      again whenever a file under `resources/` changes (`--every 5` checks
      every five seconds instead of every second), or `bothy assets` for a
      single build. Both run npm on the Mac,
      not in a container, because the Mac's `node_modules` holds Mac-only
      native binaries. Check the developer has `node` and `npm`, and see the
      package-manager rule above.
- [ ] **The Mac's node matches the app's.** Compare the major version from
      `node --version` with the `FROM node:<major>` line in the app's
      `Dockerfile` (the stage that builds the production assets). If they
      differ, tell the developer both versions: their local builds use a
      different node from the one that ships. Leave the fix to them. Don't
      compare npm versions: the image's bundled npm is often older than the
      developer's own guidance asks for.

The app is at `<app>.bothy.localhost`, and its mail catcher, where the app's
`compose.dev.yml` gives it Traefik labels, at `mail-<app>.bothy.localhost`.
`bothy info` lists every address. The certificate is a wildcard, and
wildcards only cover one level, so a name like `mail.app.bothy.localhost`
would fail with a certificate error.
