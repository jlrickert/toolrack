# toolrack documentation

This directory holds user-facing documentation: how to install, configure, and use toolrack.

There is nothing to document yet. Toolrack is an early scaffold.

## Configuration

`toolrackd` is configured only through environment variables.

| Variable              | Default          | Meaning                                                               |
| --------------------- | ---------------- | --------------------------------------------------------------------- |
| `TOOLRACK_LISTEN`     | `127.0.0.1:8080` | Address the HTTP server binds. `toolrackd serve --addr` overrides it. |
| `TOOLRACK_LOG_FORMAT` | text             | Set to `json` for JSON log lines.                                     |
| `TOOLRACK_LOG_LEVEL`  | info             | Set to `debug` for debug output.                                      |

`toolrackd` speaks plain HTTP. Put a reverse proxy in front of it to terminate TLS. `GET /healthz` returns `200 ok` when the server is up.
