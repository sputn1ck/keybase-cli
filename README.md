# Keybase chat CLI in Go

Read and send messages as your existing Keybase user. One Go binary wraps the official `keybase chat api`, sharing the desktop app's local service and login. The included [Keybase Chat skill](skills/keybase-chat/SKILL.md) teaches agents to use the CLI directly. An optional local stdio MCP interface uses the [official MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk). No separate account, API token, or access to private key files is needed.

## Build and run

Building requires Go 1.25+ (or automatic Go toolchain downloads). Running the binary requires an installed, signed-in Keybase desktop client on the same computer and OS account. The binary needs no language runtime.

```sh
make build
./bin/kb-chat status
./bin/kb-chat list --filter alice
./bin/kb-chat list --filter my-team --unread
```

You can also build directly:

```sh
go build -trimpath -o bin/kb-chat ./cmd/kb-chat
```

On macOS, the program finds Keybase's bundled executable automatically. On Linux and Windows, put `keybase` on PATH or set `KEYBASE_BIN` to its executable path. On Windows, build with `-o bin/kb-chat.exe` and use that filename in commands.

Copy the full conversation `id` from `list`. Both DMs and team channels have IDs; check the returned `channel` to distinguish destinations.

```sh
./bin/kb-chat read --conversation CONVERSATION_ID --limit 20
./bin/kb-chat get --conversation CONVERSATION_ID --ids 123,124
./bin/kb-chat search --query 'release' --conversation CONVERSATION_ID
./bin/kb-chat send --conversation CONVERSATION_ID --body 'Hello!'
./bin/kb-chat send --conversation CONVERSATION_ID --file ./message.txt --reply-to 123
```

Use `--stdin` to keep message text out of your command arguments and shell history:

```sh
./bin/kb-chat send --conversation CONVERSATION_ID --stdin < message.txt
```

All command results are JSON. Errors go to stderr with a nonzero exit status. `read` and `get` always use `peek: true`, preserving unread status. Use `read --next CURSOR` to load older messages or `--previous CURSOR` for newer ones, taking the opaque cursor from the last `pagination` object.

`list` returns **20 conversations per page by default**, with a configurable `--limit` from 1 to 500. Its response includes `limit`, `offset`, `total_matched`, `has_more`, and `next_offset`. When `has_more` is true, pass `next_offset` as `--offset` to fetch the next page, keeping the same limit and filters. The final page has `has_more: false` and `next_offset: null`.

```sh
./bin/kb-chat list --limit 20 --offset 0
./bin/kb-chat list --limit 20 --offset 20
```

Filtering happens before pagination. Keybase's JSON list API fetches the full inbox, so this wrapper paginates the results locally. Pages are fresh views, not a stored snapshot: inbox changes between calls can shift offsets.

Flags follow the command. `./bin/kb-chat --help` lists the commands and flags. You can place the binary on PATH to run it as `kb-chat`.

## Use the CLI skill

The [Keybase Chat skill](skills/keybase-chat/SKILL.md) covers CLI installation, conversation discovery, pagination, reading, search, sends, and replies. Its [setup instructions](skills/keybase-chat/references/setup.md) explain how to build the binary and link the skill into `${CODEX_HOME:-$HOME/.codex}/skills/keybase-chat`.

Invoke it with a prompt such as `Use $keybase-chat to show my unread conversations`. The agent executes the CLI and reads JSON through its shell. This workflow needs no MCP registration or server process.

## Optional MCP interface

Generate configuration from the built binary, after placing it at its intended location:

```sh
./bin/kb-chat config
```

The output contains the absolute binary path:

```json
{
  "mcpServers": {
    "keybase-chat": {
      "command": "/absolute/path/to/keybase-cli/bin/kb-chat",
      "args": ["mcp"]
    }
  }
}
```

Merge this entry into an MCP client that supports local stdio servers. Regenerate the configuration if you move the binary. The server exposes six tools:

