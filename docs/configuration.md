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
| `TOOLRACK_DEV_GALLERY`          | off              | Set to `1` to serve the page of interface components at `/admin/components`. For people working on the interface. |
| `TOOLRACK_LOG_FORMAT`           | text             | Set to `json` for JSON log lines.                                     |
| `TOOLRACK_LOG_LEVEL`            | info             | Least severe level to log: `debug`, `info`, `warn`, or `error`.       |

`toolrackd` speaks plain HTTP. Put a reverse proxy in front of it to terminate TLS, and set `TOOLRACK_BASE_URL` to the address the proxy serves.

The `TOOLRACK_OIDC_*` settings turn on sign-in through an OpenID Connect provider. They are listed in [Single sign-on](oidc.md).

The two bootstrap settings create the first account on a new install. [Users and sign-in](users.md#the-first-administrator) explains them.

The `toolrack` command-line tool reads these:

| Variable                   | Default                 | Meaning                                                                       |
| -------------------------- | ----------------------- | ----------------------------------------------------------------------------- |
| `TOOLRACK_SERVER`          | `http://127.0.0.1:8080` | Address of the server `toolrack` talks to. `--server` overrides it.           |
| `TOOLRACK_TOKEN`           | the saved sign-in       | An access token to use in place of `toolrack login`. See [Access tokens](users.md#access-tokens). |
| `TOOLRACK_NO_UPDATE_CHECK` | unset                   | Set to anything to stop `toolrack` from mentioning newer releases.            |
| `TOOLRACK_RELEASES_URL`    | the releases page       | A mirror for `toolrack update`. See [Installing and updating](installing.md). |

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

The repository's `compose.yml` runs a complete local instance in containers: PostgreSQL, a one-off `toolrackd migrate up`, and then `toolrackd serve`.

```sh
mise run stack         # build the image and start everything
mise run stack:logs    # follow toolrackd's logs
mise run stack:down    # stop the containers; the database volume is kept
```

toolrackd then answers on `http://127.0.0.1:8080`. On a new database, sign in as `admin` with the password `toolrack-dev-admin`; you are asked to choose your own straight away. `mise run dev` uses the same pair.

This setup is meant for trying toolrack out and for development. Its default database password and first administrator password are fixed development values.

To change the defaults, copy `.env.example` to `.env` and edit it. Compose reads that file for the port numbers and the database password, and passes every `TOOLRACK_*` variable in it to toolrackd. The stack sets the listen address and the database URLs itself, so those are ignored. Keep `.env` out of version control; the repository's `.gitignore` already excludes it.

## Health endpoints

| Endpoint       | Meaning                                                                                             |
| -------------- | --------------------------------------------------------------------------------------------------- |
| `GET /healthz` | Liveness. Returns `200` when the process is serving HTTP. It does not touch the database.           |
| `GET /readyz`  | Readiness. Returns `200` when the database answers and `503` when it does not. The cause is logged. |

## Server description

`GET /api/v1/server` returns the server's version, its extensions, and the capabilities it offers, as JSON. `toolrack server info` prints it. It needs no sign-in and says nothing about the instance's users or data. See [which versions work together](installing.md#which-versions-work-together).
