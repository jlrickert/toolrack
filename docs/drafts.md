# Drafts

A draft is a list of tool calls that an agent wrote down instead of running. You read it, and nothing in it runs until you apply it. Drafts are for calls you want to see first: sending a message, opening a pull request, deleting something.

## Which calls need a draft

A tool's [mode](connections.md#modes) in a rack decides:

- A **direct** tool runs when the agent calls it.
- A **draft** tool is shown to the agent, and a call to it is not run. The agent is told to put the call in a draft. The refused call is recorded, with the outcome "not run: it needs a draft".
- A **custom** tool has a [rule](connections.md#rules) on the call's arguments. A call the rule is true of runs like a direct one, and every other is treated like a call to a draft tool.
- A tool that is **off** is not shown and cannot be put in a draft.

A [raise](raises.md) lifts this for a while: until its time, a call to a raised draft or custom tool runs at once.

An agent may also put a call to a direct tool in a draft, so one draft can hold a whole piece of work in order.

## How an agent writes one

A rack that offers any tool also offers toolrack's own tools. An agent needs no setup to use them.

| Tool | What it does |
| --- | --- |
| `toolrack__draft_open` | Starts a draft with a title and, if it likes, a summary. |
| `toolrack__draft_list` | Lists the drafts of the agent's rack. |
| `toolrack__draft_read` | Reads one draft: its steps, your note, and how each step went once it was applied. |
| `toolrack__draft_add_step` | Adds a call: a tool the rack offers, and its arguments. |
| `toolrack__draft_replace_step` | Replaces a step. |
| `toolrack__draft_remove_step` | Removes a step. |
| `toolrack__draft_move_step` | Moves a step to another place. |
| `toolrack__draft_discard` | Discards a draft the agent no longer wants. |

An agent changes an open draft as often as it likes. Nothing is sent to any server while it does.

An agent sees the drafts of the rack it is given, whichever of your access tokens or sign-ins wrote them, so an agent that starts again can pick its work back up. It never sees a draft of another rack. A draft holds at most 100 steps, and a rack at most 50 open drafts.

There is no tool that applies a draft. An agent cannot apply one, whatever its access token may do.

## Reading and applying one

**Drafts** lists a namespace's drafts, the ones waiting for you first. A draft's page shows:

- the title and summary, which are the agent's own words;
- each step: the tool, its mode, and the arguments exactly as they will be sent;
- a tick beside each step that can run.

Read the steps. They are what runs, whatever the title says.

You can do three things with an open draft:

- **Apply** runs the steps you left ticked, in order, as you. A step that does not succeed stops the ones after it. The page shows how each step went, and the answer its server gave.
- **Send back with a note** leaves the draft open and gives the agent your note. It reads the note with the draft and can change the steps.
- **Discard** closes the draft. Nothing in it runs.

Apply covers the draft as you read it. If the agent changed it after your page loaded, apply is refused and you are shown the draft as it is now.

## What is checked when a step runs

Each step is checked again just before it runs, against what is true at that moment. A step does not run when:

- its tool or connection was removed, or the server no longer offers the tool;
- the tool's definition changed since the step was written, or waits for you to [accept a change](connections.md#when-a-tool-changes);
- the tool is off in the draft's rack;
- the tool belongs to a [hosted connection](connectors.md) that is no longer turned on for you.

Such a step is marked on the draft's page before you apply, and has no tick.

A step that was sent to its server when toolrack stopped, or that got no answer in time, reads **may or may not have run**. toolrack does not send it again. Check the service itself before you ask for it a second time.

Steps are independent calls. A step cannot use the result of an earlier one, and applying a draft cannot be undone here: what a step changed at its service stays changed.

## What is kept

A step's arguments and its server's answer are stored with the draft, unlike a direct call, of which neither is kept. Anyone who can open your namespace's pages can read them, so keep secrets out of drafts. Applied and discarded drafts are removed 30 days after they were closed. An open draft is kept until it is applied or discarded.

Every step that ran is also a row on the **Calls** page, linked to its draft.

## From a program

The [REST API](api.md#drafts) lists drafts, reads one, applies it, sends it back and discards it. Applying needs a credential that manages: your command line's sign-in, or an access token you made to manage.
