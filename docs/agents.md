# Connecting an agent

An agent reaches your tools through toolrack. It is given one [rack](connections.md#racks), and sees the tools that are direct in it, from all your connections at once, and nothing else. Each tool is named after its connection: the tool `search` of the connection `notes` is `notes__search`.

There are two ways to connect. Both act as you.

## Over HTTP

For an agent that connects to MCP servers by address. Give it:

- the address `https://mcp.example.com/api/v1/mcp`, with your server's address in place of the example;
- an [access token](users.md#access-tokens), sent as a bearer token.

Create the token on your **Account** page, and choose the rack it is for. The **Overview** page shows the address for your server. Many agents take both in a configuration like this:

```json
{
  "mcpServers": {
    "toolrack": {
      "type": "http",
      "url": "https://mcp.example.com/api/v1/mcp",
      "headers": { "Authorization": "Bearer ${TOOLRACK_TOKEN}" }
    }
  }
}
```

Keep the token out of files you share. Most agents can read it from an environment variable, as above.

## As a program

For an agent that starts MCP servers as programs and talks to them over standard input and output.

1. Install the `toolrack` command: see [Installing and updating](installing.md).
2. Sign in once: `toolrack login --server https://mcp.example.com`. The server is remembered; see [Which server](users.md#which-server).
3. Have the agent run `toolrack mcp`.

```json
{
  "mcpServers": {
    "toolrack": {
      "command": "toolrack",
      "args": ["mcp"],
      "env": { "TOOLRACK_SERVER": "https://mcp.example.com" }
    }
  }
}
```

`toolrack mcp` passes each message to the server and returns the answer. It keeps no tools of its own. To use a token without signing in, set `TOOLRACK_TOKEN`.

## Choosing the rack

An agent is given one rack at a time. Which one is decided by you, where the agent runs, and never by anything the agent says: no message an agent sends can name a rack.

**With an access token**, the rack is the one the token was made for. A token is given no other rack: a request that names a different one is refused.

**With `toolrack mcp`** and your sign-in, the rack is the first of these that names one:

1. `--rack` on the command line: `toolrack mcp --rack review`;
2. the `TOOLRACK_RACK` variable;
3. a pin you made with `toolrack use`, for the directory the agent is started in; the nearest pin at or above it wins;
4. `directories:` in your `toolrack.yaml`, for that directory; the nearest entry at or above it wins;
5. the project's file, `.toolrack.yaml`, once you have approved it;
6. `rack:` in your `toolrack.yaml`;
7. your `default` rack.

```yaml
# ~/.config/foldwise/toolrack.yaml
rack: everyday
directories:
  /work/billing: review
  /work/billing/scratch: everyday
```

`toolrack whoami`, run in a directory, says which rack an agent started there is given, and why:

```text
rack:     review (from the config file, for /work/billing)
```

Over HTTP with a session or a command-line sign-in, a request names a rack in the `Toolrack-Rack` header. `toolrack mcp` sends it for you.

### Pinning a rack

```sh
cd /work/billing
toolrack use review
```

`toolrack use` pins one of your racks, by its name, for the directory you are in and every directory below it. It asks the server for an access token made for that rack, one that reads and calls and cannot manage, and keeps it beside your sign-in. `toolrack mcp` started there runs on that token and not on your sign-in, so the server gives the agent that rack and refuses it any other.

`toolrack use` alone says what is pinned where you are. `toolrack use --none` removes the pin and revokes its token. Pinning again replaces the pin and revokes the token before it. Each pin shows on your account page as a token named `use:` and the directory's name.

The command needs you at a terminal, and the sign-in `toolrack login` makes. It does nothing while `TOOLRACK_TOKEN` is set: that token is the credential already, and pins are not read.

If a pin's token is revoked, or its rack is removed, `toolrack mcp` there serves nothing and says to run `toolrack use` again. It never falls back to your sign-in.

### Changing the rack while an agent runs

`toolrack mcp` looks up the rack for every message, and every two seconds between them. When the answer changes, because you ran `toolrack use`, edited your `toolrack.yaml`, or approved a project's file, it tells the agent its tools changed, and the agent is given the new rack's. There is nothing to restart. `--rack` and `TOOLRACK_RACK` are fixed when the command starts.

### A project's file

A project can say which rack its agents are for. Put a file named `.toolrack.yaml` at its top:

```yaml
rack: review
```

It holds `rack:` and nothing else. The rack is one of yours, by its name, or another namespace's by its address.

The file comes with the project, so someone else may have written it, and an agent working in the project can edit it. toolrack uses it only after you approve it:

```sh
toolrack trust
```

The command shows the file and the rack it names, and asks. It needs you at a terminal. The approval is of the file as it is: when its content changes, by a pull or by an edit, `toolrack mcp` in that project stops with a message that names the file, and serves nothing until you run `toolrack trust` again. That holds for an agent that is already running too. It never falls back to another rack. Your own pin or `directories:` entry for the project overrules the file.

### What a rack is, and is not

A rack decides what an agent is offered. It is a barrier for an agent that does what it is set up to do, and it is not a cage. An agent that only speaks MCP cannot change its rack: `toolrack use` needs a terminal, and a pinned agent holds a token for one rack. An agent that can run commands as you, with your sign-in on the machine, can still start `toolrack mcp --rack` with another name, or read the sign-in and ask the server itself. Where that matters, run the agent where there is no command-line sign-in, with an access token made for its rack: the token is given that rack and no other.

## Commands for people

`toolrack mcp`, `toolrack relay`, `toolrack update`, `toolrack version` and `toolrack login --with-token` run anywhere. Every other command (`login`, `logout`, `whoami`, `trust`, `use`, `raise`, `raises`, `lower`, `server info`) is for a person, and refuses to start when nobody is at a terminal, so an agent with a shell does not sign in, pin a rack, raise a tool or approve a project's file for you. A script uses an access token with the [REST API](api.md).

## What an agent can and cannot do

An agent can list the tools of the rack it is given, call the direct ones, and write [drafts](drafts.md) of calls for you to apply.

An agent cannot apply a draft, [raise a tool](raises.md), add a connection, run a relay, read or replace a credential, change a tool's mode, accept a changed tool, or make, fill or remove a rack. What it asks through the MCP endpoint lists tools, calls them and writes drafts, and nothing else, whatever its access token may do. Those changes are yours to make: in a browser, or from a program through the [REST API](api.md) with your command line's sign-in or a token you made to manage. Give an agent a token that reads and calls, which is what a token is unless you choose otherwise.

Changes take effect on the agent's next request. A tool you turn off is gone from the next list, and a call to it is refused. Revoke the access token, remove its rack, or sign out the machine an agent's `toolrack mcp` runs on, and the agent is refused at once.

## When something does not work

| What the agent reports                                | What to do                                                                 |
| ----------------------------------------------------- | -------------------------------------------------------------------------- |
| No tools                                              | Set the tools you want to **direct** on the connection's page, in the rack the agent is given. `toolrack whoami` says which that is. |
| `There is no such rack here.`                         | The rack named where the agent is started does not exist, or is not yours. Check `--rack`, `TOOLRACK_RACK`, and your `toolrack.yaml`. |
| `pinned for … can no longer be served`                | The pin's token was revoked, or its rack removed. Run `toolrack use <rack>` there again, or `toolrack use --none`. |
| `This access token was made for another rack`         | The request names a rack, and the token is for a different one. Stop naming a rack, or make a token for that rack. |
| `you have not approved it` or `has changed since you approved it` | The project's `.toolrack.yaml` is new or was edited. Read it, then run `toolrack trust`. |
| `does not offer "racks"`                              | The server is older than racks. Upgrade `toolrackd`, or stop naming a rack. |
| A tool it used before is gone                         | The server changed the tool, or stopped offering it. Open the connection's page. |
| `toolrack is not signed in`                           | Run `toolrack login`, or create a new access token.                         |
| `does not offer "gateway"`                            | The server is older than this feature. Upgrade `toolrackd`.                 |
| `toolrack could not reach this tool's server`         | The connection's server is down or its credential stopped working. Press **List tools again** to see which. |
| `This tool's server refused the call`                 | The server answered, and would not run the call. Most often the arguments are not what the tool expects. |
| `This tool's server did not answer in time`           | The call took longer than 50 seconds. It may still have run.                |
| `the relay there is not connected`                    | The tool is on your own machine, and `toolrack relay` is not running there, or its server is down. See [The relay](relay.md). |
