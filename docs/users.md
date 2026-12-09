# Users and sign-in

toolrack has user accounts. A person signs in on the web interface with a username and password, and what they can open depends on whether they are an administrator.

| Who                  | Can open                                                        |
| -------------------- | --------------------------------------------------------------- |
| Nobody signed in     | The home page, the sign-in page, the health endpoints, and the [server description](configuration.md#server-description). |
| A signed-in user     | Their overview, their connections and tools, and their account page. |
| An administrator     | Everything under `/admin`, including the pages extensions add.  |

`toolrack login` also starts without a sign-in: it asks the server for a code, and gets its token only after a signed-in person approves that code in a browser.

People can also sign in through an OpenID Connect provider, when one is configured. See [Single sign-on](oidc.md).

The `toolrack` command-line tool, scripts, and agents do not sign in with a password. They present an [access token](#access-tokens).

## The first administrator

A new install has no users, so nobody can sign in. Create the first administrator in one of two ways.

**From the environment.** Set these before the first `toolrackd serve`:

```sh
TOOLRACK_BOOTSTRAP_ADMIN_USER=admin
TOOLRACK_BOOTSTRAP_ADMIN_PASSWORD_FILE=/run/secrets/toolrack-admin-password
```

`TOOLRACK_BOOTSTRAP_ADMIN_PASSWORD` holds the password itself, if you prefer that to a file. Set one form, not both.

`toolrackd` creates the account only when no user exists. Once any user exists it ignores both settings, so leaving them in place is harmless: they never recreate the account and never bring the old password back. The password is temporary. At the first sign-in the administrator must choose a new one before doing anything else, and from then on the value in the environment opens nothing.

**From the server's shell.** This needs the database URL and nothing else:

```sh
toolrackd user create admin --admin
```

If you start `toolrackd` with no users and neither setting, it runs, and its log says how to create the first administrator.

## Passwords

- A password is 12 to 256 characters and cannot be the username. There are no rules about character classes; length is what counts.
- An administrator who creates a user or resets a password sets a temporary one. The user must replace it at the next sign-in.
- Changing your password signs you out of every other browser.
- toolrack stores a password only as an Argon2id hash. Nobody, an administrator included, can read one back.

After five failed sign-ins for one username from one address within ten minutes, further attempts for that pair are refused for a while. A failed sign-in gives the same message whether or not the username exists.

## Your account

`/account` shows your username and role, lets you change your password, and lists the browsers you are signed in on. From there you can sign out all the others.

A session lasts 14 days from its last use, and at most 30 days in all. After that you sign in again. A session opened through [single sign-on](oidc.md) lasts at most 24 hours.

## Signing in the CLI

```sh
toolrack login
```

The command prints an address and a short code, then waits:

```
To sign in, open this address in your browser:

  https://mcp.example.com/device?user_code=BCDF-GHJK

and check that it shows this code:

  BCDF-GHJK
```

Open the address in a browser where you are signed in to toolrack. The page shows the code and the name of the machine that asked. If the code matches your terminal, choose **Approve**. The terminal then reports who you are signed in as. You have ten minutes; after that, run the command again.

The browser can be on another machine, so this works over SSH. Approve only a sign-in you started yourself: whoever holds the resulting token acts as you.

`toolrack login` saves an access token for that server in `credentials.json` under `toolrack` in your state directory (`~/.local/state` on Linux and macOS unless `XDG_STATE_HOME` says otherwise). Only you can read the file. Each server address has its own entry.

The approval page names the machine that asked by its hostname. To show something else there, pass `--name`:

```sh
toolrack login --name "build server"
```

```sh
toolrack whoami           # who the CLI is signed in as
toolrack whoami --json    # the same as JSON, for a script
toolrack logout           # revoke the token on the server and forget it here
```

`--server` or `TOOLRACK_SERVER` chooses the server, as for every command.

## Access tokens

An access token lets a program act as you. It looks like `trk_` followed by 64 characters.

- **`toolrack login`** makes one for the CLI. It does not expire; `toolrack logout` revokes it.
- **Your account page** makes named ones for scripts and agents, expiring in 30 days, 90 days, a year, or never. The page shows a new token once. Copy it then; toolrack keeps only a hash and cannot show it again.

Give a token to a program through the environment:

```sh
TOOLRACK_TOKEN=trk_... toolrack whoami
```

`TOOLRACK_TOKEN` takes precedence over a saved sign-in. Use it for scripts, and for an agent that runs `toolrack mcp`.

A request to the HTTP API carries the token in a header:

```
Authorization: Bearer trk_...
```

**A token works only on the HTTP API**, the addresses under `/api/`. Anywhere else a request that presents one is refused with status 403, whatever the page is.

**A token cannot administer.** Whoever its owner is, a token cannot reach the pages under `/admin`, change a password, create or revoke other tokens, or approve a CLI sign-in. Those need a person signed in with a browser. The one thing a token can end is itself.

Your account page lists your tokens with when each was last used, and revokes any of them. A token also stops working when it expires or when its owner is disabled. Changing your own password does not revoke your tokens; revoke them yourself if one may have leaked.

An administrator sees a user's tokens on that user's page under **Users**, and can revoke one or all of them. Resetting a user's password there also revokes all of that user's tokens. From the server, `toolrackd user revoke-tokens USERNAME` does the same without a sign-in.

## Managing users

Administrators manage accounts at `/admin/users`:

- create a user, with a temporary password, optionally as an administrator;
- make a user an administrator, or remove that;
- disable a user, which signs them out everywhere and refuses their sign-in until they are enabled again;
- reset a user's password, which also signs them out everywhere and revokes their access tokens;
- revoke a user's access tokens, one or all.

Usernames are 1 to 63 lower-case letters, digits, dots, hyphens, or underscores, and start with a letter or digit. Capital letters are folded to lower case, so `Sam` and `sam` are the same user.

toolrack always keeps one enabled administrator. It refuses to disable the last one or remove their grant; make someone else an administrator first.

Accounts are not deleted. Disable an account to end its access.

## From the server's shell

`toolrackd user` does the same work directly in the database. It is the way back in when nobody can sign in.

```sh
toolrackd user list
toolrackd user create NAME [--admin] [--name "Display Name"]
toolrackd user reset-password NAME
toolrackd user disable NAME
toolrackd user enable NAME
toolrackd user grant-admin NAME
toolrackd user revoke-admin NAME
toolrackd user revoke-tokens NAME
```

`create` and `reset-password` read the temporary password from standard input: typed without echo at a terminal, or the first line of piped input. `--password-file` reads it from a file instead. A password is never taken as an argument, because arguments show up in process lists and shell history.

With the container image, run the command in place of the default one, as with `migrate`:

```sh
podman run --rm -it --env TOOLRACK_DATABASE_URL_FILE=... IMAGE user create admin --admin
```

## Behind a reverse proxy

Set `TOOLRACK_BASE_URL` to the address people use, such as `https://mcp.example.com`. With an `https` address the session cookie is marked `Secure` and bound to that host. Without the setting, toolrack assumes plain HTTP on its listen address, which is right for local use only.

Two things to know about the proxy:

- It must pass the `Host` header through unchanged. toolrack refuses a form posted from another site by comparing the browser's `Origin` with `Host`.
- Set `TOOLRACK_TRUSTED_PROXIES` to the proxy's address, or to a range such as `198.51.100.0/24`; separate several with commas. toolrack counts failed sign-ins per username and client address. Without this setting every client appears to come from the proxy, and a few wrong passwords for a username lock that username out for everyone. With it, toolrack takes the client's address from the `X-Forwarded-For` header, and only when the connection comes from a listed address. The proxy must set that header itself, or append to it; most do by default.
