# toolrack

Toolrack is a multi-user gateway for MCP servers. Agents connect to toolrack instead of to each server, and toolrack decides what each agent can do.

- **Tools depend on context.** Which tools and resources an agent sees is configured per context, not fixed per client.
- **Direct or draft.** A direct call runs immediately. A draft call is recorded into a script of tool calls that the agent can keep revising without touching live data. A person reviews the draft and applies it.
- **The shape of a call matters.** The same tool can be direct when a parameter points at a local target and draft-only when it points at production.
- **Raise when needed.** Direct access can be granted temporarily.
- **Built for teams.** Roles, policies, and groups govern access. Integration with an OpenID Connect provider such as Keycloak, and with OpenBao for secrets, is optional.

> **Status:** early. What works today: accounts and sign-in, connecting your own MCP servers, choosing which tools your agents see, and direct calls. See [Connections and tools](docs/connections.md) and [Connecting an agent](docs/agents.md). Drafts, shape rules, raises, and policies are not built yet.

## Binaries

| Binary      | What it is                                                                                        |
| ----------- | ------------------------------------------------------------------------------------------------- |
| `toolrackd` | The daemon. `toolrackd serve` runs the HTTP server; `toolrackd migrate up` prepares its database. |
| `toolrack`  | The CLI. `toolrack mcp` runs the stdio MCP server that agents connect to.                         |

## Install

```sh
brew install jlrickert/formulae/toolrack
```

Or download an archive from the [releases page](https://github.com/jlrickert/toolrack/releases) and keep it current with `toolrack update`. Any `toolrack` works with any toolrack server. See [Installing and updating](docs/installing.md).

## Development

Requirements: [mise](https://mise.jdx.dev), and Podman with `podman compose` for the development database and the container image. toolrackd stores its state in PostgreSQL.

```sh
mise install          # Go and golangci-lint at pinned versions
mise run build        # ./bin/toolrackd and ./bin/toolrack
mise run test         # unit tests; needs no database
mise run test:pg      # all tests, against a throwaway PostgreSQL container
mise run lint         # go vet and golangci-lint
mise run lint:leak    # fail on private details or key material in tracked files
mise run check        # all of the above
mise run dev          # start PostgreSQL, migrate, and run toolrackd on 127.0.0.1:8080
mise run mcptest      # a test MCP server on 127.0.0.1:9090, to add as a connection
mise run image        # container image
mise run stack        # the same as dev, with toolrackd in a container too
mise run stack:logs   # follow the containerized toolrackd's logs
mise run stack:down   # stop every container; the database volume is kept
```

Either way, open `http://127.0.0.1:8080` for the [web interface](docs/web-interface.md). On a new database, sign in as `admin` with the password `toolrack-dev-admin`, and choose your own when asked. [Users and sign-in](docs/users.md) covers accounts.

`mise run dev` runs toolrackd on your machine with `go run`. `mise run stack` builds the container image and runs the migrations and toolrackd in containers next to PostgreSQL. Both use the same development database and the same port, so run one at a time.

To try the gateway, start `mise run dev` and `mise run mcptest`, then add `http://127.0.0.1:9090/mcp` under **Connections**. Its `change` tool rewrites the description of its `echo` tool, which shows what happens when a server changes a tool. `mise run dev` allows connections to this machine; a real deployment does not.

Everything works without configuration. To change a port, the database password, or a `TOOLRACK_*` setting, copy [.env.example](.env.example) to `.env`. Compose and mise both read it, and it is git-ignored.

Contributor and agent rules are in [AGENTS.md](AGENTS.md). User documentation is in [docs](docs/README.md).

## License

[Apache-2.0](LICENSE)
