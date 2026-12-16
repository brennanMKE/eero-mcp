# eero-mcp

A local stdio MCP server that lets Claude read and manage an eero mesh network, through the
unofficial eero cloud API (`github.com/arvarik/eero-go`).

> **Status:** implemented and unit-tested against a fake; not yet run against a real network
> (`login` and `scripts/smoke.sh` are manual). The spec is [docs/HANDOFF.md](docs/HANDOFF.md).

Built with Go 1.27, `github.com/arvarik/eero-go` v1.2.1, `github.com/modelcontextprotocol/go-sdk`
v1.9.1 and `github.com/zalando/go-keyring` v0.2.9 (Keychain service `eero-mcp`, account
`user_token`).

## Use

```sh
go build -o bin/eero-mcp ./cmd/eero-mcp
bin/eero-mcp login     # sign in once; the session goes to the macOS Keychain
bin/eero-mcp logout    # remove the saved session
```

`login` asks for the email or phone number of your eero account. What follows depends on
how that account signs in:

- **eero login** (email or phone with a code): eero sends a code, and you type it in.
- **Sign in with Amazon:** eero replies that it doesn't know the email, and `login` switches
  to Amazon's sign-in in your browser:
  1. Press Return. Amazon's sign-in page opens. Sign in with the Amazon account you use in the
     eero app. A password, a passkey or an existing Amazon sign-in all work. Only Amazon sees
     your credentials.
  2. Amazon then shows **"Sorry, we couldn't find that page"**. This is expected and means
     sign-in worked. The eero app picks up that page's address on its own, so it never
     shows you the page. A terminal program can't, so you copy the address over.
  3. Copy the full address from the address bar (⌘L, then ⌘C). It starts with
     `https://www.amazon.com/ap/maplanding?` and holds a one-time code that works once and expires
     soon.
  4. Go back to the terminal and press Return. `login` reads the address from the clipboard,
     because macOS cuts typed terminal lines at 1024 characters.

You only do this once. The session stays in Keychain until it expires or you run `logout`.
Then the MCP tools answer with "Not logged in. Run `eero-mcp login` in a terminal."

Check it against your network (read-only; uses the first network unless you name one):

```sh
scripts/smoke.sh [network name]
```

eero's cloud API sometimes answers with a temporary error (such as HTTP 504). Read-only calls
are retried up to three times. Write calls are not retried. The account's network list is reused
for 5 minutes.

## Register

Claude Code:

```sh
claude mcp add eero -- "$PWD/bin/eero-mcp" serve
```

Claude Desktop, in `~/Library/Application Support/Claude/claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "eero": { "command": "/ABSOLUTE/PATH/bin/eero-mcp", "args": ["serve"] }
  }
}
```

## Tools

| Tool | Kind |
|---|---|
| `list_networks`, `network_status`, `list_eeros`, `list_devices`, `list_profiles` | read-only |
| `pause_profile`, `unpause_profile`, `reboot_network` | write; dry-run unless `confirm: true` |

`reboot_network` reboots **every** eero and drops the network for a few minutes.

## API differences from the spec

- **No newer eero-go major version exists.** `go list -m -versions` shows v1.2.1 as the latest,
  and no `/v2` module path. The package `github.com/arvarik/eero-go/eero` builds fine at v1.2.1, and
  its API matches the spec.
- **Network status:** the account's network list has no status, so `list_networks` calls
  `Network.Get` once per network to fill it in.
- **`network_status`** also returns `status` (the network's own status) and `dns_mode`
  (for example `automatic`), next to the DNS server IPs. `ad_block` is true when either eero
  Secure's ad-block policy or the ad-block setting is on.
- **Accounts that sign in with Amazon:** eero answers `POST /login` with 401
  `error.login.unknown`, and eero-go has no other way in. `login` then signs in with Amazon in
  the browser (OpenID/OAuth2 with PKCE, device type `A2W01JEFAJFTXI`), exchanges the code at
  `api.amazon.com/auth/token`, and gets the eero session from `POST /2.2/login/amazon`. The flow
  follows [Dashboard_EERO-HA](https://github.com/Gamerz32/Dashboard_EERO-HA) (MIT). After
  sign-in, Amazon shows a blank `https://www.amazon.com/ap/maplanding?...` page. Copy that
  address and press Return: `login` reads it from the clipboard, because macOS cuts a typed
  terminal line at 1024 bytes. The Amazon password is entered only in the browser.
- **Login:** `Auth.Login` returns the user token before the code is checked. The token is saved
  to Keychain only after `Auth.Verify` succeeds.
- **Device link quality** (an addition to the spec), shown only for devices on wifi now:
  `signal_dbm` from `connectivity.signal` (or `signal_avg`), `band` from `connectivity.frequency`
  in MHz (or `interface.frequency`), `rx_bitrate` from `connectivity.rx_bitrate`, `tx_bitrate` from
  `tx_rate_info.rate_bps`, and `signal_bars` from `connectivity.score_bars`. A field the API leaves
  empty is omitted.
- **Device name:** nickname, then display name, then hostname, then model name, then the MAC.
