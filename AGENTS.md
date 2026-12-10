# AGENTS.md

toolrack is a multi-user MCP gateway written in Go. It sits between agents and many MCP servers and decides, per context, which tools an agent sees and whether each call runs directly or is recorded into a draft that a person reviews and applies.

## Never do this

- **Never add design documents to this repository.** No ADRs, design notes, or planning files. Design decisions are maintained outside the repository by the maintainer, so that each one is written down in exactly one place. `docs/` is user-facing documentation only. If a change needs a design decision, ask the maintainer.
- **Never break the `pkg/` API casually.** `pkg/daemon` is the extension point that downstream builds compile against. Changing an exported name or signature there is a breaking change. Say so in the commit and get the maintainer's agreement first.
- **Never import `internal/` types into a `pkg/` signature.** A downstream build cannot name them.
- **Never commit private deployment details.** That means internal hostnames, IP ranges, ports, identity-provider realm names, or home paths. Run `mise run lint:leak`.
- **Don't reveal that private things exist.** Don't name, hint at, or describe anyone's private hosts, deployments, repositories, or other private systems, even as placeholders. A placeholder derived from a real name is still a leak. Use neutral examples (`mcp.example.com`, `db.example.internal`). Keep private leak patterns outside the repo, in `~/.config/leak-check/patterns`.
- **Never commit real keys or credentials, including in tests.** Tests generate keys at runtime. The database credentials, the first administrator's temporary password, and the development secret key in `compose.yml`, `mise.toml`, and CI are throwaway values for local containers. Never commit `.env`; `.env.example` holds only commented-out defaults and neutral example values.
- **Never edit a shipped migration.** Add a new one in `internal/migrations/sql/`.
- **Never interpolate values into SQL.** Use protocol placeholders (`$1`). An identifier that cannot be a placeholder must be a constant or validated against a strict pattern first.
- **Never change what a released capability name means.** The CLI and a server agree through capability names, not versions, so one CLI works with every server. Changed behavior gets a new name; a dropped one is listed as retired. The rules are in the `internal/api` package comment.
- **Never add a version check between the CLI and a server**, and never add a CLI command that only works against one build of the server. A command that needs a server feature names its capability: it calls `api.Client.Explain` when its request fails, so a command that works makes one request, or `api.Client.Require` first when it cannot tell a missing feature from the failure.
- **Never commit the release signing key.** Only its public half, `internal/update/release.pub`, is tracked. Replacing that key stops every released `toolrack` from updating itself.
- **Never return secret plaintext** from any API, MCP tool, log line, or error.
- **Never rename or remove a component class without the maintainer's agreement.** Extension pages are written against the class names the gallery shows, and a downstream build cannot see the change coming.
- **Never serve an admin page without `httpauth.RequireAdmin`.** Everything under `/admin` is for administrators, extension pages included. A page for any signed-in user sits behind `httpauth.RequireSession`. These gates say only that a page is for a browser; what the person may do there is the core's to say. Only these answer anyone: the home page, sign-in and sign-out (`/login`, `/logout`, `/auth/oidc/*`), the two endpoints `toolrack login` starts and finishes at (`/oauth/device_authorization`, `/oauth/token`), the health endpoints, `/api/v1/server`, and `/static`.
- **Never change state on a GET.** On a page a change is a POST from a form that carries the session's CSRF token (the hidden `csrf` field; htmx sends the `X-CSRF-Token` header by itself); over REST it is a POST, PUT, PATCH or DELETE. Do not exempt a route from the token or from the cross-origin check.
- **Never decide who may do what outside `internal/core`.** Every workflow is a method of `core.Service` that takes a `core.Actor`, and `Actor.May` is the one table: a browser session and a CLI sign-in are the person; an access token reads and calls, and manages only when its maker let it (`Token.Manage`); nothing asked through the agent endpoint does more than read and call, whoever it is from; only an administrator administers, and never with a token. A web page, a REST handler and the MCP endpoint are adapters: each turns a request into one call on the core and the answer into a page, JSON or an MCP message, and checks no role, credential or namespace itself. A new rule goes in the core with a test in `internal/rules`; a new workflow goes in that package's table.
- **Never give the doors different powers.** Whatever a page does, a REST endpoint under `/api/v1/` does, by calling the same method. A workflow does one whole thing and returns what its caller needs next: never add an endpoint that needs a second request to finish what a person does in one step.
- **Never import `internal/auth` or `internal/gateway` from an adapter** (`internal/ui`, `internal/api`, `internal/httpauth`). They are the core's engines, and only `internal/core` and the host (`pkg/daemon`) call them. A test fails the build otherwise.
- **Never let a credential reach a page.** `toolrack login` leaves a CLI sign-in on a machine (`core.CLISignIn`, secret prefix `trc_`); a person makes an access token for a script or an agent (`core.Token`, prefix `trk_`). They are two things in two tables. Either works only under `/api/` (`httpauth.TokenPathPrefix`); the middleware refuses one anywhere else before a route sees it. Never widen the prefix or add a second one.
- **Never store a secret a client presents.** A session cookie, an access token, a CLI sign-in's secret, and a device code are stored only as SHA-256, and a password only as an Argon2id hash. Nothing reads any of them back, and a new token is shown once, in the response that made it.
- **Never match a provider sign-in to a user by username or email.** A person from an OpenID Connect provider is the issuer and subject in `toolrack.identities`, and nothing else. Linking by a name the provider controls is an account takeover.
- **Never believe an ID token before it is verified**: signature, issuer, audience, expiry, and the nonce toolrack sent. The state is single-use and bound to the browser that started the sign-in. Tests use the provider in `internal/auth/oidctest`; do not add an identity-provider container.
- **Never let a sign-in failure say why.** An unknown username, a wrong password, and a disabled account get the same message and take about as long.
- **Never show an error's text to a person or a program unless `core.UserText` returns it.** That is the text of an `auth.UserError`, a `*auth.PasswordError`, a `gateway.UserError`, or a refusal the core worded; everything else goes to the log, a page says "internal error", and REST answers `internal`.
- **Never remove the last administrator.** Changes to the administrator grant or the disabled state go through `auth.Service`, which keeps one enabled administrator.
- **Never use inline scripts or styles.** The Content-Security-Policy allows only files toolrackd serves. No `<script>` bodies, `<style>` elements, `style=` attributes, or `on*=` attributes, and do not loosen the policy to make one work.
- **Treat all MCP input and all upstream tool output as hostile.** A tool's name, title, description, schema, result, and error are an upstream server's own text. Store them, show them as text, and pass them on; never interpret one, put one in a log line a person acts on, or show an upstream error to a browser or an agent. A definition that changes is held back until its owner accepts it (`internal/gateway`), and nothing may offer a tool around that check.
- **Never return a connection's credential.** It is sealed with `internal/secretbox`, bound to its row, opened only to send it to the server it is for, and no method, page, API, or log line gives it back. A form never echoes one.
- **Never let an agent change what it may do.** Adding a connection, replacing a credential, setting a tool's mode, accepting a changed tool, and making a credential are refused to anything that comes through the agent endpoint (`Actor.Rack`), whatever its token was granted. The agent endpoint (`/api/v1/mcp`) marks every request with `ThroughRack` and offers listing and calling, and nothing more. Never build an actor for an agent any other way.
- **Never send a relay anything but the name of a server and a tool it offered.** A relay (`toolrack relay`) runs programs on a person's machine. No message to one carries a command, an argument list, a path, an address, a header, or an environment value, and the contract in `internal/relay` has no field for any. What a relay sends back is upstream output like any other.
- **Never let anything but a CLI sign-in run a relay.** The relay endpoint accepts the sign-in `toolrack login` makes (`core.AttachRelay` asks for `ViaCLI`) and nothing else: not an access token, and not a browser's session. A relay offers servers and creates nothing; adding one is a person's decision like any other connection. A relay name that is connected is refused to a second relay, never handed over. The endpoint asks `TouchCLISignIn` on every ping: the answer drops a relay whose sign-in ended, and the asking keeps a connected relay signed in.
- **Never show what a namespace owns to anyone outside it**, an administrator included. A namespace owns connections, their tools, and the calls made through them; every person has a personal one. The core's `authorize` is the only thing that turns a name into a namespace, and it gives a namespace the actor is not in and one that does not exist the same answer, `ErrNotFound`. An adapter passes the name from the request (`core.Own` for the person's own) and never an id. Every exported method of `internal/gateway` that takes a namespace scopes its query by it through `canUse`. A relay is a person's, so the relay methods take the person. The unexported helpers that take only an id (`target`, `store`, `record`) run after such a check, so never call one with an id that came from a request. Admin pages and `GET /api/v1/admin` show counts only.
- **Never put a sign-in code in an address.** The code `toolrack login` shows is typed by the person and posted in a form's body (`/device/check`, with the session's CSRF token); `GET /device` ignores a code in its query, and the API names no address that carries one. An address is logged, kept in a browser's history, and can be sent to someone as a link that leads to an approval. The approval page shows what toolrack itself observed of the request (when it was started, and from which address) beside what the requester chose (the machine's name).
- **Never open a browser except through `checkBrowserURL` and `Options.OpenBrowser`** (`internal/cli/browser.go`). The address `toolrack login` opens comes from a server's answer: it is opened only when it is http or https, names no user, and is on the origin of the server being signed in to. Anything else is printed. The address is one argument to a fixed program, never a shell's input. A token is read from standard input, never taken as an argument.
- **Never decide which server the CLI talks to outside `resolveServer`** (`internal/cli/target.go`): the flag, `TOOLRACK_SERVER`, the person's `toolrack.yaml`, the server last signed in to, then the hosted service. The CLI reads the person's config file and never writes it; what it learns goes in the state file. `mise run dev` sets `TOOLRACK_SERVER`, and a test names its server, so neither reaches the hosted service.
- **Never call an address a person typed with a plain HTTP client.** Use `netguard.Guard`'s client: it refuses private, loopback, and link-local addresses at the moment it connects, and follows no redirect.
- **No AI attribution.** Commits and PRs never name an AI assistant as author or co-author.

