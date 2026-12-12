# Connecting an agent

An agent reaches your tools through toolrack. It is given one [rack](connections.md#racks), and sees the tools that are direct in it, from all your connections at once, and nothing else. Each tool is named after its connection: the tool `search` of the connection `notes` is `notes__search`.

There are two ways to connect. Both act as you.

## Over HTTP

For an agent that connects to MCP servers by address. Give it:

- the address `https://mcp.example.com/api/v1/mcp`, with your server's address in place of the example;
- an [access token](users.md#access-tokens), sent as a bearer token.

Create the token on your **Account** page, and choose the rack it is for. Leave **May manage** off: the token then reads and calls in that one rack. The **Overview** page shows the address for your server. Many agents take both in a configuration like this:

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

An agent is given one rack at a time. Which one is decided where the agent runs, and never by a message the agent sends: nothing in MCP can name a rack.

**With an access token that cannot manage**, the rack is the one the token was made for: one of your own, or one you may use in a [shared namespace](web-interface.md#shared-namespaces): any rack of a namespace you run, and the racks a [policy](web-interface.md#policies) gives you in one you are a member of. Such a token is given no other rack: a request that names a different one is refused. This is the credential to give an agent that must stay in one rack.

**With your sign-in, or an access token you made to manage**, `toolrack mcp` asks for the first of these that names a rack:

1. `--rack` on the command line: `toolrack mcp --rack review`;
2. the `TOOLRACK_RACK` variable;
3. `directories:` in your `toolrack.yaml`, for the directory the agent is started in; the nearest entry at or above it wins;
4. the project's file, `.toolrack.yaml`, in that directory or the nearest one above it;
5. `rack:` in your `toolrack.yaml`;
6. your `default` rack.

A rack of a shared namespace you are in is named by its address, `@team/review`, in any of these. A [project](projects.md)'s own servers are served only beside a rack of your own namespace.

```yaml
# ~/.config/foldwise/toolrack.yaml
rack: everyday
directories:
  /work/billing: review
  /work/billing/scratch: everyday
```

`toolrack whoami`, run in a directory, says which rack an agent started there is given, and why:

```text
rack:     review (from /work/billing/.toolrack.yaml)
```

Over HTTP with a session, a command-line sign-in or a managing token, a request names a rack in the `Toolrack-Rack` header. `toolrack mcp` sends it for you.

### Listing and choosing from the command line

```sh
toolrack racks
cd /work/billing
toolrack use review
```

`toolrack racks` lists your racks, with how many tools each offers, and marks the one an agent started where you are is given.

`toolrack use review` writes `rack: review` into `.toolrack.yaml` in the directory you are in. Agents started there or below are given that rack. It makes nothing on the server. `toolrack use` alone says which rack applies where you are and why, and `toolrack use --none` removes the file from the directory.

Your shell completes rack names after `toolrack use` and after `--rack`, once [completion is set up](installing.md#version-and-shell-completion) and you are signed in.

To start one agent with another rack, without touching the file, name it where you start the agent: `TOOLRACK_RACK=everyday claude`, or `--rack` in its configuration. Both outrank the file, so two agents in one project can have two racks.

### Changing the rack while an agent runs

`toolrack mcp` looks up the rack for every message, and every two seconds between them. When the answer changes, because you ran `toolrack use` or edited a file, it tells the agent its tools changed, and the agent is given the new rack's. There is nothing to restart. `--rack` and `TOOLRACK_RACK` are fixed when the command starts.

### A project's file

`.toolrack.yaml` names the rack for agents started in the project:

```yaml
rack: review
```

The rack is one of yours, by its name, or another namespace's by its address. A file that cannot be read stops `toolrack mcp` there with a message that names it; it never falls back to another rack.

The file can also list [MCP servers of the project's own](projects.md), which `toolrack mcp` forwards to an agent working there, and take in the servers of the project's `.mcp.json`. It never names a toolrack server and never holds a credential.

toolrack follows the file as it is written, without asking. Anyone who can write in the project can write it: you, a colleague whose change you pull, and an agent working there. It can only name a rack that the credential in use is allowed, so it never reaches further than your own racks, but it can move an agent from a narrow rack of yours to a wide one. The servers it lists are started as you, and it sets the modes of their tools and of nothing else. Your own `directories:` entry, `TOOLRACK_RACK` and `--rack` overrule it.

### What a rack is, and is not

A rack decides what an agent is offered. It is a barrier for an agent that does what it is set up to do, and it is not a cage. An agent that only speaks MCP cannot change its rack. An agent that can write files or run commands as you can: it can edit `.toolrack.yaml`, start `toolrack mcp --rack` with another name, or read your sign-in from the machine and ask the server itself.

Where that matters, do one of these:

- Run the agent in a container, or as another user, where your own sign-in is not on the machine, and give it an access token made for its rack, one that cannot manage. The server gives that token its rack and no other, whatever a file or a flag says, so what the token may do is the limit that holds. `toolrack token create build-7 --rack review --expires 24h` makes one and prints it; see [Access tokens](users.md#access-tokens). Give each agent its own, lasting no longer than its work, and end it with `toolrack token revoke` when the agent is done.
- Keep the agent away from the `toolrack` command and from the files your sign-in is kept in, with your harness's own permission rules. For Claude Code, deny rules like these do it:

  ```json
  {
    "permissions": {
      "deny": ["Bash(toolrack *)", "Read(~/.local/state/foldwise/**)"]
    }
  }
  ```

  This is a rule the harness keeps and not a wall: the harness's documentation says a command rule is not a security boundary, since another program can read the same file.

### Plugins for Claude Code

This repository is a plugin marketplace with two plugins:

- **`toolrack`** adds the MCP server, so the harness starts `toolrack mcp` by itself.
- **`toolrack-guard`** asks toolrack before the agent runs a shell command. A command that would run `toolrack`, other than `toolrack mcp` and `toolrack version`, is refused, and the agent is told to use its tools and to ask you for anything that manages.

```
/plugin marketplace add jlrickert/toolrack
/plugin install toolrack@toolrack
/plugin install toolrack-guard@toolrack
```

The guard runs `toolrack hook pre-tool-use`, which reads what the harness sends about the command and answers it. It lets through anything it cannot read, so it never stops the harness from working. toolrack also tells every agent the same thing in words when it connects, whichever harness it runs in. Both are a nudge for an agent that means well, not a wall: what an agent may do is decided by the rack it is served.

## Running commands from a script

Every command runs in a script as well as at a terminal: `toolrack whoami --json`, `toolrack use`, `toolrack token create`, `toolrack raise` and the rest act the same in a pipe, a scheduled job or an agent's shell. The command line does not decide who may run it. The server does, by the credential the command acts with: your sign-in may do what you may, a token you made to manage may manage, and a token made for an agent lists tools, calls them and writes drafts. So what an agent can do with the command is set by what it holds. Run an agent you do not watch where your sign-in is not, in a container or as another user, with a token made for the rack it needs. See [what a rack is, and is not](#what-a-rack-is-and-is-not).

The one exception is [`toolrack trust`](projects.md), which refuses to start when nobody is at a terminal. It asks whether your machine should run what a file names, and only you can answer that.

## What an agent can and cannot do

An agent can list the tools of the rack it is given, call the direct ones, and write [drafts](drafts.md) of calls for you to apply.

An agent cannot apply a draft, [raise a tool](raises.md), add a connection, run a relay, read or replace a credential, change a tool's mode, accept a changed tool, or make, fill or remove a rack. The one exception is a [project's own servers](projects.md): their modes are written in the project's file, which an agent that can write files can edit. What it asks through the MCP endpoint lists tools, calls them and writes drafts, and nothing else, whatever its access token may do. Those changes are yours to make: in a browser, or from a program through the [REST API](api.md) with your command line's sign-in or a token you made to manage. Give an agent a token that reads and calls, which is what a token is unless you choose otherwise.

Changes take effect on the agent's next request. A tool you turn off is gone from the next list, and a call to it is refused. Revoke the access token, remove its rack, or sign out the machine an agent's `toolrack mcp` runs on, and the agent is refused at once.

## When something does not work

| What the agent reports                                | What to do                                                                 |
| ----------------------------------------------------- | -------------------------------------------------------------------------- |
| No tools                                              | Set the tools you want to **direct** in the rack the agent is given: open the rack, then press the connection's row. `toolrack whoami` says which that is. |
| `There is no such rack here.`                         | The rack named where the agent is started does not exist, or is not yours. Check `--rack`, `TOOLRACK_RACK`, the project's `.toolrack.yaml`, and your `toolrack.yaml`. `toolrack racks` lists yours. |
| `This access token was made for another rack`         | The request names a rack, and the token cannot manage and is for a different one. Stop naming a rack (check `.toolrack.yaml`), or make a token for that rack. |
| `This rack's namespace is frozen.`                    | The rack is in a shared namespace that is [frozen](web-interface.md#a-frozen-namespace). No agent is served from it until it is thawed. Give the agent a rack of your own meanwhile. |
| `does not offer "racks"`                              | The server is older than racks. Upgrade `toolrackd`, or stop naming a rack. |
| A tool it used before is gone                         | The server changed the tool, or stopped offering it. Open the connection's page. |
| `toolrack is not signed in`                           | Run `toolrack login`, or create a new access token. |
| `does not offer "gateway"`                            | The server is older than this feature. Upgrade `toolrackd`.                 |
| `toolrack could not reach this tool's server`         | The connection's server is down or its credential stopped working. Press **List tools again** to see which. |
| `This tool's server refused the call`                 | The server answered, and would not run the call. Most often the arguments are not what the tool expects. |
| `This tool's server did not answer in time`           | The call took longer than 50 seconds. It may still have run.                |
| `the relay there is not connected`                    | The tool is on your own machine, and `toolrack relay` is not running there, or its server is down. See [Relays](relay.md). |
