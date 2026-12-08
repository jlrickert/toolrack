# Configuration

`toolrackd` is configured only through environment variables.

| Variable                        | Default          | Meaning                                                               |
| ------------------------------- | ---------------- | --------------------------------------------------------------------- |
| `TOOLRACK_DATABASE_URL`         | none, required   | PostgreSQL connection the daemon serves from.                         |
| `TOOLRACK_MIGRATE_DATABASE_URL` | the database URL | PostgreSQL connection used only by `toolrackd migrate`.               |
| `TOOLRACK_LISTEN`               | `127.0.0.1:8080` | Address the HTTP server binds. `toolrackd serve --addr` overrides it. |
| `TOOLRACK_LOG_FORMAT`           | text             | Set to `json` for JSON log lines.                                     |
| `TOOLRACK_LOG_LEVEL`            | info             | Set to `debug` for debug output.                                      |

`toolrackd` speaks plain HTTP. Put a reverse proxy in front of it to terminate TLS.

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

## Health endpoints

| Endpoint       | Meaning                                                                                             |
| -------------- | --------------------------------------------------------------------------------------------------- |
| `GET /healthz` | Liveness. Returns `200` when the process is serving HTTP. It does not touch the database.           |
| `GET /readyz`  | Readiness. Returns `200` when the database answers and `503` when it does not. The cause is logged. |