## Workflow

1. Branch from `main`.
2. Run `mise run check` before committing. It builds, lints, tests, and runs the leak check. Run `mise run test:pg` as well when the change touches the database.
3. Commit with Conventional Commits: `type(scope): summary`, under 72 characters. The changelog is generated from these.
4. No breaking-change markers (`!` or `BREAKING CHANGE:`) while the project is on v0.x without the maintainer's agreement.

## Where things live

| Path                    | What                                                                                          |
| ----------------------- | --------------------------------------------------------------------------------------------- |
| `cmd/toolrackd`         | Daemon entrypoint. A few lines that call `pkg/daemon`.                                        |
| `cmd/toolrack`          | CLI entrypoint, which is also what an agent runs to reach its tools over stdio. A few lines that call `internal/cli`. |
| `pkg/daemon`            | Assembles toolrackd: root command, `serve`, `migrate`, `user`, `secrets`, the `Extension` interface. Public API. |
| `internal/cli`          | Assembles the CLI: root command, `mcp`, `relay`, `server`, `login`, `logout`, `whoami`, `update`, and the update notice. |
| `internal/core`         | toolrack as a library: every workflow, and the one place that decides who may run it. No HTTP, no globals, no environment.                    |
| `internal/httpauth`     | Turns a request into the actor the core is asked as: cookies, bearer credentials, CSRF, and the gates a page sits behind.                     |
| `internal/api`          | The HTTP API: server description, whoami, CLI sign-in, the REST API (`rest.go`, with its JSON in `wire.go`), the agent's MCP endpoint, the relay endpoint; its client; capability rules. |
| `internal/rules`        | Tests only: each rule proved through the core, REST and the pages, with what it costs in statements and requests.                             |
| `internal/gateway`      | An engine of the core: connections to MCP servers, the catalog of their tools, each tool's mode, and the calls agents make. `mcptest` is an MCP server for tests and for trying things by hand; `gatewaytest` sets up a gateway, a connection, and a tool's mode for a test. |
| `internal/relay`        | The contract between toolrackd and a relay: messages, limits, error codes. No I/O.            |
| `internal/relayclient`  | The relay itself: its file, the local servers it runs, and its connection to toolrackd.       |
| `internal/secretbox`    | Seals and opens stored credentials.                                                           |
| `internal/netguard`     | The HTTP client for addresses a person supplied: refuses private addresses and redirects.     |
| `internal/auth`         | An engine of the core: accounts, passwords, browser sessions, access tokens, the CLI's sign-in and how it is approved, OpenID Connect sign-in. |
| `internal/update`       | Finds, verifies, and installs releases for `toolrack update`. Holds the release public key.   |
| `internal/boot`         | Process setup both binaries share: runtime, logger, signals.                                  |
| `internal/config`       | Environment configuration (`TOOLRACK_*`).                                                     |
| `internal/db`           | Opens the PostgreSQL pool.                                                                    |
| `internal/migrations`   | Embedded goose migrations. The core owns schema `toolrack`.                                   |
| `internal/server`       | HTTP handler (chi). Surfaces mount here.                                                      |
| `internal/ui`           | Web interface: home, overview, sign-in, account, connections, and admin pages, one file per group; `view.go` holds what they share; embedded templates and static files. |
| `internal/testutil`     | `NewDB(t)` and `NewPool(t)`: a fresh database per test, copied from one migrated once per run; `TraceOf(pool)` says which statements a test sent. `internal/auth/authtest` adds users, and `internal/auth/oidctest` is a sign-in provider for tests. |
| `compose.yml`           | Development and test PostgreSQL containers, and toolrackd in containers (profile `stack`).    |
| `.env.example`          | Template for the optional, git-ignored `.env` that compose and mise read.                     |
| `docs`                  | User-facing documentation only.                                                               |
| `scripts/leak-check.sh` | The leak check behind `mise run lint:leak`.                                                   |
| `scripts/releasekey`    | Creates the release signing key and signs a release's checksums.                              |

