# toolrack

Toolrack is a multi-user gateway for MCP servers. Agents connect to toolrack instead of to each server, and each person decides which tools their agents may call.

What it does today:

- **One address for every server.** You add the MCP servers you use as connections. Your agents connect to toolrack and reach the tools of all of them.
- **You choose the tools.** A rack includes the connections you pick, and each tool in it is off, direct, draft or custom. An agent sees only the tools that are direct or draft in its rack, and a direct call runs at once.
- **Drafts.** A call to a draft tool is not run. The agent writes it into a draft, a list of calls it can keep revising without touching live data. You read the draft and apply it, and only then do its calls run.
- **Rules on the shape of a call.** A tool can be custom: a rule you write on a call's arguments lets it run at once when, say, it points at a local target, and makes it a draft when it points at production.
- **Raises.** When reading every call would slow the work down, raise a draft tool: for a time you choose, at most eight hours, its calls run at once. Then it needs a draft again.
- **A changed tool is held.** When a server changes a tool you turned on, agents stop seeing it until you have read the change and accepted it.
- **Credentials stay with toolrack.** A connection's credential is stored encrypted and sent only to its server. Your agents never hold it.
- **Accounts for a team.** Each person has their own connections, which nobody else sees. People sign in with a password or through an OpenID Connect provider such as Keycloak, and programs use access tokens.

> **Status:** early. Start with [Connections and tools](docs/connections.md), [Drafts](docs/drafts.md), [Raises](docs/raises.md) and [Connecting an agent](docs/agents.md).

## Binaries

| Binary      | What it is                                                                                        |
| ----------- | ------------------------------------------------------------------------------------------------- |
| `toolrackd` | The daemon. `toolrackd serve` runs the HTTP server; `toolrackd migrate up` prepares its database. |
| `toolrack`  | The CLI. `toolrack mcp` runs the stdio MCP server that agents connect to; `toolrack relay` offers the MCP servers on your own machine. |

## Install

```sh
brew install jlrickert/formulae/toolrack
```

Or download an archive from the [releases page](https://github.com/jlrickert/toolrack/releases) and keep it current with `toolrack update`. Any `toolrack` works with any toolrack server. See [Installing and updating](docs/installing.md).

## Development

Requirements: [mise](https://mise.jdx.dev), and Podman with `podman compose` for the development database and the container image. toolrackd stores its state in PostgreSQL.

```sh
mise install          # Go and golangci-lint, at the versions CI uses
mise run build        # ./bin/toolrackd and ./bin/toolrack
mise run test         # unit tests; needs no database
mise run test:pg      # all tests, against a throwaway PostgreSQL container
mise run test:e2e     # browser tests in Chromium and Firefox (once first: mise run e2e:install)
mise run lint         # go vet and golangci-lint
mise run lint:leak    # fail on private details or key material in tracked files
mise run check        # build, lint, unit tests and the leak check; needs no database
mise run test:all     # everything CI runs: build, lint, the leak check, test:pg, then test:e2e
mise run dev          # start PostgreSQL, migrate, and run toolrackd on 127.0.0.1:8080
mise run mcptest      # a test MCP server on 127.0.0.1:9090, to add as a connection
mise run image        # container images: toolrackd, and the development image
mise run stack        # the same as dev, with toolrackd in a container too, and a relay with test servers
mise run stack:team   # start the stack over with a new database and a fixture: solo, team, public or full
mise run shell        # a shell in a container with Claude Code, given the stack's rack `dev`
mise run stack:logs   # follow the containerized toolrackd's logs
mise run down         # stop every container; the volumes are kept
```

Either way, open `http://127.0.0.1:8080` for the [web interface](docs/web-interface.md). Inside this repository mise sets `TOOLRACK_SERVER` to that address, so `./bin/toolrack` talks to your development server and not to the hosted service it uses by default. On a new database, sign in as `admin` with the password `toolrack-dev-admin`, and choose your own when asked. [Users and sign-in](docs/users.md) covers accounts.

`mise run dev` runs toolrackd on your machine with `go run`. `mise run stack` builds the container image and runs the migrations and toolrackd in containers next to PostgreSQL. Both use the same development database and the same port, so run one at a time.

To try a change to the [cli-toolkit](https://github.com/jlrickert/cli-toolkit) library together with toolrack, run `mise run work ../cli-toolkit` with the path of your checkout. It adds the checkout to a `go.work`, which builds and tests on your machine follow, and `mise run image` reads the same file and builds the images against the checkout too. `go.work` is git-ignored; remove it to build the version pinned in `go.mod` again.

To try the gateway, start `mise run dev` and `mise run mcptest`, then add `http://127.0.0.1:9090/mcp` under **Connections**. Its `change` tool rewrites the description of its `echo` tool, which shows what happens when a server changes a tool. `mise run dev` allows connections to this machine; a real deployment does not.

To try [the relay](docs/relay.md), list the same test server in its file as a program, `command: go` with `args: [run, ./internal/gateway/mcptest/cmd/mcptest, -stdio]` and `cwd` set to this directory, then run `toolrack login` and `toolrack relay`.

`mise run stack` also gives you something to try without setting anything up. It runs a relay named `dev` that offers three copies of the test server, adds them as the connections `notes`, `tickets` and `deploy`, and makes a rack named `dev` that holds every mode: `notes` is direct, `tickets` is draft, and in `deploy` the tools `echo` and `release` are custom (`echo` is direct only when `text` is `devel`) and `hang` is off. All of it belongs to the first administrator; set `TOOLRACK_DEV_USER` in `.env` to give it to someone else who has signed in. Running it again leaves what you have changed alone.

For more to try, `mise run stack:team`, `stack:public` and `stack:full` start the stack over with a new database and seed a fixture: made-up people who sign in with the password `toolrack-dev-fixture`, with connections of their own, a shared namespace with members, a group and policies, and connections they published and added. `mise run stack` then keeps seeding the same one. [Fixtures](docs/configuration.md#fixtures) says what each holds.

`mise run shell` then opens a shell in a container that is signed in to that stack as you, with an access token that may manage. `toolrack racks` lists your racks, `toolrack use dev` gives agents started there the rack `dev`, and `toolrack raise` lets a draft tool run at once for a while. Run `claude` there: the first time you sign Claude Code in and approve the `toolrack` MCP server, and both are kept for the next shell. The harness reaches toolrack through MCP only: its settings in the image deny it the `toolrack` command and the files the sign-in is kept in, so the agent writes drafts and you apply them. To try a server of your own, add it to [dev/relay.yaml](dev/relay.yaml) and run `mise run stack` again.

Everything works without configuration. To change a port, the database password, or a `TOOLRACK_*` setting, copy [.env.example](.env.example) to `.env`. Compose and mise both read it, and it is git-ignored.

Contributor and agent rules are in [AGENTS.md](AGENTS.md). User documentation is in [docs](docs/README.md).

## License

[Apache-2.0](LICENSE)
