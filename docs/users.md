# Users and sign-in

toolrack has user accounts. A person signs in on the web interface with a username and password, and what they can open depends on whether they are an administrator.

| Who                  | Can open                                                        |
| -------------------- | --------------------------------------------------------------- |
| Nobody signed in     | The home page, the sign-in page, and the health endpoints.      |
| A signed-in user     | Their own account page.                                         |
| An administrator     | Everything under `/admin`, including the pages extensions add.  |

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

A session lasts 14 days from its last use, and at most 30 days in all. After that you sign in again.

## Managing users

Administrators manage accounts at `/admin/users`:

- create a user, with a temporary password, optionally as an administrator;
- make a user an administrator, or remove that;
- disable a user, which signs them out everywhere and refuses their sign-in until they are enabled again;
- reset a user's password, which also signs them out everywhere.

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
