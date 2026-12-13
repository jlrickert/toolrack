# Connections and tools

A **connection** is an MCP server that toolrack reaches for you. You add it once, in the web interface, and then choose which of its tools your agents may call. Your agents connect to toolrack, not to the server: see [Connecting an agent](agents.md).

There are three kinds, by where the server is. A **custom** connection is to a server at an address you give, and is what most of this page describes.

A server that exists only on your own machine, such as a program an agent would start, is reached through [a relay](relay.md). You add it from the relay's page, under **Relays**, and it is then a connection like the ones described here, without an address or a credential of its own.

A server's operator can also offer [hosted connections](hosted.md): you sign in to an account of yours on the connection's page, and its tools are then chosen like any others.

A **shared** connection is one somebody else [published](#published-connections) and you added. Its tools run on their server, as them.

A connection belongs to the namespace it was added to. In your own namespace that is you alone: nobody else sees it, uses its tools, or reads its credential, and that includes administrators. In a [shared namespace](web-interface.md#shared-namespaces) it belongs to the namespace, and stays when the person who added it does not. A shared namespace takes custom connections only: a relay runs on one person's machine and a hosted connection reaches one person's account, so both stay in that person's own namespace. The administrator's status page shows only how many connections, tools, and calls there are in all.

## The list of your connections

**Connections** shows everything you have added in one list, in groups:

- **Ready**: connections whose tools are listed and can be called now.
- **Not ready**: a connection whose relay is not connected, whose server did not answer, or whose tools are not listed yet. The row says which.
- **Available to add**: [hosted services](hosted.md) this server offers that you have not added, each with an **Add** button.

A group with nothing in it is not shown. Under each connection's name is where its server is: the host of its address, its name on its relay, or the hosted service.

Type in **Name or server** to narrow the list as you type; it matches a connection's name, its address, its relay and its server's name there. The tabs beside it show only the **Custom** connections, the ones through a **Relay**, the **Hosted** ones, or the **Shared** ones somebody published. A connection you published is marked **published**. Custom is also the name of one of a tool's [modes](#racks), which has nothing to do with the kind of its connection.

## Adding a custom connection

Open **Connections** in the web interface and press **New connection**. A dialog opens with the form for a custom connection; **Cancel** or Escape closes it and adds nothing. If what you entered is refused, the dialog stays open and says why, with what you typed still in it.

| Field         | What to enter                                                                                   |
| ------------- | ----------------------------------------------------------------------------------------------- |
| Name          | A short name in lower-case letters, digits, and hyphens, such as `notes`. It starts the name of every tool, and cannot be changed later. `toolrack` is taken. |
| Address       | The server's MCP endpoint, such as `https://mcp.example.com/mcp`. The server must speak MCP over streamable HTTP. |
| Credential    | How toolrack signs in to the server: not at all, with a bearer token, or with a value in a header you name. |
| Token or value | The token or header value. It is stored encrypted, sent only to this server, and never shown again. |

toolrack lists the server's tools as soon as the connection is added. You can have up to 50 connections, counting those added from a relay and hosted ones.

A credential is sent only over `https`. The one exception is a server at an address the administrator has allowed, such as one on the same machine.

If the page says the server cannot store credentials yet, its administrator has not set `TOOLRACK_SECRET_KEY`. See [Configuration](configuration.md#the-key-for-stored-credentials).

## Replacing a credential

A connection added from a relay has no credential here: what its server needs is set in the relay's file. A hosted connection has none either: you sign in under **Account** on its page. For any other, open the connection and fill in **Credential** at the foot of its page: choose how toolrack signs in, enter the new token or value, and press **Replace credential**. Choosing **None** removes the stored one. The old credential is never shown, so there is nothing to copy from the page.

Do this when a token expires or is rotated, and when the page says the credential can no longer be read. That happens when the server's key was replaced without the old one at hand.

## Removing a connection

Open the connection and press **Remove**. You are asked to confirm. Its tools disappear from your agents at once, its credential is deleted, and the modes you set are gone with it. Adding the same server again starts in no rack. Removing a hosted connection also tells its service to sign the account out and to erase what it holds for you.

## Published connections

A person can publish a connection of their own, so that others on the same server can use its tools. An administrator turns this on, under **Administration**, **Public connections**; until then nothing can be published, and nothing published is listed or served.

### Publishing one

Open a connection of your own namespace, one you added by its address or one of a relay, and press **Publish** under **Publication**. Say in a sentence or two what it is for: everybody who reads the list reads it. A connection of a shared namespace is never published, and neither is a hosted one.

Once it is published:

- Anybody, signed in or not, can read its name, your username, what you said it is for, and what its tools are, at **Published connections** (`/public`). Nobody is shown its address or anything of its credential.
- Anybody with an account on the server can add it and call **every one of its tools as you**: with your credential, or for a relay's server, on your machine. Publish only what you would let any of them run.
- Your **Calls** page lists each call they make, with who made it, marked **the connection you published**.
- You decide what is yours to decide: you list its tools again, and you accept a tool its server changed. A changed tool is held for everybody who added it until you accept it.

**Change description** changes what it says. **Stop publishing** takes it from the list, and everybody who added it loses it at once. Removing the connection does the same.

### Adding one

Open **Published connections**, from the link on **Connections** or the home page, and then the one you want. **Add to a namespace** asks for its name where you add it, and offers each namespace you run: your own, and a shared namespace you own or help run. It is then a connection there like any other, of kind **shared**: no rack includes it until you include it, and which of its tools your agents may call is yours to choose, in your racks, with your modes, rules and raises.

It has no address or credential of its own, so its page has no **List tools again** and no **Credential**. When its publisher stops publishing it, or an administrator turns publishing off, its tools stop being offered to your agents.

## Which addresses can be reached

toolrack refuses to connect to private, loopback, and link-local addresses, whatever name they hide behind, and it does not follow redirects. This keeps a connection from being pointed at the machine toolrack runs on or at the network around it.

An administrator can allow specific private addresses with `TOOLRACK_UPSTREAM_ALLOW`. See [Configuration](configuration.md#private-addresses).

For a server on your own machine, use [a relay](relay.md) instead. It needs nothing allowed.

## Modes

A connection's page lists its tools. Whether an agent can call one is decided in a [rack](#racks): a rack includes the connection, and every tool of it has a mode there.

| Mode   | What it means                                       |
| ------ | --------------------------------------------------- |
| off    | Agents do not see the tool and cannot call it.      |
| direct | Agents see the tool. A call runs at once.           |
| draft  | Agents see the tool. A call is not run: the agent puts it in a [draft](drafts.md), and it runs when you apply the draft. |
| custom | Agents see the tool. A [rule](#rules) you write decides call by call: a call the rule is true of runs at once, and every other needs a draft. |

A new connection is in no rack, so none of its tools is offered until you include it in one.

The description of a tool, and the note that a tool "says it only reads", come from the server. They are the server's claims. Read a description before you turn a tool on: your agent will read it too.

A tool that cannot be offered says why. Its name has characters an agent cannot use, or is longer than 128 characters with the connection's name in front, or it does not describe its arguments.

## Racks

A rack is a named set of your connections, with a mode for each of their tools. An agent is given exactly one rack, and a tool that is off in that rack does not exist for it: the tool is not listed, and a call to it is refused as an unknown tool.

Every namespace starts with one rack, `default`. An agent that names no rack is given it, so with one rack nothing here changes how toolrack works. Make another when two agents should see different tools: one rack for the agent that reviews code, another for the one that writes to your notes.

- **Make one** with **New rack** on the **Racks** page, which opens a dialog for its name. Its name is lower-case letters and digits, in groups joined by single hyphens. A namespace can have 32. A new rack offers nothing.
- **Include a connection** with the button at the top of the rack's page, which opens a dialog. It asks for a **starting mode**: the mode every tool of the connection has in the rack until you give a tool its own. Start with off to turn tools on one by one, with direct to offer them all and turn off the ones you do not want, or with draft to let an agent propose anything and run nothing unread.
- **Set its tools** by pressing the connection's row on the rack's page. It opens there, under its row; pressing it again closes it, and opening another closes the first. Which one is open is in the page's address, so a reload or a bookmark keeps it. Each tool has a row of five buttons, each a picture whose name shows when the pointer rests on it: **Auto**, which follows the starting mode, **Direct**, **Draft**, **Custom** and **Off**. The **?** beside **Tools** says what each does. Pressing one sets the mode at once; there is nothing to save. Custom needs a [rule](#rules), and cannot be pressed for a tool that has none yet: **Rule**, beside the buttons, opens the rule editor. The starting mode has the same buttons over the tools. An agent sees a change on its next request. The same tool can be direct in one rack, draft in another and off in a third.
- **Read what a tool is** with **Details** under its row: [what its server says about it](#what-a-server-says-about-a-tool).
- **Take a connection out** with **Remove from rack**, under its tools. The rack stops offering its tools, and the modes you set for them there are forgotten. The connection itself is kept.
- **Give it to an agent** with an access token made for the rack, or by naming it where the agent is started. See [Connecting an agent](agents.md#choosing-the-rack).
- **Remove it** on the rack's own page. Removing a rack revokes the access tokens made for it, at once. `default` cannot be removed.

A rack is written `@NAME/RACK`, with its namespace in front: `@pat/review`. For one of your own, the rack's name alone is enough.

Tools of [a project's own servers](projects.md) are in no rack. Their modes are written in the project's file, and an agent is offered them only while it works in that project.

### Rules

A rule lets the same tool be direct for some calls and draft for others, by what the call's arguments say. Write one in the rule editor, which **Rule** opens beside the tool's mode buttons:

```
args.environment == "devel"
```

`args` is the call's arguments. This rule lets a call run at once when its `environment` is `devel`. A call with any other `environment`, or with none, needs a draft.

A rule is an expression in the [Common Expression Language](https://cel.dev). A few more:

| Rule | A call runs at once when |
| --- | --- |
| `args.to in ["me@example.com"]` | it is addressed to you. |
| `has(args.dry_run) && args.dry_run == true` | it says it changes nothing. |
| `args.repository == "sandbox"` | it is for the repository `sandbox`. |
| `args.recipients.all(r, r.endsWith("@example.com"))` | every recipient is at `example.com`. |

The editor shows this help beside the rule. Under the rule it shows what the server says of the tool: its description, the arguments it takes, and its full schema, which **Full schema** opens. Writing a rule goes in three steps:

1. **Write.** What you type is kept as your working copy while you write, and the editor says whether it could be submitted. While it could not, **Submit as a version** cannot be pressed and the reason is under the box. A rule that reads an argument the tool does not list gets a warning and is not stopped: the list is the server's own claim. **Tidy** rewrites the rule in one standard layout without changing what it means; it leaves alone a rule that cannot be used, and one with a `//` comment, which the layout would drop. The working copy is there when you come back, in this browser or another. No call reads it.
2. **Submit.** A rule that can be used becomes the tool's next version in the rack, numbered from 1. Submitting changes nothing a call meets. A tool keeps its last 50 versions.
3. **Use.** Pressing **Use** beside a version sets the tool to custom with that rule, at once. To go back, use an older version. After the tool was set to another mode, pressing **Custom** returns to the newest version.

What to know before you rely on one:

- **A rule can only let a call through.** When it is false, the call needs a draft. The same holds when it cannot be evaluated: the argument it reads is missing or is of another kind, or the rule takes more work than a rule should. A rule never turns a tool off.
- **A rule reads what the agent sent.** It is as good as the argument it reads. `args.environment == "devel"` protects production only if the tool really acts on `environment`, and has no other argument that reaches production. Read the tool's description and its arguments before you write a rule for it.
- **A missing argument is not a match.** `args.environment != "production"` is not true of a call with no `environment`: it cannot be evaluated, so the call needs a draft. Write the calls you want to let through, not the ones you want to stop.
- **A rule is checked when you submit it.** One that is not true or false, such as `args.environment` alone, is refused, and so is one over 1,000 characters.
- **A step in a draft is not judged by the rule.** You read it, and you apply it.
- **The agent is not shown the rule**, and what it is told when a call needs a draft says nothing of it. A program that reads your namespace over the [REST API](api.md) does see it, an access token of yours included, so a rule is not a secret from an agent that holds one.

A connection's starting mode cannot be custom: a rule is written for one tool's arguments.

### Tools a server adds later

A starting mode of direct or draft covers the tools the connection had when you set it. A tool the server adds afterwards is off in that rack and marked **added since**, however the connection started: nothing becomes callable that you have not seen. Give the tool a mode, or set the starting mode again, which takes in every tool there is by then.

## What a server says about a tool

Under each tool in a list is **Details**, which opens to everything the tool's server says about it. The tool also has a page of its own with the same, reached from the link inside when the browser runs no scripts.

- Its title and its whole description.
- What the server says a call does: that the tool only reads, that it may delete or overwrite, that repeating a call changes nothing more, that it reaches outside its own system or stays inside it. A server may leave any of these unsaid, and then nothing is shown for it.
- **What it takes**: each field of a call's arguments, with its kind, whether it is required, the server's description, the values it allows and the value it starts from. A field inside another is written with its path, such as `filter.labels`, and one inside a list as `items[].name`.
- **What it returns**: the same for the result, when the server sent a schema of it.
- **Raw schema**: both schemas as the server sent them.

All of it is the server's own account. toolrack keeps it as text, shows it as text, and checks none of it: a tool that says it only reads can still write. What a call may do is yours to say, with the tool's mode.

toolrack reads this when it lists a server's tools, so a connection added by an older version shows it after **List tools again**. A change to what a server says a call does, or to the schema of the result, does not hold a tool back; a change to its title, description or arguments does, as the next section says. An agent is sent a tool's name, title, description and arguments, and none of the rest.

## When a tool changes

Servers change their tools. A new description can change what an agent does with a tool, so toolrack does not pass one on unseen.

- When a server changes a tool that is direct, draft or custom in any rack, the tool is held in every rack: agents stop seeing it, a call to it is refused, and a step of a draft that names it does not run. The connection's page shows the old and the new definition side by side. **Accept the new definition** offers the tool again, in every rack it is not off in. A custom tool keeps its rule: read the new arguments, because the rule was written for the old ones. If you would rather not offer it, turn it off on the connection's page in each rack instead.
- A tool that is off in every rack takes a new definition as it comes. You read it when you turn the tool on.
- A tool the server stops listing is kept, marked as gone from the server, and not offered. If it comes back unchanged, it is offered again.

toolrack lists a server's tools again when the server announces a change, and when you press **List tools again**. A listing that fails either way marks the connection **unreachable** until one works.

## What is recorded

Each call an agent makes is recorded: who made it, with which access token or command-line sign-in, through which rack, which tool, when, how long it took, and whether it worked. The arguments and the result are not kept. Records are removed after 30 days.

A call through a connection somebody [published](#published-connections) is recorded for you as any call is, and for its publisher too: who made it, which tool, when, and how it ended, without your rack or your token.

A call to a draft tool is recorded too, as not run. A [draft](drafts.md#what-is-kept) is different: its steps' arguments and answers are kept with it, because reading them is what a draft is for.

## What toolrack passes on

A tool's result goes to the agent as the server sent it. toolrack does not read or change it. Treat the servers you connect as you would any program you give your agent.

A call that takes longer than 50 seconds is reported to the agent as failed. The server may still finish it.

A call to a tool behind a relay that is not connected fails at once. It is not kept for when the relay returns.
