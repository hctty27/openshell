# External MCP (experimental)

External MCP is disabled by default. OpenShell loads an optional user-owned
`mcp.json` next to its existing `state.db` when an independent AI task starts.
On Windows the normal location is `%APPDATA%\OpenShell\mcp.json`. The configuration
is a task-local snapshot. Start a new task after changing or removing it.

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

- Streamable HTTP JSON or SSE responses; legacy protocol revisions 2025-11-25
  and 2025-06-18; initialize, tools/list, tools/call and best-effort session close.
- Each discovery or invocation has its own MCP session; no persistent subscriptions,
  server-initiated callbacks, sampling, elicitation, resources, prompts or images.
- Up to 8 servers, 64 allowlisted tools per server, 4 discovery pages, 16 KiB
  arguments, 256 KiB RPC response, 32 KiB model-facing result.
- Text and structured results are untrusted. External tool semantics cannot be
  verified by OpenShell; a server can perform actions beyond its tool description.
- No automatic retry on an unconfirmed invocation. A transport error does not
  establish whether an external operation executed.
- No stdio, OAuth browser flow, GUI configuration, dynamic per-tool model schemas,
  local JSON Schema validation beyond bounded object arguments, or standalone
  MCP-only chat in this increment.
