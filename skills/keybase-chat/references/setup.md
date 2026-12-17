# Install the CLI and this skill

## Prerequisites and source

Use the same computer and OS account as the user's installed, signed-in Keybase Desktop. Building the CLI needs Go 1.25+ or Go's automatic toolchain downloads. The resulting binary has no language-runtime dependency.

This skill ships at `<checkout>/skills/keybase-chat`. Resolve symlinks to find its real directory; the checkout root is two directories above that directory. If the skill was copied elsewhere, locate the user's Keybase CLI checkout rather than assuming a GitHub repository exists. On the original development machine it is `/Users/kon/projects/keybase-cli`.

## Build and install the CLI

From the checkout root:

```sh
go build -trimpath -o bin/kb-chat ./cmd/kb-chat
./bin/kb-chat --help
./bin/kb-chat status
```

Use the resulting binary by its absolute path, or install it into Go's configured binary directory:

```sh
go install ./cmd/kb-chat
```

`go install` writes to `GOBIN` when configured, otherwise the `bin` directory under `go env GOPATH`. Invoke the full path if that directory is not on the agent's PATH. Do not edit shell startup files just to make it discoverable.

On Windows, build with `-o bin/kb-chat.exe` and use that filename. Keybase's macOS app binary is detected automatically. Other installations need `keybase` on PATH or `KEYBASE_BIN` set to its full executable path, without extra arguments.

If status fails, check Keybase Desktop's login and whether the shell's sandbox can access its local service. Follow the host's permission mechanism when needed. Do not work around it by copying credentials or changing the Keybase session.

## Register the skill

For a local Codex installation, link the source skill into `${CODEX_HOME:-$HOME/.codex}/skills/keybase-chat`. From the checkout root, if that destination is absent:

```sh
keybase_skill_source="$(pwd)/skills/keybase-chat"
keybase_skill_home="${CODEX_HOME:-$HOME/.codex}/skills"
mkdir -p "$keybase_skill_home"
ln -s "$keybase_skill_source" "$keybase_skill_home/keybase-chat"
```

If the destination already points to this source, leave it in place. Preserve an existing unrelated skill instead of overwriting it. A symlink keeps the installed skill current with checkout edits; keep the checkout at that location. Hosts that cannot follow symlinks can use a copy of the entire `keybase-chat` skill directory, including `references` and `agents`.

Use `$keybase-chat` in a prompt, for example:

- “Use $keybase-chat to show my unread conversations.”
- “Use $keybase-chat to find Alice's latest message about the release.”
- “Use $keybase-chat to send Alice: I'll review it this afternoon.”

Automatic skill selection remains enabled. If the skill does not appear in the current chat, refresh/restart the host or start a new chat. No MCP configuration is required for this workflow.

## Settings

| Variable | Meaning |
| --- | --- |
| `KEYBASE_BIN` | Trusted Keybase executable path; otherwise use the bundled macOS executable or PATH |
| `KEYBASE_TIMEOUT_MS` | Request timeout, default `60000`; valid range `1000` to `300000` |
| `KEYBASE_READ_ONLY` | `1` disables sending; `0` is the default |

For a harmless first check, run `kb-chat status` and `kb-chat list --limit 1`. These list metadata without marking messages read. Do not send a test message unless the user has supplied an authorized destination and content.