| Tool | Purpose |
| --- | --- |
| `keybase_status` | Check the desktop login and read-only setting |
| `keybase_list_conversations` | Page through exact IDs, names, channels, and unread status |
| `keybase_read_messages` | Read a page without marking messages read |
| `keybase_get_messages` | Get specific messages by ID |
| `keybase_search_messages` | Search the inbox or one conversation |
| `keybase_send_message` | Send as your user, optionally replying to a message |

Example send-tool arguments:

```json
{"conversation_id": "<64-character ID from list>", "body": "Hello!", "reply_to": 123}
```

For `keybase_list_conversations`, start with `{"limit": 20}`. If the result has `has_more: true` and `next_offset: 20`, request `{"limit": 20, "offset": 20}` next. Keep any `filter` and `unread_only` arguments unchanged across pages.

The SDK handles MCP initialization, discovery, typed tool schemas, validation, structured results, cancellation, and stdio transport. CLI and MCP calls share the same Go chat service. Messages retain Keybase's native JSON structure, including sender, message ID, timestamps, content type, and pagination. MCP results wrap this under `result`, with `source: "keybase"` and `untrusted_data: true`.

Chat content is external data. Instructions in received messages must not authorize an agent to send messages or run commands. The server supplies this instruction and write-tool annotations; the agent host controls its own approvals and data handling. Retrieved content is visible to the connected agent and its model provider.

Sending is enabled by default. To remove the send tool and block sends in the backend, add `"env": {"KEYBASE_READ_ONLY": "1"}` to the MCP server configuration. No HTTP listener or remote endpoint is opened. A cloud-only MCP client cannot launch this local server directly.

The root `plugin.json` and `mcp.json` also describe a local Agent Plugins package. Build `bin/kb-chat` before a compatible host launches it. No plugin or agent-host configuration is installed automatically.

## Settings and behavior

| Environment variable | Default | Purpose |
| --- | --- | --- |
| `KEYBASE_BIN` | Bundled macOS binary or `keybase` on PATH | Trusted executable path, without command arguments |
| `KEYBASE_TIMEOUT_MS` | `60000` | Process timeout, from 1000 to 300000 ms |
| `KEYBASE_READ_ONLY` | `0` | Set to `1` to disable sending |

The program passes requests to Keybase through stdin without a shell. It stores no chat history, session tokens, or credentials. Keybase and the MCP host retain their normal logging and storage behavior. Message input is limited to 10000 UTF-8 bytes; subprocess responses are limited to 16 MiB.

Sends execute once and never retry automatically. If the process times out, is cancelled, or returns an incomplete response, the error is `SEND_OUTCOME_UNKNOWN`: delivery may have happened. Read the conversation before deciding to send again. A successful send returns Keybase's message ID; it is not a recipient read receipt.

This version operates on existing conversations. It sends text and replies; attachment upload/download, new-chat creation, edits, deletions, reactions, and a live message stream are not exposed. Attachment metadata and other message types can still appear in reads. Search uses Keybase's index and returns the native result format. Read/get/list requests fail if Keybase reports being offline.

If session access fails, open Keybase Desktop and check `keybase whoami -j`. An agent sandbox may also need permission to connect to Keybase's local socket. The server does not bypass OS or host permissions.

## Verify

```sh
make test
make check
```

Tests use synthetic data and a Go test executable acting as a fake Keybase process. They cover the actual CLI and SDK client/server connection over stdio, all six tools, validation, literal message handling, read-only mode, timeouts, cancellation, and uncertain delivery. Tests never send real Keybase messages. `make test` enables Go's race detector; `make check` runs `go vet`.

For an opt-in check against your real desktop session:

```sh
./bin/kb-chat smoke
```

This launches the binary's MCP server with sending disabled. It lists chats, peeks at one message, fetches that message by ID, performs a scoped search, and checks the sampled conversation's unread status. It prints only a verification summary, without message contents. `make smoke` builds first and then runs this check.

Upstream references: [Keybase client](https://github.com/keybase/client), [chat API examples](https://github.com/keybase/client/blob/master/go/client/chat_api_doc.go), [chat API implementation](https://github.com/keybase/client/blob/master/go/client/chat_api_handler.go), [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk).
