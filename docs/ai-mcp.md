# External MCP (experimental)

External MCP is disabled by default. Manage servers in Settings → AI → MCP, or edit the optional user-owned
`mcp.json` next to its existing `state.db` when an independent AI task starts.
On Windows the normal location is `%APPDATA%\OpenShell\mcp.json`. The configuration
is a task-local snapshot. Stop active AI tasks before saving through the UI. Start a new task after changing or removing it.

Example (replace the endpoint and tool names with those documented by a server
you trust):

```json
{
  "servers": [
    {
      "id": "example",
      "enabled": true,
      "url": "https://mcp.example.com/mcp",
      "tokenEnv": "OPENSHELL_EXAMPLE_MCP_TOKEN",
      "allowedTools": ["lookup"]
    }
  ]
}
```

`tokenEnv` is optional. If used, set that environment variable before launching
OpenShell. Do not embed credentials in URLs or configuration. HTTPS is required
except for loopback HTTP. Redirects and environment HTTP proxies are disabled for
this transport. Tool names must be explicitly allowlisted; there is no wildcard.

In the global AI assistant, use an existing independent SSH task and ask to list
configured MCP servers, discover their tools, or call a specific tool. Discovery
and invocation require approval, even in automatic execution mode. The approval
displays the external endpoint, tool name and normalized outbound arguments.
Never approve sending secrets or private server data to an untrusted destination.

## Scope of this implementation

- Streamable HTTP JSON or SSE and local stdio via official Go SDK v1.9.0.
  Legacy protocol revisions 2025-11-25 (default) and 2025-06-18;
  HTTP also supports opt-in 2026-07-28 stateless negotiation. Select the protocol
  in Settings → AI → MCP. Tools/list, tools/call and best-effort session close.
- Each discovery or invocation has its own MCP session; no persistent subscriptions,
  server-initiated callbacks, sampling, elicitation, resources, prompts or images.
- Up to 8 servers, 64 allowlisted tools per server, 4 discovery pages, 16 KiB
  arguments, 256 KiB RPC response, 32 KiB model-facing result.
- Text and structured results are untrusted. External tool semantics cannot be
  verified by OpenShell; a server can perform actions beyond its tool description.
- No automatic retry on an unconfirmed invocation. A transport error does not
  establish whether an external operation executed.
- No OAuth browser flow, dynamic per-tool model schemas,
  local JSON Schema validation beyond bounded object arguments, or standalone
  MCP-only chat in this increment.

## Local stdio

Select stdio in the MCP settings tab, or configure a server with:

```json
{
  "servers": [
    {
      "id": "local",
      "enabled": false,
      "transport": "stdio",
      "command": "C:\\Tools\\server.exe",
      "args": ["--stdio"],
      "env": ["MY_SERVER_TOKEN"],
      "allowedTools": ["lookup"]
    }
  ]
}
```

Use an absolute executable path (Windows requires .exe). Arguments are passed
as a string array without automatic shell interpolation; do not store secrets
in them. Only a small OS environment baseline and explicitly listed environment
variable names are inherited. Test Connection explicitly launches the configured
program and discovers allowlisted tools, without invoking a tool. The local
program runs with the desktop user's privileges, not in a sandbox. It can read
files, make network requests, or create child processes; cleanup of descendants
is not guaranteed. Only configure and test software you trust.

Each discovery/call uses a fresh local process or HTTP session. The settings
panel supports add/edit/remove, enable/disable, save, and manual connection test.
The runtime uses the official Go SDK v1.9.0 for both transports. OpenShell
keeps its own allowlists, approval policy, bounded response handling and local
executable restrictions. The previous protocol implementation remains for
legacy regression fixtures during migration. OAuth is not enabled yet; HTTP
still uses optional bearer tokens from named environment variables.

