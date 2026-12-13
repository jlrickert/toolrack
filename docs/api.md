# The REST API

Everything you can do on toolrack's pages, a program can do over HTTP. Each request does one whole thing and its answer holds what you need next, so nothing takes a second request to finish.

A server that offers the API lists `accounts` and `namespaces` among its capabilities at `/api/v1/server`.

## Signing in

Send a credential with every request:

```
Authorization: Bearer trk_...
```

The credential is an [access token](users.md#access-tokens), or the sign-in `toolrack login` leaves on a machine. What a request may do depends on which:

| | Read and call | Manage a namespace | Make, list and revoke tokens | The rest of your account | Administer |
| --- | --- | --- | --- | --- | --- |
| A sign-in from `toolrack login` | yes | yes | yes | yes | if you are an administrator |
| An access token that may manage | yes | yes | yes | no | no |
| Any other access token | yes | no | no | no | no |

Managing a namespace is adding, changing and removing its connections and choosing which tools agents are offered. Your account is your password, your sign-ins, and revoking tokens.

An agent is a different matter. What an agent asks through the MCP endpoint (`/api/v1/mcp`) lists and calls tools and does nothing else, whatever its token may do here.

A request to the MCP endpoint is served one [rack](connections.md#racks). A token that cannot manage is served the rack it was made for. Any other credential, a token made to manage included, names one in the `Toolrack-Rack` header, as `@NAME/RACK` or a rack's name alone, and is served `default` without it. A token that cannot manage and names a rack other than its own is refused with status 403, as is any request for a rack of a [frozen](web-interface.md#a-frozen-namespace) namespace, a rack that is not there or not yours is 404, and a header sent twice or empty is 400.

A request may also name a [project](projects.md) in the `Toolrack-Project` header, by the key its relay gave it. A sign-in or a managing token served a rack of its own namespace is then served that project's tools too. A key that names no project of yours serves none and is no error, and a token that cannot manage is served its rack alone. A server whose `capabilities` include `projects` reads the header.

## Namespaces

What you connect belongs to a namespace, and yours carries your username. In an address, `~` means your own. A [shared namespace](web-interface.md#shared-namespaces) you are in goes by its name: every request below works with `team` in place of `~`, except that relays and hosted connections are not added to a shared namespace. A namespace you are not in answers 404, whether or not it exists.

| Request | What it does |
| --- | --- |
| `GET /api/v1/namespaces` | The namespaces you are in: your own first, then the shared ones, each with your `role` there, and `"frozen": true` for one that is [frozen](web-interface.md#a-frozen-namespace). `may_make` says whether you may make a shared one, and `most_per_person` how many one person may own. |
| `POST /api/v1/namespaces` | Makes a shared namespace: `{"name": "team"}`. You become its owner. An administrator may name another user as `"owner"`. Refused with status 422 when only an administrator makes them here, when you own as many as one person may, or when the name is taken or not a name. |
| `DELETE /api/v1/namespaces/NAME` | Removes a shared namespace with everything it holds. Its owner only. The tokens made for its racks stop working. |

These three need a sign-in or a token that may manage, like every change below. A server whose `capabilities` include `shared-namespaces` has them.

A build with extensions may refuse the making of a namespace or an invitation to one, with status 422 and its own words. Every change to a frozen namespace, and the making of an access token for one of its racks, is refused with status 422. Reading it, leaving it and removing it answer as before.

### Members

A shared namespace's [members](web-interface.md#members) are below its address. A server whose `capabilities` include `members` has these.

| Request | What it does |
| --- | --- |
| `GET /api/v1/namespaces/NAME/members` | Who is in it, as `{"members": [...], "invitations": [...]}`: each member's `username`, `name`, `role` and `since`. The invitations that wait are listed for an owner or administrator, and empty for a member. |
| `POST /api/v1/namespaces/NAME/invitations` | Invites a username: `{"username": "sam", "role": "member"}`, the role being `member` or `administrator`. The answer is the same whether or not anybody has that username. Inviting a name again changes the role its invitation is for. |
| `DELETE /api/v1/namespaces/NAME/invitations/ID` | Withdraws an invitation. |
| `PATCH /api/v1/namespaces/NAME/members/USERNAME` | Gives a member a role: `{"role": "administrator"}`. Only an owner makes or unmakes an owner, and the last owner stays one: status 422 otherwise. |
| `DELETE /api/v1/namespaces/NAME/members/USERNAME` | Removes somebody else. The tokens they made for its racks stop working. Only an owner removes an owner. |
| `DELETE /api/v1/namespaces/NAME/membership` | Leaves the namespace. Refused with status 422 for its last owner. |
| `GET /api/v1/account/invitations` | The invitations that wait for your answer, as `{"invitations": [...]}`: each with its `id`, the `namespace`, the `role` and who it is `invited_by`. |
| `POST /api/v1/account/invitations/ID` | Answers one: `{"accept": true}` or `{"accept": false}`. It answers with the namespace, and with your `role` in it when you accepted. |

### Groups

A shared namespace's [groups](web-interface.md#groups) are for its owners and administrators: a member's requests answer 403. A server whose `capabilities` include `groups` has these.

| Request | What it does |
| --- | --- |
| `GET /api/v1/namespaces/NAME/groups` | Its groups by name, as `{"groups": [...]}`: each with its `name` and the usernames of its `members`. |
| `POST /api/v1/namespaces/NAME/groups` | Makes a group with nobody in it: `{"name": "reviewers"}`. Status 422 when the name is taken there or is not a name. |
| `DELETE /api/v1/namespaces/NAME/groups/GROUP` | Removes a group. Its members stay in the namespace. |
| `PUT /api/v1/namespaces/NAME/groups/GROUP/members/USERNAME` | Puts a member of the namespace in the group. Status 422 for somebody who is not in the namespace. |
| `DELETE /api/v1/namespaces/NAME/groups/GROUP/members/USERNAME` | Takes them out of the group. |

### Policies

A shared namespace's [policies](web-interface.md#policies) say who is given each of its racks. They are for its owners and administrators: a member's requests answer 403. A server whose `capabilities` include `policies` has these.

| Request | What it does |
| --- | --- |
| `GET /api/v1/namespaces/NAME/policies` | One policy for each rack, the default first, as `{"policies": [...]}`: the `rack`, whether `everyone` is given it, and the `groups` and `members` given it by name. |
| `PUT /api/v1/namespaces/NAME/policies/RACK/everyone` | Gives the rack to all members. |
| `PUT /api/v1/namespaces/NAME/policies/RACK/groups/GROUP` | Gives it to a group. |
| `PUT /api/v1/namespaces/NAME/policies/RACK/members/USERNAME` | Gives it to one member. Status 422 for somebody who is not in the namespace. |
| `DELETE` of any of the three | Takes it back. Somebody given the rack another way keeps it. Status 404 when it was not given so. |

For a member, `GET /api/v1/namespaces/NAME/racks` lists the racks they are given, and a rack they are not given answers 404 wherever it is named, as a rack nobody made does.

Inviting, withdrawing, changing a role, removing, and every change to a group or a policy need an owner's or administrator's sign-in or token that may manage. Nothing asked through the agent endpoint changes any of them. Answering an invitation and leaving are yours alone: they need a sign-in, and no token does them. A member's requests for what the namespace holds, its connections, drafts and calls, answer 403.

| Request | What it does |
| --- | --- |
| `GET /api/v1/namespaces/~` | The namespace at a glance: its connections, each with its state and tool counts, and the hosted services you may add a hosted connection to, listed as `connectors`. |
| `POST /api/v1/namespaces/~/connections` | Adds a connection and lists its tools at once. The answer is the connection with its tools counted. |
| `GET /api/v1/namespaces/~/connections/NAME` | One connection with its tools, and the tools whose definition changed. `q`, `state`, `limit` and `offset` choose which tools; `rack` names the rack the modes are read for, `default` without it. `racks` says which racks include it. |
| `PUT /api/v1/namespaces/~/connections/NAME/credential` | Replaces how the connection signs in to its server. |
| `POST /api/v1/namespaces/~/connections/NAME/refresh` | Lists the connection's tools again and says what changed. |
| `GET /api/v1/namespaces/~/connections/NAME/setup` | Where a [hosted connection](hosted.md)'s account stands, and what you can do next. 404 for any other connection. |
| `POST /api/v1/namespaces/~/connections/NAME/setup` | Takes one step of that setup: `{"action": "sign-in", "fields": {"phone": "..."}}`. The answer is where the account then stands. |
| `POST /api/v1/namespaces/~/connections/NAME/tools` | Decides about several tools in one request: modes to set, and changed definitions to accept. |
| `GET /api/v1/namespaces/~/connections/NAME/tools/ID` | One tool, by its `id`, with [everything its server says about it](connections.md#what-a-server-says-about-a-tool) and its mode in the default rack, or in the one `rack` names. |
| `DELETE /api/v1/namespaces/~/connections/NAME` | Removes the connection, its tools and its credential. |
| `PUT /api/v1/namespaces/~/connections/NAME/publication` | [Publishes](connections.md#published-connections) a connection of your own namespace: `{"description": "..."}`, what it is for, in at most 500 characters. Sent again, it changes the description. Needs a credential that manages. |
| `DELETE /api/v1/namespaces/~/connections/NAME/publication` | Stops publishing it, and answers `{"removed_from": 2}`, how many namespaces that had added it lost it. Needs a credential that manages. |
| `GET /api/v1/namespaces/~/calls` | The calls made through the namespace, newest first, each with its rack and the `username` it was made for. `outcome` and `q` narrow them, and `by=USERNAME` to one person's, which is of use in a shared namespace. |
| `GET /api/v1/namespaces/~/drafts` | The namespace's [drafts](drafts.md), open ones first. `state`, `q`, `limit` and `offset` choose which. |
| `GET /api/v1/namespaces/~/drafts/ID` | One draft with its steps. |
| `POST /api/v1/namespaces/~/drafts/ID/apply` | Starts the steps you name, of the version you read. Answers 202: the steps run afterwards. |
| `POST /api/v1/namespaces/~/drafts/ID/note` | Sends the draft back to its agent: `{"note": "..."}`. |
| `DELETE /api/v1/namespaces/~/drafts/ID` | Discards an open draft. Nothing in it runs. |
| `GET /api/v1/namespaces/~/relays` | Your [relays](relay.md), the one that connected last first: those of your machines, and those of your [projects](projects.md), which have `"directory": true`. Each has its `name`, a project's `label`, whether it is `connected` and `since` when, when it was last seen, and how many servers and tools it has. |
| `GET /api/v1/namespaces/~/relays/NAME` | One relay. A machine's has `offers`: each server with whether it is `offered` now and the `connection` that uses it. A project's has `servers`: each with its tools and the mode the project's file gives each. |
| `POST /api/v1/namespaces/~/relays/NAME/disconnect` | Disconnects the relay. It stays in the list, with the connections that use it. Needs a credential that manages. |
| `DELETE /api/v1/namespaces/~/relays/NAME` | Forgets the relay: it is disconnected, and the connections that use it are removed with their tools. Needs a credential that manages. |
| `GET /api/v1/namespaces/~/racks` | The namespace's racks, each with its address, the tools it offers, and the tokens made for it. |
| `POST /api/v1/namespaces/~/racks` | Makes a rack: `{"name": "review"}`. It offers nothing until it includes a connection. |
| `GET /api/v1/namespaces/~/racks/NAME` | One rack, with the namespace's connections and its live `raises`. Each has a `start`, its starting mode, when the rack includes it, and how many of its tools are `direct`, `draft` and `custom` in the rack. With `open=CONNECTION` the answer also has `open`: that connection as the rack has it, with its tools, as the request for a connection in a rack answers; `q`, `state`, `limit` and `offset` choose which tools. 404 when the rack does not include it. |
| `PUT /api/v1/namespaces/~/racks/NAME/connections/CONNECTION` | Includes a connection in the rack: `{"mode": "off"}`, `{"mode": "direct"}` or `{"mode": "draft"}`, the mode its tools start at. For a connection already in the rack it sets that mode again. |
| `GET /api/v1/namespaces/~/racks/NAME/connections/CONNECTION` | A connection as the rack has it, with its tools and their modes there. `q`, `state`, `limit` and `offset` choose which tools. 404 when the rack does not include it. |
| `DELETE /api/v1/namespaces/~/racks/NAME/connections/CONNECTION` | Takes the connection out of the rack, and forgets the modes set for its tools there. |
| `GET /api/v1/namespaces/~/racks/NAME/connections/CONNECTION/tools/ID/rule` | The [rule](connections.md#rules) of a tool in the rack: its `versions`, newest first, each with whether it is `live`, and your own working copy as `edit`, with a `problem` when it could not be submitted as it is. |
| `PUT /api/v1/namespaces/~/racks/NAME/connections/CONNECTION/tools/ID/rule/edit` | Keeps `{"rule": "..."}` as your working copy, and answers how it stands: `problem` when it could not be submitted, and otherwise `tidy`, the rule in the standard layout, and `unlisted`, the arguments it reads that the tool does not list. An empty rule takes the working copy away. No call reads a working copy. Needs a credential that manages. |
| `POST /api/v1/namespaces/~/racks/NAME/connections/CONNECTION/tools/ID/rule/versions` | Submits `{"rule": "..."}` as the tool's next version and answers it with its `version` number, 201. A rule that cannot be used is refused with 422 and says why. No call reads the version until the tool is set to it. Needs a credential that manages. |
| `GET /api/v1/namespaces/~/racks/NAME/raises` | The [raises](raises.md) that are live in the rack: each tool, by the name an agent sees, `until` when, and who granted it. |
| `POST /api/v1/namespaces/~/racks/NAME/raises` | Raises tools: `{"tools": ["notes__write"], "for": 1800}`. `for` is seconds, from 60 to 28800, and thirty minutes when left out. A tool must be offered in the rack as draft or custom; when one named cannot be raised, none is. Answers the rack's live raises. Needs a credential that manages. A server whose `capabilities` include `raises` has these requests. |
| `DELETE /api/v1/namespaces/~/racks/NAME/raises?tool=notes__write` | Ends the raises of the tools named, each by a `tool` in the query: `?tool=notes__write&tool=notes__delete` ends both in one step. Without a `tool` it ends every raise in the rack. A tool that is not raised is no error. Answers `{"ended": 1}`. Needs a credential that manages. |
| `DELETE /api/v1/namespaces/~/racks/NAME` | Removes the rack and revokes the tokens made for it. `default` cannot be removed. |

Add a connection to a server by its address:

```sh
curl -sS https://mcp.example.com/api/v1/namespaces/~/connections \
  -H "Authorization: Bearer $TOOLRACK_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name": "notes", "address": "https://notes.example.com/mcp",
       "credential": {"kind": "bearer", "value": "..."}}'
```

To add a server the relay of one of your machines offers, send `{"name": ..., "relay": ..., "server": ...}` instead. To add a connection somebody published, send `{"name": ..., "published": "@pat/notes"}`; it is then of kind `shared`, its `source` names the published one, and `paused` says publishing is turned off on the server. A project's servers are not added: its file declares them.

To add a hosted connection, send `{"name": ..., "connector": ...}` with the name of a hosted service the namespace lists. Its account is then set up a step at a time. Each answer is a setup document: a `state` (`needed`, `waiting`, `ready`, `failed`, `off` when the hosted service is not turned on for you, `unreachable` when its service did not answer), a `message`, things to `show`, a `form` to fill, and `actions` to choose from. All of its text is the hosted service's own. A picture arrives as a PNG in base64. Reading where a setup stands needs only a credential that reads; taking a step manages.

A tool of a hosted connection carries `allowed`, which is false for a tool that belongs to a `feature` not turned on for you. Such a tool is never `offered`, whatever its mode.

A credential you send is sealed and never sent back. An answer says only whether a connection has one.

### Deciding about tools

Every tool in an answer carries an `id` and a `hash`. The hash names the definition you were shown. Send both back with a decision:

```json
{
  "modes":  [{"tool": 12, "hash": "f644...", "mode": "direct"}],
  "accept": [{"tool": 15, "hash": "6c9c..."}]
}
```

Modes are set in the rack `"rack"` names, and in `default` without it:

```json
{"rack": "review", "modes": [{"tool": 12, "hash": "f644...", "mode": "direct"}]}
```

A tool's `mode` is the mode a call to it meets in the rack: `off`, `direct`, `draft` or `custom`. A custom tool carries its `rule`. Set one with `{"tool": 12, "hash": "f644...", "mode": "custom", "rule": "args.environment == \"devel\""}`: see [rules](connections.md#rules). A rule that cannot be used is refused with 422 and says why. A rule sent this way becomes a version of the tool's rule, unless it is the newest one already. To use a rule that was submitted before, name it in place of `rule`: `"version": 2`. Its `setting` is what you set for the tool itself: one of those, or `inherit` when it follows its connection's starting mode. Send `"mode": "inherit"` to take a tool's own setting away. `late` is true for a tool the server added after the starting mode was set: it is off until you set it, or set the starting mode again. Setting a tool's mode in a rack that does not include its connection includes it, with every other tool off.

Accepting a definition is of the tool, in every rack. The answer says how many modes were set and how many decisions were left alone as `stale`. A decision is stale when the tool's definition changed after you read it: what you read is not what would be turned on. Read the connection again and decide about what is there now.

### Paging through calls

An answer with more calls after it has a `next`. Send it back as `after` to get the next page:

```
GET /api/v1/namespaces/~/calls?after=MjAyNi0x...
```

Nothing of a call's arguments or result is kept, so a call's record holds neither. A call with the outcome `drafted` was made to a draft tool and not run. A call that was a step of a draft carries the draft's id as `draft`.

### Drafts

A draft's `state` is `open`, `applying`, `applied` or `discarded`, and its `version` counts the changes its agent made. Each step has an `id`, the `tool` and `arguments` it would call with, the tool's `mode` now, and a `problem` when it would not run if you applied now.

Apply names the version you read and the steps to run:

```json
{"version": 4, "steps": [31, 32]}
```

Steps you do not name are skipped. A version that is no longer the draft's is refused with 422: read the draft again. Apply answers as soon as the draft is taken. Read the draft until its `state` is `applied` to see how each step went: `ok`, `tool_error`, `failed` for one that did not run or whose server could not be reached, `skipped`, or `unknown` for one that was sent and got no recorded answer, which may or may not have run. A step that ran carries its server's `result`.

A draft's title, summary, arguments and results are text an agent or a server wrote. Treat them as data.

Reading drafts needs a credential that reads. Applying, sending back and discarding need one that manages. A server whose `capabilities` include `drafts` has these requests.

## Your account

| Request | What it does |
| --- | --- |
| `GET /api/v1/account` | Who you are, where you are signed in, and your tokens. |
| `GET /api/v1/account/tokens` | Your tokens that still work, the newest first, as `{"tokens": [...]}`. Never a token itself. |
| `POST /api/v1/account/tokens` | Makes an access token. `expires_in` is in seconds; leave it out for one that does not expire. `"manage": true` lets it manage. `"rack"` names the rack it is for, `default` without it: a rack of your own namespace by its name, or one you may use in a shared namespace by its address, `"@team/review"`. A token that manages is held to no rack, so one with a `"rack"` other than your own `default` is refused with status 422. |
| `DELETE /api/v1/account/tokens/ID` | Revokes a token. The `id` is in the list and in the answer to making one. |
| `POST /api/v1/account/sign-ins` | Approves or denies a `toolrack login` that shows a code: `{"user_code": "ABCD-EFGH", "approve": true}`. |
| `DELETE /api/v1/account/sign-ins/ID` | Signs a machine out. |
| `DELETE /api/v1/account/sessions` | Signs your other browsers out. |
| `PUT /api/v1/account/password` | Changes your password: `{"current": "...", "new": "..."}`. |

The answer to making a token is the only one that ever holds the token itself, as `secret`. Keep it then.

The three token requests need a sign-in or a token that may manage. Every other request here needs a sign-in.

`GET /api/v1/whoami` works with any credential and says who it acts as, whether it may manage, and for a token the rack it was made for. `DELETE /api/v1/credential` ends the credential the request presents.

## Published connections

These answer anybody, with a credential or without one. While an administrator has publishing turned off, both are 404.

| Request | What it does |
| --- | --- |
| `GET /api/v1/public/connections` | The published connections, with how many match: each one's `address` (`@pat/notes`), `publisher`, `name`, `description`, when it was `published_at`, whether its server is `relayed` on its publisher's machine and `online`, and how many `tools`. `q`, `limit` and `offset` choose which. |
| `GET /api/v1/public/connections/PUBLISHER/NAME` | One of them as `connection`, with its `tools` and how many match as `total`: each tool's `name`, `title`, `description`, and whether its server says it only reads. `q`, `limit` and `offset` choose which tools. |

Neither says where a server is or how it signs in.

## Administrators

| Request | What it does |
| --- | --- |
| `GET /api/v1/admin` | Totals for the whole service. They name no person and no tool. |
| `GET /api/v1/admin/sharing` | Who may make shared namespaces: `people_may_make`, `most_per_person`, and how many `namespaces` there are. It names none of them. |
| `PUT /api/v1/admin/sharing` | Decides it: `{"people_may_make": true, "most_per_person": 10}`. The number is from 1 to 1000. |
| `GET /api/v1/admin/publishing` | Whether people may publish connections, `people_may_publish`, and how many are `published`. It names none of them. |
| `PUT /api/v1/admin/publishing` | Decides it: `{"people_may_publish": true}`. Turned off, nothing published is listed or served, and nothing is unpublished. |
| `GET /api/v1/admin/users` | Accounts, with how many match. `q`, `role`, `limit` and `offset` choose which. |
| `POST /api/v1/admin/users` | Creates an account. |
| `GET /api/v1/admin/users/ID` | One account, its machines and its tokens. |
| `PATCH /api/v1/admin/users/ID` | Changes an account: any of `admin`, `disabled` and `password`. The answer is the account as it then stands. |
| `DELETE /api/v1/admin/users/ID/credentials` | Ends every sign-in and token of an account. |
| `DELETE /api/v1/admin/users/ID/tokens/TOKEN` | Revokes one token of an account. |
| `DELETE /api/v1/admin/users/ID/sign-ins/SIGNIN` | Signs one machine of an account out. |

An administrator runs the service and is outside everyone else's namespace like anyone: another person's connections, tools and calls are not found, and neither is a shared namespace they made for someone else.

## When a request fails

The answer is JSON with a fixed name to decide by and a sentence to show:

```json
{"error": "refused", "message": "This sign-in may not do that. ..."}
```

| Status | `error` | What it means |
| --- | --- | --- |
| 401 | `not_signed_in` | The request has no credential, or one that is not valid. |
| 403 | `refused` | The credential may not do this. |
| 404 | `not_found` | There is no such thing, or it is not yours to know about. The two get the same answer. |
| 422 | `invalid` | What you sent cannot be used. The message says why. |
| 429 | `busy` | Too many attempts. Try again later. |
| 500 | `internal` | The server failed. The reason is in its log and not in the answer. |

A request body is JSON, at most 64 KB, and a field the API does not know is an error.
