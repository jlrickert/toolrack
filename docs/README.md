# toolrack documentation

This directory holds user-facing documentation: how to install, configure, and use toolrack.

Toolrack is early. People sign in, connect their MCP servers, choose which tools their agents may call, and agents call them directly. Drafts, shape rules, and sharing between people are not built yet.

- [Installing and updating](installing.md): Homebrew, release archives, `toolrack update`, and which versions work together.
- [Configuration](configuration.md): environment variables, the database, and health endpoints.
- [Users and sign-in](users.md): accounts, the first administrator, passwords, `toolrack login`, access tokens, and `toolrackd user`.
- [Single sign-on](oidc.md): signing in through an OpenID Connect provider such as Keycloak.
- [Connections and tools](connections.md): adding an MCP server, choosing which tools agents may call, and what happens when a tool changes.
- [Connecting an agent](agents.md): over HTTP with an access token, or with `toolrack mcp`.
- [Web interface](web-interface.md): the pages, who can open each, and color schemes.
