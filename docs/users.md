# Users and sign-in

toolrack has user accounts. A person signs in on the web interface with a username and password, and what they can open depends on whether they are an administrator.

| Who                  | Can open                                                        |
| -------------------- | --------------------------------------------------------------- |
| Nobody signed in     | The home page, the sign-in page, the health endpoints, the [server description](configuration.md#server-description), and, while an administrator lets people publish, the [published connections](connections.md#published-connections). |
| A signed-in user     | The pages of their own namespace (its overview, connections, tools and calls), those of the [shared namespaces](web-interface.md#shared-namespaces) they are in, and their account page. |
| An administrator     | Also everything under `/admin`, including the pages extensions add there. |

`toolrack login` also starts without a sign-in: it asks the server for a code, and is signed in only after a signed-in person approves that code in a browser.

People can also sign in through an OpenID Connect provider, when one is configured. See [Single sign-on](oidc.md).

The `toolrack` command-line tool, scripts, and agents do not sign in with a password. The command-line tool is [signed in from a browser](#signing-in-the-cli); scripts and agents present an [access token](#access-tokens).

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

`/account` shows your username and role, lets you change your password, and lists the browsers you are signed in on. From there you can sign out all the others. It also lists the machines whose command line is signed in, and your access tokens.

A session lasts 14 days from its last use, and at most 30 days in all. After that you sign in again. A session opened through [single sign-on](oidc.md) lasts at most 24 hours.

## Signing in the CLI

```sh
toolrack login
```

At a terminal, the command shows an address and a short code, and waits:

```
Press Enter to open mcp.example.com in your browser, or open this address yourself:

  https://mcp.example.com/device

Then enter this code there:

  BCDF-GHJK

⠋ Waiting for approval (9m52s left)
```

Press Enter, or open the address in any browser where you are signed in to toolrack, and type the code. The page then shows the code, the name of the machine that asked, how long ago the sign-in was started, and the network address it came from. If all of that is yours, choose **Approve**. The terminal then reports who you are signed in as. You have ten minutes; after that, run the command again.

The browser can be on another machine or a phone: the command notices the approval wherever it is made, with or without Enter.

Approve only a sign-in you started yourself, just now: whoever started it is then signed in as you. If someone sends you a code to enter, or the time or the address on the page is not yours, choose **Deny**.

The code is never part of an address. You type it, and the page sends it in a form, so it is not written to a proxy's log or kept in your browser's history, and nobody can send you a link that leads straight to an approval.

`toolrack` opens a browser only for an address on the server you are signing in to. If the server names any other address, it is shown for you to judge and never opened.

With `--no-browser` the command prints the address and the code and waits, with no prompt.

Where nobody is at a terminal (a pipe, a script, an agent's shell), `toolrack login` asks nothing: it prints the address and the code and waits for someone to approve them in a browser. Where nobody will, sign in [with a token](#without-a-browser).

### Without a browser

A script or a machine with nobody to approve signs in with an [access token](#access-tokens) on standard input:

```sh
toolrack login --with-token < token-file
```

The token is checked with the server and saved in place of a sign-in; a token the server refuses saves nothing. The token is never an argument, so it stays out of your shell history. Setting `TOOLRACK_TOKEN` instead saves nothing at all. Either way, only a token that may manage can run a [relay](relay.md#who-can-run-one).

`toolrack login` saves the sign-in for that server, and that it was the last one signed in to, in `credentials.json` under `foldwise/toolrack` in your state directory (`~/.local/state` on Linux and macOS unless `XDG_STATE_HOME` says otherwise). Only you can read the file. Each server address has its own entry.

The approval page names the machine that asked by its hostname. To show something else there, pass `--name`:

```sh
toolrack login --name "build server"
```

```sh
toolrack whoami           # who the CLI is signed in as
toolrack whoami --json    # the same as JSON
toolrack logout           # end the sign-in on the server and forget it here
```

### Which server

Every command talks to one server. `toolrack` takes the first of these that names one:

1. `--server` on the command line;
2. the `TOOLRACK_SERVER` variable;
3. `server:` in `toolrack.yaml` under `foldwise` in your configuration directory (`~/.config` on Linux and macOS unless `XDG_CONFIG_HOME` says otherwise);
4. the server you last signed in to;
5. `https://toolrack.foldwise.ai`, the hosted service.

So to use a server of your own, sign in to it once, and later commands need no flag:

```sh
toolrack login --server https://mcp.example.com
toolrack whoami
```

```text
server:   https://mcp.example.com (remembered from the last sign-in)
```

`toolrack logout` forgets the remembered server along with the sign-in. To pin a server whatever you sign in to, write it in the file:

```yaml
# ~/.config/foldwise/toolrack.yaml
server: https://mcp.example.com
```

An address without a scheme is taken as `https://`. A key in the file that `toolrack` does not know is an error, not ignored.

The same file can name the rack an agent is given, for everything or for a directory: see [Choosing the rack](agents.md#choosing-the-rack).

### How long a sign-in lasts

A machine stays signed in while you use it. Each use, a connected [relay](relay.md) included, renews the sign-in, and it ends after 14 days without any. Then you run `toolrack login` again.

Your account page lists the machines under **Command line**, with when each was last used and when it ends if left unused. **Sign out** beside one ends it at once: the `toolrack` command there stops working, and so does a relay or an agent it runs. Do that for a machine you no longer have.

A sign-in acts as you. Through the [REST API](api.md) it may do everything you may do in a browser, administering included if you are an administrator, which is why you approve each one yourself. It works only on the HTTP API, the addresses under `/api/`. It is not an access token: its secret starts with `trc_`, and it is made only by `toolrack login`. You can be signed in on 25 machines.

## Access tokens

An access token lets a script or an agent act as you. It looks like `trk_` followed by 64 characters.

You make one on your account page, give it a name, choose the [rack](connections.md#racks) it is for, when it expires (in 30 days, 90 days, a year, or never) and whether it **may manage**. The racks offered are those of your own namespace and the ones you may use in the shared namespaces you are in. An agent that uses the token is given that rack and no other, and removing the rack, or the shared namespace it is in, revokes the token. So does leaving that namespace or being removed from it. A token for a rack that a [policy](web-interface.md#policies) no longer gives you is served nothing until it does again. The page shows a new token once. Copy it then; toolrack keeps only a hash and cannot show it again.

The `toolrack token` commands do the same from a terminal or a script:

```sh
toolrack token create build-7 --rack review --expires 24h
toolrack token list
toolrack token revoke 42
```

`create` prints the token alone on standard output, this once, and what it is on standard error, so a script keeps the token and nothing else. `--expires` takes a duration such as `24h`, days such as `30d`, or `never`; without it a token lasts 90 days. Without `--rack` the token is for your default rack. A rack of a shared namespace is named by its address: `--rack @team/review`. `--manage` makes one that may manage, and takes no `--rack`. `--json` prints the token with its id. `list` shows each token's id, name, the first characters of the token, what it is for, when it expires and when it was last used. `revoke` takes the id.

These commands run in a script as well as at a terminal. They act with your sign-in, or with a token that may manage in `TOOLRACK_TOKEN`. A token made for an agent can run none of them.

### A token for each agent

When a script starts agents, such as one container for each job, give each its own token: made for the rack that agent needs, lasting about as long as its work, and revoked when it is done.

```sh
made=$(toolrack token create "job-$JOB" --rack review --expires 2h --json)
# pass the "secret" in it to the container as TOOLRACK_TOKEN, and keep the "id"
toolrack token revoke "$id"
```

The server holds each token to its rack, the call records say which token made a call, and ending one agent's token leaves the others working. The script itself holds a token that may manage. Keep that one out of the containers.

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

**A token reads and calls, unless you let it manage.** A token sees what you have connected and calls the tools you offer. One made with **May manage** can also add, change and remove connections, choose which tools are offered, and make, list and revoke tokens, through the [REST API](api.md) or the `toolrack` command, and is given whichever of your racks is named where it is used. Give that to a script you trust with your connections, and not to an agent.

**No token touches the rest of your account or administers.** Whoever its owner is, a token cannot change a password, see or end your browser sessions, sign a machine out, approve a CLI sign-in, or do anything under `/admin`. Those need you: signed in with a browser, or on a machine signed in with `toolrack login`. A token that cannot manage can end one thing, itself.

**What an agent asks never manages.** An agent reaches toolrack through the MCP endpoint, which lists and calls tools and nothing else, whatever the agent's token may do elsewhere.

Your account page lists your tokens with when each was last used, and revokes any of them. A token also stops working when it expires or when its owner is disabled. Changing your own password does not revoke your tokens or sign your command line out; do that yourself if one may have leaked.

An administrator sees a user's tokens and command-line sign-ins on that user's page under **Users**, and can end one or all of them. Resetting a user's password there also ends all of them. From the server, `toolrackd user revoke-tokens USERNAME` revokes every token and signs the command line out, without a sign-in.

## Managing users

Administrators manage accounts at `/admin/users`:

- create a user, with a temporary password, optionally as an administrator;
- make a user an administrator, or remove that;
- disable a user, which signs them out everywhere and refuses their sign-in until they are enabled again;
- reset a user's password, which also signs them out everywhere, the command line included, and revokes their access tokens;
- revoke a user's access tokens and sign out their command line, one or all.

Usernames are 1 to 63 lower-case letters, digits, dots, hyphens, or underscores, and start with a letter or digit. Capital letters are folded to lower case, so `Sam` and `sam` are the same user.

Administrators also decide who makes [shared namespaces](web-interface.md#shared-namespaces), at `/admin/namespaces`: they make one for a user, who becomes its owner, and can let every user make their own, up to a number each. Being an administrator opens no namespace: one they made for someone else is not found for them. Who is in a shared namespace is decided in it, by [invitation](web-interface.md#members), and not by an administrator of the server.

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
