# toolrack

Toolrack is a multi-user gateway for MCP servers. Agents connect to toolrack instead of to each server, and toolrack decides what each agent can do.

- **Tools depend on context.** Which tools and resources an agent sees is configured per context, not fixed per client.
- **Direct or draft.** A direct call runs immediately. A draft call is recorded into a script of tool calls that the agent can keep revising without touching live data. A person reviews the draft and applies it.
- **The shape of a call matters.** The same tool can be direct when a parameter points at a local target and draft-only when it points at production.
- **Raise when needed.** Direct access can be granted temporarily.
- **Built for teams.** Roles, policies, and groups govern access. Integration with an OpenID Connect provider such as Keycloak, and with OpenBao for secrets, is optional.

> **Status:** early scaffold. The binaries start and the daemon connects to its database. Nothing above is built yet.

## Binaries

| Binary      | What it is                                                                                        |
| ----------- | ------------------------------------------------------------------------------------------------- |
| `toolrackd` | The daemon. `toolrackd serve` runs the HTTP server; `toolrackd migrate up` prepares its database. |
| `toolrack`  | The CLI. `toolrack mcp` runs the stdio MCP server that agents connect to.                         |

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
mise run db:down      # stop the database containers
mise run image        # container image
```

Contributor and agent rules are in [AGENTS.md](AGENTS.md). User documentation is in [docs](docs/README.md).

## License

[Apache-2.0](LICENSE)
