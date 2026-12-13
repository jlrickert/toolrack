# Relays

A toolrack server reaches an MCP server by its address. A server that exists only on your machine has none the toolrack server can use: a program an agent would start, or something listening on `127.0.0.1`.

`toolrack relay` is the way around that. You run it on your machine. It starts the servers you list, connects out to the toolrack server, and offers them there. You add the ones you want on the relay's page, and from then on they are [connections](connections.md) like any other: you include one in a rack, choose which of its tools are direct, and a tool that changes is held until you accept it.

Nothing connects in to your machine. The relay makes one outgoing connection and keeps it.

## The two kinds

A relay is a program on your machine that runs MCP servers and offers them to the toolrack server. There are two, and **Relays** in the web interface lists both.

| | A machine's relay | A project's relay |
| --- | --- | --- |
| Started by | you, with `toolrack relay` | `toolrack mcp`, when an agent starts in a project |
| Its servers | the ones in the relay's file | the ones in the project's `.toolrack.yaml` |
| How a server becomes tools | you add it on the relay's page and name the connection | by itself: the file declares it |
| Who sets a tool's mode | you, in each rack | the project's file |
| Which agents are offered them | those of the racks you include the connection in | those working in that directory |

This page is about the first. [A project's own servers](projects.md) describes the second. Both are remembered after they disconnect, so the list shows a relay that is off with when it was last connected.

## Setting one up

1. Sign in: `toolrack login`. See [Users and sign-in](users.md).
2. Write the relay's file (below).
3. Try it: `toolrack relay check` starts each server, prints the tools it would offer, and stops. Nothing is sent anywhere.
4. Run it: `toolrack relay`. It runs until you stop it with Ctrl-C.
5. Open **Relays** in the web interface, and then the relay. You see each server it offers. Give one a name and press **Add**.
6. Include the new connection in a [rack](connections.md#racks) and set the tools you want to **direct**.

## The file

The file is `toolrack-relay.yaml` under `foldwise` in your configuration directory: `~/.config/foldwise/toolrack-relay.yaml` unless `XDG_CONFIG_HOME` says otherwise. `--config` names another file.

```yaml
name: laptop
servers:
  files:
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "."]
    cwd: ~/src
    env: {MODE: plain}
    env_from: [GITHUB_TOKEN]
  notes:
    url: http://127.0.0.1:3000/mcp
    headers_from_env: {Authorization: NOTES_AUTH}
    tools: {allow: ["read_*"], deny: ["delete_*"]}
```

`name` tells your relays apart when you run more than one, and is the relay's address on the Relays page. It is lower-case letters, digits, and hyphens, at most 32 characters. Leave it out and the relay uses the machine's name. `--name` overrides the file.

Each entry under `servers` is one MCP server, under the name the toolrack server will know it by. The name follows the same rule as the relay's. A server is either a program to start or an address, never both.

| Key                | For       | What it is                                                                                   |
| ------------------ | --------- | -------------------------------------------------------------------------------------------- |
| `command`          | a program | The program to start. It must speak MCP on its standard input and output.                    |
| `args`             | a program | Its arguments, as a list. No shell reads them.                                               |
| `cwd`              | a program | The directory to start it in. `~` is your home directory. The default is where the relay was started. |
| `env`              | a program | Variables to give the program, by value. Do not put a secret here; use `env_from`.           |
| `env_from`         | a program | Names of variables in the relay's own environment to pass on.                                |
| `url`              | an address | The address of a server that is already running and speaks MCP over streamable HTTP.        |
| `headers_from_env` | an address | For each header to send, the name of the variable that holds its value.                     |
| `tools`            | either    | `allow` and `deny`: lists of tool names, where `*` stands for any run of characters. With `allow`, only a matching tool is offered. A tool that matches `deny` never is. |
| `max_concurrent`   | either    | How many calls run at once. The default is 4, the most is 64. A call beyond that fails at once. |

The file is read strictly: a key it does not know is an error, so a misspelled `deny` cannot quietly offer everything. A relay offers up to 32 servers.

### What a program is started with

A program gets `PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `TMPDIR`, `TMP`, `TEMP`, `LANG`, `TERM`, and `TZ` from the relay's environment, the variables `env_from` names, and the values `env` gives. It gets nothing else. In particular it does not get `TOOLRACK_TOKEN` or any other credential that happens to be in your shell.

What a program writes to standard error is dropped unless you pass `--verbose`, which writes it to the relay's own log. It is never sent to the toolrack server.

## What the toolrack server can ask

Two things: the list of tools of a server in your file, and a call to one of those tools. It names the server and the tool, and nothing more.

The command, its arguments, its directory, its environment, an address, and a header never leave your machine, and the toolrack server cannot send any of them. A tool your filter does not offer cannot be called, even by name.

A tool's result does pass through the toolrack server on its way to your agent, as with any connection. A result larger than 4 MiB is refused and the agent is told the call failed.

The calls come from your own agents, unless you [publish](connections.md#published-connections) a connection of the relay. Then anybody with an account on the toolrack server can add it and call its tools, and they run on your machine, as you. The list of published connections says it is on its publisher's machine and whether its relay is connected, and nothing of where it is.

## While it runs

- A program that stops is started again, after a second at first and at most a minute apart. While it is down, and while it starts until it has listed its tools, the relay does not offer it.
- When the connection to the toolrack server is lost, the relay connects again by itself, waiting between one and thirty seconds.
- When a server announces that its tools changed, the toolrack server lists them again. A changed tool you had set to direct is held until you accept it.
- Stopping the relay stops the programs it started.

While a relay is not running, it stays on the Relays page, and its connections stay where they are, with their tools and modes. Their page says **relay offline**. An agent that calls one of their tools is told at once that the relay is not connected; nothing is queued for later. Start the relay again and they work, with nothing to add again.

## Several machines

Run a relay on each, with a different `name`. Each shows up by its name under **Relays**. The same server name on two machines is two offers, and you can add both under different connection names. You can have four of your machines' relays connected at a time, and 16 remembered: forget one you no longer use to make room.

A name that is already connected is not taken over: a second relay with the same name is refused, says so, and tries again until the first one stops. Stop the first, or give the second another name.

## Stopping one from the web interface

**Disconnect** on a relay's page ends its connection. The relay on your machine stops and says why; it does not connect again by itself. It stays on the list, and its connections and their settings are kept.

**Forget** removes the relay from the list, and with it every connection you added from it: they leave every rack, and the modes you set for their tools are gone. The page says how many connections that is before you confirm. Nothing on your machine is changed, and a relay of that name that connects later is a new one.

To keep a machine from running a relay at all, sign it out under **Command line** on your **Account** page, or revoke the access token it runs on. The relay is dropped within half a minute.

## Who can run one

A relay runs with the sign-in `toolrack login` made on that machine.

Where nobody can sign in, such as a server or a container, a relay runs on an [access token](users.md#access-tokens) that **may manage**:

```sh
TOOLRACK_TOKEN=trk_... toolrack relay
```

Make a token for this and nothing else, and keep it on that machine only: a token that may manage can change everything in your namespace. A token that expires, or that you revoke, drops its relay within half a minute.

An ordinary access token, the kind you give an agent, is refused. An agent that could run a relay could connect under the name of your relay and be sent the calls meant for it.

A relay only offers: adding what it offers is your decision, like any other connection.

A relay's servers are yours alone. Nobody else sees the relay, its servers, or their tools, administrators included.

A relay that runs on a sign-in keeps its machine signed in. A machine whose relay and command line both go unused for 14 days is signed out, and its relay says to run `toolrack login` again. See [Users and sign-in](users.md#how-long-a-sign-in-lasts).

## Behind a reverse proxy

The relay holds one WebSocket connection open to `/api/v1/relay`. A reverse proxy in front of `toolrackd` must pass WebSocket upgrades on that path and must not close a connection that is quiet for less than a minute. The toolrack server sends a short message every 25 seconds.

## When something does not work

| What you see                                           | What to do                                                                 |
| ------------------------------------------------------ | -------------------------------------------------------------------------- |
| `not signed in`                                        | Run `toolrack login`.                                                      |
| `does not offer "relay"`                               | The server is older than this feature. Upgrade `toolrackd`.                |
| `this credential is neither`                           | `TOOLRACK_TOKEN` holds an access token that may not manage. Unset it and run `toolrack login`, or use a token made to manage. |
| `a relay named "laptop" is already connected for you`  | Another relay of yours uses that name, or a project's relay does. Stop it, or pass `--name`. Right after a lost connection this is the relay's own last one, and it passes within about a minute. |
| `could not be started` from `relay check`              | The program is not on `PATH`, or it stopped at once. Run it by hand, or pass `--verbose` to see what it wrote. |
| A server is missing on the relay's page                | It is not running. The relay's log says why it stopped.                    |
| `as many relays connected, or remembered`              | Four of your machines' relays are connected, or 16 are remembered. Stop one, or forget one on the Relays page. |
| A connection says **relay offline** while the relay runs | That server is down on your machine, or the relay runs under another name than the one the connection was added from. |
