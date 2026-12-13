# Configuration

`toolrackd` is configured only through environment variables.

| Variable                        | Default          | Meaning                                                               |
| ------------------------------- | ---------------- | --------------------------------------------------------------------- |
| `TOOLRACK_DATABASE_URL`         | none, required   | PostgreSQL connection the daemon serves from.                         |
| `TOOLRACK_MIGRATE_DATABASE_URL` | the database URL | PostgreSQL connection used only by `toolrackd migrate`.               |
| `TOOLRACK_LISTEN`               | `127.0.0.1:8080` | Address the HTTP server binds. `toolrackd serve --addr` overrides it. |
| `TOOLRACK_BASE_URL`             | none             | Public address, such as `https://mcp.example.com`. See [Users](users.md#behind-a-reverse-proxy). |
| `TOOLRACK_TRUSTED_PROXIES`      | none             | Addresses or ranges of the reverse proxies in front of toolrackd, separated by commas, such as `198.51.100.0/24`. See [Users](users.md#behind-a-reverse-proxy). |
| `TOOLRACK_BOOTSTRAP_ADMIN_USER` | none             | Username of the first administrator. Used only while no user exists.  |
| `TOOLRACK_BOOTSTRAP_ADMIN_PASSWORD` | none         | Temporary password of the first administrator. Also has a `_FILE` form. |
| `TOOLRACK_SECRET_KEY`           | none             | The key that seals stored credentials: 32 random bytes in base64. Also has a `_FILE` form. See [below](#the-key-for-stored-credentials). |
| `TOOLRACK_SECRET_KEY_OLD`       | none             | The key in use before, while it is being replaced. Also has a `_FILE` form. |
| `TOOLRACK_UPSTREAM_ALLOW`       | none             | Private addresses or ranges a connection may reach, separated by commas. See [below](#private-addresses). |
| `TOOLRACK_CONNECTOR_NAME_URL`   | none             | The address of a hosted service, the program behind a hosted connection. `NAME` names the service. See [Hosted connections](hosted.md#running-a-hosted-service). |
| `TOOLRACK_CONNECTOR_NAME_SECRET` | none            | The secret toolrackd presents to that service. Also has a `_FILE` form. |
| `TOOLRACK_DEV_GALLERY`          | off              | Set to `1` to serve the page of interface components at `/admin/components`. For people working on the interface. |
| `TOOLRACK_LOG_FORMAT`           | text             | Set to `json` for JSON log lines.                                     |
| `TOOLRACK_LOG_LEVEL`            | info             | Least severe level to log: `debug`, `info`, `warn`, or `error`.       |

`toolrackd` speaks plain HTTP. Put a reverse proxy in front of it to terminate TLS, and set `TOOLRACK_BASE_URL` to the address the proxy serves.

The `TOOLRACK_OIDC_*` settings turn on sign-in through an OpenID Connect provider. They are listed in [Single sign-on](oidc.md).

The two bootstrap settings create the first account on a new install. [Users and sign-in](users.md#the-first-administrator) explains them.

The `toolrack` command-line tool reads these:

| Variable                   | Default                 | Meaning                                                                       |
| -------------------------- | ----------------------- | ----------------------------------------------------------------------------- |
| `TOOLRACK_SERVER`          | see [Which server](users.md#which-server) | Address of the server `toolrack` talks to. `--server` overrides it. |
| `TOOLRACK_RACK`            | see [Choosing the rack](agents.md#choosing-the-rack) | The rack `toolrack mcp` gives an agent. `--rack` overrides it. |
| `TOOLRACK_TOKEN`           | the saved sign-in       | An access token to use in place of `toolrack login`. See [Access tokens](users.md#access-tokens). |
| `TOOLRACK_NO_UPDATE_CHECK` | unset                   | Set to anything to stop `toolrack` from mentioning newer releases.            |
| `TOOLRACK_RELEASES_URL`    | the releases page       | A mirror for `toolrack update`. See [Installing and updating](installing.md). |

## The key for stored credentials

People store credentials for the MCP servers they [connect](connections.md). toolrackd encrypts each one with the key in `TOOLRACK_SECRET_KEY` before it reaches the database. Without the key, toolrackd runs, and a connection cannot have a credential.

Make a key:

```sh
openssl rand -base64 32
```

Keep it out of the database's backups and somewhere you will not lose it. Without the key, the stored credentials cannot be read, and each person has to enter theirs again.

Like the database URL, the key can come from a file: set `TOOLRACK_SECRET_KEY_FILE` to its path.

To replace the key:

1. Set `TOOLRACK_SECRET_KEY_OLD` to the key in use, and `TOOLRACK_SECRET_KEY` to a new one.
2. Restart `toolrackd`. It reads credentials sealed with either key.
3. Run `toolrackd secrets rotate` with the same settings. It seals every credential again with the new key and prints how many. A credential that neither key opens is left as it is and counted on a second line; its owner has to [enter it again](connections.md#replacing-a-credential).
4. Remove `TOOLRACK_SECRET_KEY_OLD` and restart.

## Private addresses

A connection is an address that someone typed in, and toolrackd is the one that calls it. So toolrackd refuses addresses that are private, loopback, or link-local, checks the address a name resolves to at the moment it connects, and does not follow redirects.

To let connections reach an MCP server on your own network, list its address or range in `TOOLRACK_UPSTREAM_ALLOW`:

```
TOOLRACK_UPSTREAM_ALLOW=198.51.100.20,2001:db8:1::/64
```

The list applies to everyone who can sign in, so allow single servers, not whole networks.

A person who wants a server on their own machine needs nothing allowed here: [the relay](relay.md) connects out from that machine.

## Database

`toolrackd` stores its state in PostgreSQL and does not start without it.

A connection URL looks like this:

```
postgres://toolrack:PASSWORD@db.example.internal:5432/toolrack?sslmode=verify-full
```

### Keeping the URL out of the environment

The URL contains a password. Each database variable has a `_FILE` form that names a file holding the URL, which suits container secrets:

```sh
TOOLRACK_DATABASE_URL_FILE=/run/secrets/toolrack-database-url
```

Set one form or the other. Setting both is an error. `toolrackd` removes these variables from its own environment after reading them and never prints the URL.

### Migrations

The schema is created and updated by an explicit command:

```sh
toolrackd migrate up        # apply every pending migration
toolrackd migrate status    # show the applied version and the pending count
```

Run `toolrackd migrate up` before the first start and after every upgrade. `toolrackd serve` never changes the schema. If migrations are pending it exits and tells you to run `migrate up`.

With the container image, run the same command in place of the default one:

```sh
podman run --rm --env TOOLRACK_DATABASE_URL_FILE=... IMAGE migrate up
```

### Using two database roles

`toolrackd serve` only reads and writes rows. `toolrackd migrate` creates and alters tables. You can give them different PostgreSQL roles, so that the long-running daemon cannot change the schema:

- `TOOLRACK_MIGRATE_DATABASE_URL` connects as a role that owns the `toolrack` schema. Only `migrate` uses it.
- `TOOLRACK_DATABASE_URL` connects as a role that has been granted access to the tables in that schema.

This is optional. When `TOOLRACK_MIGRATE_DATABASE_URL` is unset, `migrate` uses `TOOLRACK_DATABASE_URL`, and one role does both jobs. Granting the runtime role its privileges is up to you; `toolrackd` does not manage roles.

## Running with compose

The repository's `compose.yml` runs a complete local instance in containers: PostgreSQL, a one-off `toolrackd migrate up`, and then `toolrackd serve`. Beside it runs a [relay](relay.md) that offers three test MCP servers, so there is something to call.

```sh
mise run stack         # build the images and start everything
mise run stack:team    # start over with a new database, seeded with a fixture
mise run shell         # a shell signed in to the stack as you, with an agent harness
mise run stack:logs    # follow toolrackd's logs
mise run down          # stop the containers; the volumes are kept
```

toolrackd then answers on `http://127.0.0.1:8080`. On a new database, sign in as `admin` with the password `toolrack-dev-admin`; you are asked to choose your own straight away. `mise run dev` uses the same pair.

This setup is meant for trying toolrack out and for development. Its default database password and first administrator password are fixed development values.

### What the stack sets up for you

| Thing | What it is |
| --- | --- |
| The relay `dev` | Runs in its own container and offers the servers listed in `dev/relay.yaml`: three copies of a test server with the tools `echo`, `fail`, `hang`, `change` and `release`. |
| The connections `notes`, `tickets`, `deploy` | One for each of those servers. |
| The [rack](connections.md#racks) `dev` | Includes all three. `notes` starts direct and `tickets` starts draft. `deploy` starts draft, with `echo` set to custom under the rule `args.text == "devel"`, `release` set to custom under a long rule that reads several of its arguments, and `hang` turned off. |
| An access token named `dev shell` | What `mise run shell` signs in with. It may manage, so the shell does what you do: `toolrack racks`, `toolrack use dev`, `toolrack raise`. The harness in the shell is set up to reach toolrack through MCP only. |

These belong to one person: the first administrator, unless `TOOLRACK_DEV_USER` in `.env` names someone else. That person must already exist, so someone who signs in through a provider signs in once first. Sign in to the web interface as that person to see the rack and to apply the [drafts](drafts.md) an agent in the shell writes.

Starting the stack again adds only what is missing. A mode you changed, or a connection you took out of the rack and put back, stays as you left it.

The relay runs on an access token that may manage, named `dev relay` on that person's account page. The stack makes it with a small program that writes to the database directly, which is part of the development image only: toolrackd itself makes a token only for the person who asks. Revoke the token to stop the relay; starting the stack again makes a new one.

### Fixtures

A fixture is something more to try: made-up people, with what they have and what they share. The stack seeds one beside the rack above.

| Fixture | What it holds |
| --- | --- |
| `solo` | Nothing more: the rack above, for you alone. A new stack starts with it. |
| `team` | The people `pat`, `sam` and `lee`. A [shared namespace](#shared-namespaces) `team`, owned by you: `pat` is an administrator and the other two are members; the group `reviewers` is `sam` and `lee`; it has the connections `files` and `tickets`; its rack `default` is given to all members, `review` to the group `reviewers`, and `ops` to `lee` alone. Each person has a connection of their own: `pat` a `calendar`, `sam` `notes` and `lee` `tickets`. Anybody may make a shared namespace. |
| `public` | The people `pat`, `sam` and `kim`. Publishing is turned on, and three connections are [published](connections.md#published-connections): `pat`'s `calendar`, `kim`'s `files`, and your relay's `tickets`. `sam` added `pat`'s calendar as `pats-calendar`, and you added `kim`'s files as `kims-files`. |
| `full` | `team` and `public` together, and `team` also added `kim`'s files. |

The made-up people sign in with the password `toolrack-dev-fixture`. Their connections reach a test server in a container of its own, `fixtures`, which offers four made-up servers with tools like a real server's: `notes`, `tickets`, `calendar` and `files`. Their tools answer with their arguments and do nothing. `calendar` wants a bearer token, so `pat`'s connection to it has a credential. The stack lists that container's address in `TOOLRACK_UPSTREAM_ALLOW`, beside anything `.env` lists there.

`mise run stack:solo`, `stack:team`, `stack:public` and `stack:full` start over: they stop the stack, **delete its database**, the relay's and the shell's tokens, and then seed the fixture named. The database is the one `mise run dev` uses too; the shell's harness sign-in is kept. On the new database, when `TOOLRACK_DEV_USER` names someone who signs in through a provider, the seeding waits up to ten minutes for them to sign in once, and says where.

`mise run stack` keeps the database and seeds the fixture it seeded last again, adding only what is missing. `TOOLRACK_DEV_FIXTURE` names another one for one run, without starting over.

`fixtures` has a network of its own, which only it and toolrackd join, with the fixed range `198.18.77.0/24`, set aside for testing networks, so that it has a fixed address. `TOOLRACK_DEV_SUBNET` and `TOOLRACK_DEV_FIXTURES_IP` move it.

To change the defaults, copy `.env.example` to `.env` and edit it. Compose reads that file for the port numbers and the database password, and passes every `TOOLRACK_*` variable in it to toolrackd. The stack sets the listen address and the database URLs itself, so those are ignored. Keep `.env` out of version control; the repository's `.gitignore` already excludes it.

## Health endpoints

| Endpoint       | Meaning                                                                                             |
| -------------- | --------------------------------------------------------------------------------------------------- |
| `GET /healthz` | Liveness. Returns `200` when the process is serving HTTP. It does not touch the database.           |
| `GET /readyz`  | Readiness. Returns `200` when the database answers and `503` when it does not. The cause is logged. |

## Shared namespaces

Who may make [shared namespaces](web-interface.md#shared-namespaces) is not set here. It is kept in the database and changed by an administrator on the **Namespaces** page under `/admin`, or with `PUT /api/v1/admin/sharing`, without a restart. A new server lets only administrators make them.

## Server description

`GET /api/v1/server` returns the server's version, its extensions, and the capabilities it offers, as JSON. `toolrack server info` prints it. It needs no sign-in and says nothing about the instance's users or data. See [which versions work together](installing.md#which-versions-work-together).