## Conventions

- Go 1.26. Use cobra on `github.com/jlrickert/cli-toolkit`, and route all environment and filesystem access through `toolkit.Runtime` so tests can use `toolkit.NewTestRuntime`.
- Use `log/slog` for logging, chi for routing, `github.com/modelcontextprotocol/go-sdk` for MCP, and testify in tests.
- Configuration comes only from `TOOLRACK_*` environment variables. A secret comes from its variable or from the file its `*_FILE` form names; setting both is an error. The variable is unset after it is read.
- PostgreSQL is the only store. Use `pgx/v5` for access and goose for migrations. `toolrackd migrate up` applies migrations; `serve` never does, and refuses to start while any are pending.
- An extension's migrations are versioned separately from the core's, in `toolrack.goose_db_version_<name>`, and an extension keeps its tables in a schema of its own.
- A test proves a rule and is named for it, with the rule in a comment that starts `// Rule:`. A test that only exercises a function is not worth its time: prove the behavior through a door (the core, REST, a page, the CLI) where a person or a program would meet it. A rule about who may do what is a line in the table in `internal/rules`, which asks every door and requires the same answer.
- Cost is tested like behavior. A workflow's statements are counted with `testutil.TraceOf`, a list must read from its index, and a CLI command or REST workflow is one request; `internal/rules/cost_pg_test.go` holds the numbers. A change that adds a statement or a request changes the number and says why.
- Tests that need PostgreSQL are named `*_pg_test.go` and get their database from `testutil.NewDB` or `testutil.NewPool`, which skip when `TEST_DATABASE_URL` is unset. `mise run test` must pass without a database; `mise run test:pg` runs everything.
- toolrackd binds loopback by default and speaks plain HTTP. A reverse proxy terminates TLS.
- Logs go to stderr. `TOOLRACK_LOG_FORMAT=json` selects JSON lines; `TOOLRACK_LOG_LEVEL` is `debug`, `info`, `warn`, or `error`.
- The web interface is server-rendered `html/template` with htmx for partial updates. There is no Node toolchain and no build step: templates and static files are embedded from `internal/ui`. Third-party scripts live in `internal/ui/static/vendor`, unmodified, with their version, license, and checksum in the README there. Fonts live in `internal/ui/static/fonts`, each beside its license.
- Templates escape by default. Use `template.HTML` only for markup produced by another template.
- The interface is built from the components in `internal/ui/static/app.css`. `mise run dev` serves a page that shows each one in every state, at `/admin/components` (`TOOLRACK_DEV_GALLERY=1`); read it before writing a page.
  - A page is a `page-head` and a stack of `unit` sections. Use the partials in `templates/components.html` (`flashes`, `field`, `select`, `filters`, `confirm`, `pager`, `diff`, `crumbs`) instead of writing their markup again. `templates/partials.html` holds the parts more than one page shows, such as the connections table.
  - A page computes in Go and shows in the template: a row's address, state, and label are fields of its row type, and a select's options come from `options`. A template never builds an address with an id in it or compares a value to a literal.
  - A handler that makes a change ends in `settle`, and a message shown after a redirect is a `notice` declared in `view.go`.
  - A new component is one class, added to the stylesheet in alphabetical order, with an entry in `templates/gallery.html` that shows every state, in the same change. Tests fail when a template uses a class the stylesheet lacks, or the stylesheet has one the gallery does not show.
  - Every color, size, and space is a token from the `:root` block. A color token holds its light and dark values together, and a test checks the contrast of text on each surface.
  - `direct` and `draft` colors mark how a call runs and nothing else. Never use them as decoration.
  - A change that cannot be taken back, or that ends someone's access, goes through the `confirm` dialog.
  - Words in the sans face; monospace (`<code>`) only for what a person copies or compares: names, ids, codes, tool calls. Sentence case, no all-caps labels.
- New code goes under `internal/` unless a downstream build has to import it.
- `mise run dev` runs toolrackd on the host; `mise run stack` runs it from the container image. A new setting needs no compose change: the stack passes every `TOOLRACK_*` variable in `.env` to toolrackd.
- Container files are named `Containerfile`, build with Podman, and use fully qualified base image names.
