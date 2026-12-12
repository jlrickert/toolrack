# Raises

A raise lets calls to a draft tool run at once for a while. You grant it when reading every call would slow the work down, and it ends by itself.

## What a raise does

In a rack, a [draft](drafts.md) tool is not run when an agent calls it: the call goes into a draft for you to apply. A raise lifts that for one tool in one rack, until a time:

- a call to a raised **draft** tool runs at once, as a direct tool's does;
- a call to a raised **custom** tool runs at once whatever its rule says.

Nothing else changes. The tool's mode stays what it was, the agent is offered the same tools, and a draft already written still waits for you. When the time passes the tool needs a draft again. Nothing has to be undone.

A raise never turns a tool on. A tool that is off in the rack, or held because its definition changed, cannot be raised.

A raise lasts from one minute to eight hours, and thirty minutes when you do not say. For longer, set the tool's mode to direct: that is the lasting way to say it.

## Granting one

At a terminal, name the tools as an agent sees them, the connection and the tool joined by two underscores:

```sh
toolrack raise notes__write
toolrack raise notes__write tickets__close --for 2h
toolrack raise deploy__run --rack review --for 10m
```

Without `--rack`, the rack is the one an agent started in that directory is given, the same one `toolrack whoami` shows. The agent's next call to the tool runs. Nothing is restarted.

In the browser, open the rack, then press the connection's row to open it. Tick the tools, choose how long, and press **Raise**. Only a tool that can be raised has a box.

Raising a tool again replaces its time.

## Seeing and ending them

```sh
toolrack raises
toolrack lower notes__write
toolrack lower --all
```

`toolrack raises` lists what is raised in the rack, and until when. `toolrack lower` ends a raise before its time. In the browser, the rack's page lists what is raised now, and the connection, opened there, has **End** beside a raised tool.

Setting a tool's own mode in the rack also ends its raise.

The Calls page marks each call that ran because of a raise.

## Who may grant one

You, in the browser or with `toolrack raise`, and an [access token](users.md) you made to manage, with the command or through the [REST API](api.md).

An agent cannot. Nothing asked through the MCP endpoint raises a tool, and neither does a token that only reads and calls. `toolrack raise` and `toolrack lower` are refused by the server to a token made for an agent. An agent that meets a draft tool is told the call needs a draft, as always; if you want it to run, you raise the tool.

As with a rack, this holds for an agent that does what it is set up to do. An agent that runs commands as you, on a machine that holds your sign-in, can ask the server for anything you can. See [what a rack is, and is not](agents.md#what-a-rack-is-and-is-not).
