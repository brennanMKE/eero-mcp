# Eero MCP Server: Claude Code Handoff

## Goal

Build a local MCP server in Go that lets Claude read and manage my eero mesh network. It wraps the unofficial eero cloud API through the `eero-go` library. It runs on my Mac (stdio transport) and is registered with Claude Code and Claude Desktop.

## Constraints and known facts

- eero has no official public API. The endpoints were reverse-engineered from the eero mobile app. Expect breakage when Amazon changes them, and keep the eero-specific code isolated behind one small interface.
- Library: `github.com/arvarik/eero-go/eero`. I checked v1.2.1 (MIT, March 2026). pkg.go.dev says that package path is **not in the module's latest version**, so first run `go list -m -versions github.com/arvarik/eero-go` and use the newest major version. If the API below has changed, adapt to it and note the differences in the README.
- Base URL in the library: `https://api-user.e2ro.com/2.2`.
- Use the latest stable Go and the official Go MCP SDK (`github.com/modelcontextprotocol/go-sdk`). Check its current version and API before writing code; don't rely on memory.

## eero-go API surface (v1.2.1, verified on pkg.go.dev)

- Client: `eero.NewClient() (*Client, error)`. It has a cookie jar. `client.SetSessionCookie(userToken string) error` restores a saved session.
- Services on the client: `Auth`, `Account`, `Network`, `Device`, `Profile`.
- Auth (two steps):
  - `Auth.Login(ctx, identifier string) (*LoginResponse, error)`: the identifier is an email or phone number, eero sends a code, and the response holds `UserToken`.
  - `Auth.Verify(ctx, verificationCode string) error`: activates the session.
- `Account.Get(ctx) (*Account, error)`: `Networks.Data[]` entries carry URLs like `/2.2/networks/12345`, which the other calls take.
- `Network.Get(ctx, networkURL) (*NetworkDetails, error)`: includes `Eeros` (`NetworkEeros{Count, Data []EeroNode}`). `EeroNode` has `Gateway`, `IsPrimaryNode`, `Status`, `State`, `Model`, `IPAddress`, `PowerInfo`.
- `Network.Reboot(ctx, networkURL) error`: reboots **all** eeros on the network. The library has no per-node reboot.
- `Device.List(ctx, networkURL) ([]Device, error)`.
- `Profile.List(ctx, networkURL) ([]Profile, error)`, `Profile.Pause(ctx, profileURL) error`, `Profile.Unpause(ctx, profileURL) error`. The profile URL looks like `/2.2/networks/12345/profiles/67890`.
- The library has **no per-device block or pause**. Pausing works only by profile.
- Errors: `*eero.APIError` with `HTTPStatusCode`, `Code`, `Message`, `ServerTime`, and `IsAuthError() bool`.

## Authentication flow

The MCP server must never prompt on stdin, because stdio is the MCP transport. Do login through a separate CLI subcommand:

```
eero-mcp login            # prompts for email/phone, then the code, then saves the token
eero-mcp serve            # runs the MCP server over stdio (default when no subcommand is given)
eero-mcp logout           # deletes the saved token
```

- Store the user token in the macOS Keychain (`github.com/zalando/go-keyring` or equivalent), service `eero-mcp`. Never write it to plain files or logs.
- On `serve`, load the token and call `SetSessionCookie`. If there's no token, or any call returns `IsAuthError()`, return a tool error that says: "Not logged in. Run `eero-mcp login` in a terminal."

## MCP tools

All tools take an optional `network` argument (network name or URL). If it's omitted and the account has exactly one network, use that one. If there are several, return an error that lists them.

Read-only:

| Tool | Does | Returns |
|---|---|---|
| `list_networks` | `Account.Get` | name, URL, status for each network |
| `network_status` | `Network.Get` | internet health, speed test result, update status, DNS/ad-block settings, eero count |
| `list_eeros` | `Network.Get` then `.Eeros.Data` | model, location/name, gateway or primary flag, status, IP |
| `list_devices` | `Device.List` | name/nickname, manufacturer, MAC, IP, connected state, which eero, connection type, profile. Support `connected_only` (default true) and `query` (substring match on name, MAC, or manufacturer). |
| `list_profiles` | `Profile.List` | name, URL, paused state, device count |

Write (each needs `confirm: true` in its args, or it returns a dry-run description of what it would do):

| Tool | Does |
|---|---|
| `pause_profile` | `Profile.Pause` by profile name or URL |
| `unpause_profile` | `Profile.Unpause` |
| `reboot_network` | `Network.Reboot`. The tool description must say it reboots every eero and drops the network for a few minutes. |

Keep tool output compact: return JSON with only the fields listed, not the raw API payloads. Device lists can be long.

## Project layout

```
eero-mcp/
  cmd/eero-mcp/main.go      # subcommands: login, serve, logout
  internal/eeroapi/         # thin interface over eero-go (the only package importing it)
  internal/tools/           # MCP tool handlers, depend on the eeroapi interface
  internal/auth/            # keychain load/save
  README.md
```

The `eeroapi` interface makes tool handlers testable with a fake, and it confines breakage to one package if the API changes.

## Testing

- Unit tests for tool handlers using a fake `eeroapi` implementation: network auto-selection, name matching, the confirm/dry-run gate, the auth-error message.
- One manual smoke test script (not run in CI) that logs in and calls each read-only tool against my real network.
- Do not call any write endpoint in automated tests.

## Registration

README should include:

- Claude Code: `claude mcp add eero -- /path/to/eero-mcp serve`
- Claude Desktop: the `claude_desktop_config.json` snippet with the binary path and `serve` arg.

## Out of scope for v1

- Per-device block or pause and per-node reboot (not in the library). If they're wanted later, capture the eero app's traffic to find the endpoints and add them in `eeroapi`.
- Guest network toggles, schedules, ad-block or DNS changes. Read-only display of those settings is fine.
- Remote or HTTP transport.

## Acceptance criteria

1. `eero-mcp login` completes the email/phone and code flow and stores the token in Keychain.
2. In Claude Code, "what's connected to my wifi right now?" calls `list_devices` and returns correct results.
3. "Pause the Kids profile" without confirmation returns a dry-run, and with confirmation actually pauses it in the eero app.
4. An expired token gives the clear "run eero-mcp login" error, not a stack trace.
5. `go vet` and the tests pass.
