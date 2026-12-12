# Hosted connections and hosted services

A **hosted connection** reaches an account of yours somewhere through a service the server's operator runs. You do not enter an address or a token: you add the connection, then sign in on its page. Once the account works, the connection has tools like any other, and you choose which your agents may call. See [Connections and tools](connections.md).

A **hosted service** is the program behind a hosted connection. It is a separate program from `toolrackd`. It holds what the integration needs (a session, a cache, a database of its own) and speaks one small protocol to toolrackd. toolrackd knows nothing else about it, so a new integration is a new service and no change to toolrack.

This page is for two readers: an operator who runs a hosted service, and a developer who writes one.

In the configuration, in the protocol and in an extension's code a hosted service is called a connector, which is the older word for it. The names below that say `CONNECTOR` or `connector` are those.

## Using a hosted connection

Open **Connections**. The hosted services this server offers, and that you have not added yet, are at the foot of your list under **Available to add**, each with what the service says it is. The **Hosted service** tab shows only them and your hosted connections.

1. Press **Add**. Read what the dialog says: it is the service's own warning about what the connection does and what it costs you. Name the connection and confirm.
2. On the connection's page, follow **Account**. The service says what it needs: a form to fill, a code to type somewhere else, or a picture to scan. While it waits for you, that part of the page checks again by itself.
3. When the account is ready, its tools are listed. Include the connection in a [rack](connections.md#racks) and turn on the tools your agents may call. If the service does not serve the tools, the connection's state is **unreachable**: press **List tools again** once the service answers.

A hosted connection belongs to you alone, like every connection, and you can have one for each hosted service. Removing it tells the service to sign the account out and to erase what it holds for you. If the service does not answer, the connection is kept and the page says so: nothing is reported as erased until the service has been told.

A tool that reads **turned off** belongs to a part of the service the administrator has not turned on for you. No agent of yours is offered it, whatever its mode. When the whole service is turned off for you, the connection stays on your page so that you can remove it, and none of its tools are offered.

## Running a hosted service

Name each service to `toolrackd` with two variables. `NAME` becomes the service's name: `TOOLRACK_CONNECTOR_MY_SERVICE_URL` names the service `my-service`.

| Variable | Meaning |
| --- | --- |
| `TOOLRACK_CONNECTOR_NAME_URL` | The service's address, such as `http://connector.example.internal:8700`. |
| `TOOLRACK_CONNECTOR_NAME_SECRET` | A secret toolrackd presents to the service on every request. Also has a `_FILE` form. Make it long and random, and give the same value to the service. |

Both are needed. A service with only one of them stops `toolrackd serve` at start, and so does an address that is not an `http` or `https` URL.

- The address is yours, so it may be a private one: `TOOLRACK_UPSTREAM_ALLOW` does not apply to it. toolrackd follows no redirect from it.
- Keep the service off the public network. It is reached by toolrackd and by nothing else: no browser and no agent talks to it.
- Use `https`, or a network only the two programs share. The secret and everything the service returns travel on that connection.
- A service's name cannot change once people have added it. Their connections name it.
- When you remove a service from the configuration, the connections that use it stay, their tools cannot be called, and their owners can remove them. toolrackd cannot tell a service it no longer knows of to erase anything, so erase the service's data yourself.

Without an extension, every hosted service you configure is offered to every person on the server.

## The protocol

Every request carries `Authorization: Bearer SECRET`. A service refuses a request without it.

An **account** is one person's use of the service. toolrackd names it with a random key of 32 hexadecimal characters and never tells the service whose it is. A service knows accounts and nothing about toolrack's users.

| Request | What the service does |
| --- | --- |
| `GET /v1/connector` | Says what it is. |
| `PUT /v1/accounts/KEY` | Makes the account if it is not there. It answers `204` either way. |
| `GET /v1/accounts/KEY/setup` | Says where the account's setup stands. `404` for an account it does not have. |
| `POST /v1/accounts/KEY/setup` | Takes one step of the setup, and says where it then stands. |
| `DELETE /v1/accounts/KEY` | Signs the account out and erases everything held for it. `204`, also for an account it does not have. |
| `/v1/accounts/KEY/mcp` | The account's tools: an MCP server over streamable HTTP. |

A JSON answer is at most 512 KB. toolrackd waits 10 seconds for one.

When a service answers `404` for an account's setup, toolrackd makes the account again and asks once more. A service that lost its storage therefore starts each person over, and nothing else breaks.

### What the service is

```json
{
  "title": "Example notes",
  "summary": "Reads and writes the notes of your Example account.",
  "warning": "This signs in as you. Anything an agent does through it is done in your name.",
  "features": [
    {"name": "write", "title": "Writing", "summary": "Lets an agent change notes.", "tools": ["create_note", "delete_note"]}
  ]
}
```

`warning` is shown to a person before they add the connection. Say there what they would want to know first: what the service can read, what it keeps, and any risk to their account.

A **feature** is a part of the service that can be allowed apart from the rest. It names the tools it covers. A tool no feature names needs only the service. A feature's name is lower-case letters and digits in groups joined by single hyphens. There can be up to 16.

toolrackd keeps this answer for a minute. It asks again when it lists an account's tools, so a tool is never stored without the feature it belongs to.

### Where a setup stands

```json
{
  "state": "waiting",
  "message": "Open the app on your phone and approve this device.",
  "show": [
    {"kind": "code", "label": "Enter this code", "text": "ABCD-1234"},
    {"kind": "image", "label": "Or scan this", "data": "iVBORw0KGgo..."}
  ],
  "actions": [{"name": "cancel", "label": "Cancel"}],
  "refresh_seconds": 3
}
```

| Field | Meaning |
| --- | --- |
| `state` | `needed`: the person has something to do. `waiting`: the service waits, for the person or for the far side. `ready`: the account works. `failed`: it does not, and `message` says why and what to do. |
| `message` | One or two sentences for the person. |
| `show` | Up to 8 things to show. `kind` is `text`, `code` (something to type or copy, at most 120 bytes), or `image` (a PNG in base64, at most 256 KB). |
| `form` | Fields to fill: `{"action": "sign-in", "submit": "Sign in", "fields": [{"name": "phone", "label": "Phone number", "kind": "tel", "hint": "...", "required": true}]}`. `kind` is `text` or `tel`. |
| `actions` | Buttons: `{"name": "sign-out", "label": "Sign out", "confirm": "...", "danger": true}`. With `confirm`, the person is asked first, in those words. |
| `refresh_seconds` | How soon the page asks again, between 2 and 60. Leave it out when nothing will change by itself. It is ignored while there is a form: a page that replaces itself would take what the person is typing. |

A step is `POST`ed as `{"action": "sign-in", "fields": {"phone": "..."}}`. The action is one the document offered, and the fields are the form's, each at most 256 characters. The names of actions and fields follow the same form as a feature's name.

Everything in these two documents is shown to a person as text and nothing else. A picture must be a PNG. It carries its own background: draw a code to scan dark on light, with its quiet zone, because the page around it may be dark. Text is cut to 2,000 bytes and a label to 120. What does not fit the protocol is left out.

A picture can be a code that signs something in, so toolrackd keeps none: it asks the service again when the browser asks for it.

When a step leaves the account `waiting`, toolrackd asks every few seconds, for up to ten minutes, whether it has become `ready`, and lists the tools when it has. The person does not have to keep the page open.

### The tools

`/v1/accounts/KEY/mcp` is an ordinary MCP server for that one account. toolrackd lists its tools, stores their definitions, holds back one whose definition changes until its owner accepts it, and forwards calls, exactly as for a server reached by its address. Answer a request for an account that is not `ready` with an error status.

A service does not check who is calling beyond the secret: toolrackd has already decided that this person may call this tool. Limits that belong to the integration, such as how often something may be sent, are the service's own to keep, and it says so in the tool's result when one is reached.

## Trying it

The repository has a hosted service that signs in to nothing:

```sh
go run ./internal/gateway/mcptest/cmd/mcptest -connector -addr 127.0.0.1:9091 -secret example-secret
```

Start `toolrackd` with `TOOLRACK_CONNECTOR_TEST_URL=http://127.0.0.1:9091` and `TOOLRACK_CONNECTOR_TEST_SECRET=example-secret`, and add **Test connector** from the Connections page.

## Deciding who may use a hosted service

A build of `toolrackd` with extensions can say, for each person, whether they may use a hosted service and which of its features. An extension registers one function from `Init`:

```go
func (e *ext) Init(ctx context.Context, env daemon.Env) error {
    return env.Connectors.Decide(func(ctx context.Context, userID int64, connector string) (daemon.ConnectorAccess, error) {
        return daemon.ConnectorAccess{Use: e.allowed(userID, connector), Features: e.features(userID, connector)}, nil
    })
}
```

toolrackd asks it whenever a person is shown a hosted service, adds a connection to one, or an agent of theirs lists or calls a tool that comes from one. It keeps no answer between requests, so a change takes effect at once, and the function should answer from memory. A person who is not allowed a service is not shown it and is answered as if it were not configured. `env.Connectors.List` returns the configured services with their features, and `env.People` looks an account up by id or by username.
