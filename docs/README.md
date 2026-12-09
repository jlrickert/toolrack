# toolrack documentation

This directory holds user-facing documentation: how to install, configure, and use toolrack.

Toolrack is an early scaffold. The daemon starts, connects to its database, has user accounts with sign-in, and serves a status page; the gateway itself is not built yet.

- [Installing and updating](installing.md): Homebrew, release archives, `toolrack update`, and which versions work together.
- [Configuration](configuration.md): environment variables, the database, and health endpoints.
- [Users and sign-in](users.md): accounts, the first administrator, passwords, `toolrack login`, access tokens, and `toolrackd user`.
- [Single sign-on](oidc.md): signing in through an OpenID Connect provider such as Keycloak.
- [Web interface](web-interface.md): the pages, who can open each, and color schemes.
