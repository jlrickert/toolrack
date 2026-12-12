# A project's own servers

Some MCP servers make sense only inside one project: a server that reads the project's database, runs its tests, or knows its files. A project lists those in its `.toolrack.yaml`, and `toolrack mcp` forwards them while it serves an agent there. The agent is offered their tools beside its rack's. An agent working anywhere else is not.

This is [a relay](relay.md#the-two-kinds) for one directory: `toolrack mcp` runs it, and the project's file says what it offers. The servers run on your machine, in the project, as you. toolrack sends each call to them and decides, by the mode the file gives, whether the call runs at once or goes into a [draft](drafts.md).

## The file

```yaml
# .toolrack.yaml
rack: work
servers:
  db:
    command: ./bin/db-mcp
    env_from: [DATABASE_URL]
    mode: draft
    modes:
      query: direct
      drop: off
      deploy: {rule: 'args.env == "devel"'}
  search:
    url: http://127.0.0.1:7700/mcp
    mode: direct
```

`rack:` is optional once the file lists a server: without it the agent is given the rack [chosen the usual way](agents.md#choosing-the-rack).

A server is written as it is in [the relay's file](relay.md): `command` with `args`, `cwd`, `env` and `env_from`, or `url` with `headers_from_env`, and `tools` and `max_concurrent`. A command is started in the project's directory, and a relative `cwd` is taken from there. It gets the variables the file names and a few ordinary ones (`PATH`, `HOME`, and the like), and nothing else `toolrack mcp` was started with. `TOOLRACK_TOKEN` is never passed to a server.

Each server takes two more keys:

| Key | What it sets |
| --- | --- |
| `mode` | The mode of every tool of the server: `off`, `direct` or `draft`. `draft` when left out. |
| `modes` | The mode of one tool, by its exact name: `off`, `direct`, `draft`, or `{rule: ...}`, which makes the tool custom with that [rule](connections.md#rules). |

A rule that cannot be used makes its tool draft, and `toolrack mcp` says so on standard error.

A project forwards at most 16 servers. A key the file does not know, or a server that cannot be forwarded, stops `toolrack mcp` there with a message that names the file.

## What happens when an agent starts

`toolrack mcp` reads the file, starts the servers, and tells the toolrack server about the project: a name made from the directory's name, and each tool's mode. It needs the credential a relay needs, your sign-in from `toolrack login` or an access token made to manage. With an access token that cannot manage, the agent is given its rack and nothing is forwarded.

The file is read again for every message and every two seconds between them. Change a mode, add a server or remove one, and the agent's tools follow within a few seconds. There is nothing to restart.

Two agents in one project share it. The first `toolrack mcp` forwards the servers. The second finds the project forwarded already, starts nothing, and its agent is offered the same tools. When the first stops, the second takes over.

When nothing forwards a project, an agent there is still shown its tools, and a call to one answers that the relay is not connected.

## Seeing a project

**Relays** in the web interface lists the projects you have forwarded, beside the relays of your machines, with **Project** as their kind. A project's page shows its servers, their tools and the mode of each. Nothing is set there: the file is where a project's modes are written. **Disconnect** stops its forwarding until an agent starts there again. **Forget** removes a project with its tools and stops its forwarding. A project that is forwarded again later is a new one.

A project's servers are not among your connections and are in no rack. If you have a connection of your own with the same name as a project's server, yours is the one an agent is offered.

You can have 32 projects, and 8 forwarded at once.

## Servers from .mcp.json

A project may already list MCP servers in a `.mcp.json`, for a harness to start. The project's file can take them in:

```yaml
# .toolrack.yaml
mcp_json:
  mode: draft
  servers:
    github:
      mode: direct
      modes: {delete_repo: off}
```

With `servers:`, only the servers named are forwarded. Without it, every one is. `mode` and `modes` mean what they mean above, and a server's own `mode` overrules the one under `mcp_json:`.

An entry with `command`, `args` and `env` is forwarded, and so is one with `type: http`, a `url` and `headers`. `${VAR}` and `${VAR:-default}` are filled in from the environment `toolrack mcp` runs in. A command gets the variables its entry gives and the few ordinary ones, not the whole environment a harness would give it, so name what it needs under `env`. An `sse` entry is skipped, and so is the entry that starts toolrack itself. A server's name is made lower-case, with anything else turned into a hyphen. A server the project's own `servers:` lists under the same name is the one forwarded.

### Trusting the file

A `.mcp.json` names programs to run, and may have arrived with a repository. toolrack runs nothing it names until you have read it and said so:

```sh
toolrack trust
```

It shows each server and what would run, and asks. It is for a person at a terminal: a program cannot run it for you. toolrack records the file's path and a SHA-256 of its content on your machine, in its state directory.

When the file changes, after a pull or an agent's edit, its servers are no longer forwarded and `toolrack mcp` says so on standard error. The rack and the project's own `servers:` keep working. Read the file and run `toolrack trust` again, and an agent already running there follows within a few seconds.

## What this does and does not protect

The modes in the file are a decision about what an agent may run without you, and they are in a file an agent working in the project can edit. An agent that can write files can make a draft tool direct there. The file reaches the project's own servers and nothing else: it cannot change a mode of your connections or what a rack offers, and it cannot make its tools appear to an agent outside the project.

Trusting a `.mcp.json` is a check against a file that arrived. It does not confine a program that already runs as you, which could write the record itself.

Where that matters, keep what must stay behind a draft on a [connection](connections.md) of your own, in a rack, where only you set the mode.
