# toolrack documentation

This directory holds user-facing documentation: how to install, configure, and use toolrack.

Toolrack is early. People sign in, connect their MCP servers, including ones on their own machine, choose which tools their agents may call, and agents call them directly or write drafts for a person to apply. A rule on a call's arguments can decide which of the two a call gets. A draft tool can be raised, so that for a while its calls run at once.

- [Installing and updating](installing.md): Homebrew, release archives, `toolrack update`, and which versions work together.
- [Configuration](configuration.md): environment variables, the database, and health endpoints.
- [Users and sign-in](users.md): accounts, the first administrator, passwords, `toolrack login` and how long it lasts, access tokens, and `toolrackd user`.
- [Single sign-on](oidc.md): signing in through an OpenID Connect provider such as Keycloak.
- [Connections and tools](connections.md): adding an MCP server, choosing which tools agents may call, rules on a call's arguments, what happens when a tool changes, and publishing a connection for others to use.
- [Drafts](drafts.md): calls an agent writes down for you to read and apply, and how you review one.
- [Raises](raises.md): letting a draft tool's calls run at once for a while.
- [Relays](relay.md): `toolrack relay`, which offers the MCP servers on your own machine, and the Relays page, which lists it beside your projects.
- [A project's own servers](projects.md): MCP servers listed in a project's `.toolrack.yaml` or its `.mcp.json`, forwarded to agents working there.
- [Hosted connections](hosted.md): connections you sign in to on a page, and the hosted services behind them: running one, and the protocol for writing one.
- [Connecting an agent](agents.md): over HTTP with an access token, or with `toolrack mcp`.
- [The REST API](api.md): everything the pages do, for a program: namespaces, connections, tools, calls, your account, and users.
- [Web interface](web-interface.md): the pages, who can open each, and color schemes.
