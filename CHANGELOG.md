# Changelog

All notable changes to this project are documented in this file.

## v0.2.0 - 2026-12-09



### ⚙️ Miscellaneous
- check that the admin pages need sign-in


### 📚 Documentation
- users, sign-in, and the first administrator
- CLI sign-in and access tokens
- single sign-on with OpenID Connect


### 🚀 Features
- **auth:** add user accounts and browser sessions
- **ui:** require sign-in for the admin pages
- **auth:** limit session age, bound hashing, and trust named proxies
- **auth:** add access tokens and browser-approved CLI sign-in
- **cli:** add login, logout, and whoami
- **ui:** manage access tokens and approve CLI sign-ins
- **auth:** accept tokens only under /api, and let administrators revoke them
- **auth:** add optional OpenID Connect sign-in
- **ui:** offer single sign-on on the sign-in page
- **auth:** end a session opened through the provider after a day


## v0.1.0 - 2026-12-09



### ⚙️ Miscellaneous
- use a golangci-lint release built for Go 1.26
- build the image and smoke-test the compose stack
- **release:** sign checksums and publish a Homebrew formula
- **release:** add the release public key


### 🐛 Bug Fixes
- **server:** answer HEAD requests and bound idle connections
- **boot:** accept warn and error log levels
- **release:** let git-cliff propose the first version


### 📚 Documentation
- installing, updating, and which versions work together


### 🚀 Features
- scaffold daemon, CLI, and development workflow
- **db:** add PostgreSQL store, migrations, and readiness
- run the full stack in containers with an optional .env
- **ui:** add a web interface with admin pages and extension pages
- **api:** describe the server and its capabilities at /api/v1/server
- **cli:** add server info, self-update, and an update notice

