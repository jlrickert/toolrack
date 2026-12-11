# Changelog

All notable changes to this project are documented in this file.

## v0.3.0 - 2026-12-11



### ⚙️ Miscellaneous
- check formatting in the linter, and name the database image in full
- **dev:** one down task, ports from variables, a wider leak check
- **dev:** seed the stack with a relay, a rack and a shell


### ⚡ Performance
- **gateway:** store a listing's tools in one trip


### 🐛 Bug Fixes
- **gateway:** slow calls, shutdown, change notices, and message limits
- **gateway:** tell an agent when a tool's server refused the call
- **gateway:** open a credential entered while adding a connection


### 📚 Documentation
- say what exists, and cover what the pages now do
- describe the relay, and add its rules for contributors
- describe the CLI sign-in and which server the CLI uses
- describe the REST API and what a token may do
- describe the namespace addresses, planned pages and calls
- describe racks, and how an agent is given one
- describe hosted connections and the connector protocol
- describe including a connection in a rack
- describe drafts
- describe custom tools and their rules
- say which credentials run a relay
- describe the seeded stack and the development shell
- describe pinning a rack and changing it while an agent runs
- describe raises


### 🚀 Features
- **auth:** find users by name and role, a page at a time
- **ui:** a component set, the rack layout, and light and dark schemes
- **gateway:** seal stored credentials and guard outbound addresses
- **gateway:** connections, a tool catalog, and direct calls for agents
- **ui:** an overview at /, a landing page, and admin apart from use
- **gateway:** accept relays, and serve a connection through one
- **ui:** show relays and what they offer, and add a server from one
- **cli:** add toolrack relay, which offers a machine's MCP servers
- **auth:** give the CLI its own sign-in, and a server to use
- **gateway:** a namespace owns connections and calls
- **api:** offer every workflow over REST
- **ui:** put a namespace's pages under its name
- **ui:** show the calls made through a namespace
- **daemon:** let an extension add pages to an account and a namespace
- **gateway:** keep a tool's mode in a rack
- **api:** serve one rack to an agent, and manage racks over REST
- **ui:** make racks, and choose each rack's tools
- **cli:** serve the rack chosen where the harness is opened
- **cli:** keep commands for people at a terminal
- **gateway:** serve a connection from a connector service
- **api:** add a hosted connection and set it up over REST
- **ui:** add a hosted connection and set up its account
- **daemon:** let an extension say who may use a connector
- let a rack include connections with a starting mode
- let agents write drafts that a person applies
- let a rule on a call's arguments decide direct or draft
- **relay:** let an access token made to manage run a relay
- **cli:** pin a rack with toolrack use and follow it live
- **racks:** raise a draft tool so its calls run for a while
- **cli:** add toolrack raise, raises and lower


### 🚜 Refactor
- **api:** serve the agent endpoint at /api/v1/mcp
- **gateway:** one place for each rule, limit, and query
- **ui:** one file per group of pages, shared helpers and partials
- **cli:** keep the CLI's files under one directory
- **core:** put every workflow behind one core library
- **ui:** render every page from parts, whole or alone


### 🧪 Testing
- **gateway:** cover the session cache, the bridge, and the rules
- **ui:** cover the diff, the pager, notices, and the missing pages
- copy a migrated database for each test
- prove each rule through every door, and count its cost
- **gateway:** do not count what an earlier listing already marked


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

