# Connecting an agent

An agent reaches your tools through toolrack. It sees the tools you set to direct under [Connections](connections.md), from all your connections at once, and nothing else. Each tool is named after its connection: the tool `search` of the connection `notes` is `notes__search`.

There are two ways to connect. Both act as you.

## Over HTTP

For an agent that connects to MCP servers by address. Give it:

- the address `https://mcp.example.com/api/v1/mcp`, with your server's address in place of the example;
- an [access token](users.md#access-tokens), sent as a bearer token.

Create the token on your **Account** page. The **Overview** page shows the address for your server. Many agents take both in a configuration like this:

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

## What an agent can and cannot do

An agent can list and call your direct tools.

An agent cannot add a connection, run a relay, read or replace a credential, change a tool's mode, or accept a changed tool. What it asks through the MCP endpoint lists and calls tools and nothing else, whatever its access token may do. Those changes are yours to make: in a browser, or from a program through the [REST API](api.md) with your command line's sign-in or a token you made to manage. Give an agent a token that reads and calls, which is what a token is unless you choose otherwise.

Changes take effect on the agent's next request. A tool you hide is gone from the next list, and a call to it is refused. Revoke the access token, or sign out the machine an agent's `toolrack mcp` runs on, and the agent is refused at once.

## When something does not work

| What the agent reports                                | What to do                                                                 |
| ----------------------------------------------------- | -------------------------------------------------------------------------- |
| No tools                                              | Set the tools you want to **direct** on the connection's page.              |
| A tool it used before is gone                         | The server changed the tool, or stopped offering it. Open the connection's page. |
| `toolrack is not signed in`                           | Run `toolrack login`, or create a new access token.                         |
| `does not offer "gateway"`                            | The server is older than this feature. Upgrade `toolrackd`.                 |
| `toolrack could not reach this tool's server`         | The connection's server is down or its credential stopped working. Press **List tools again** to see which. |
| `This tool's server refused the call`                 | The server answered, and would not run the call. Most often the arguments are not what the tool expects. |
| `This tool's server did not answer in time`           | The call took longer than 50 seconds. It may still have run.                |
| `the relay there is not connected`                    | The tool is on your own machine, and `toolrack relay` is not running there, or its server is down. See [The relay](relay.md). |
