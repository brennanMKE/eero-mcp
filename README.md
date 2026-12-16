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

## Prometheus exporter

```sh
bin/eero-mcp exporter --listen :9877 --network Winterfell --interval 5m
```

It polls eero every `--interval` (at least 1m) and serves `/metrics` from the last poll, so a
scrape never reaches eero. It reuses the Keychain session from `login`. Run it as a LaunchAgent
in the logged-in user's session, because a LaunchDaemon can't read the login keychain.
`--listen` defaults to `127.0.0.1:9877`.

| Metric | Labels |
|---|---|
| `eero_internet_up`, `eero_network_up`, `eero_nodes` | `network` |
| `eero_speedtest_down_mbps`, `eero_speedtest_up_mbps`, `eero_speedtest_timestamp_seconds` | `network` |
| `eero_node_up` | `network`, `location`, `model`, `gateway` |
| `eero_clients` (connected devices) | `network`, `eero`, `band`, `connection_type` |
| `eero_device_signal_dbm` (connected wifi devices) | `network`, `name`, `mac`, `eero`, `band` |
| `eero_scrape_success`, `eero_scrape_duration_seconds`, `eero_last_success_timestamp_seconds` | none |

If a poll fails, the last good series stay and `eero_scrape_success` drops to 0.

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
| `list_networks`, `network_status`, `list_eeros`, `list_devices`, `list_profiles`, `list_reservations` | read-only |
| `pause_profile`, `unpause_profile`, `reboot_network`, `add_reservation`, `remove_reservation`, `create_profile`, `rename_profile`, `delete_profile`, `set_device_profile` | write; dry-run unless `confirm: true` |

- `list_devices` includes signal (dBm and bars), band and rx/tx bitrate for devices on wifi now.
- `list_profiles` includes each profile's member devices. A member that isn't in the network's
  device list is flagged `not_in_device_list`, for example an old private Wi-Fi address.
- `list_reservations` lists DHCP reservations (description, IP, MAC), sorted by IP. Each one
  shows the matching device's name and whether it's connected now.
- `add_reservation` (`ip`, `mac`, `description`) refuses if the IP or the MAC is already
  reserved, and names that reservation. `remove_reservation` takes an IP, MAC or description
  that must match exactly one reservation. After a confirmed change, both re-read the list
  and report what eero actually shows, rather than trusting the HTTP status.

- Profile tools:
  - `create_profile` creates an empty profile and refuses a name that's already in use.
  - `rename_profile` renames one; its devices stay in it.
  - `set_device_profile` moves a batch of devices into a profile, or to `Unassigned`, which takes
    them out of every profile. Each device is given as a MAC or an exact name.
  - `delete_profile` first moves its devices to `move_to`, which is required if any of them is
    connected, then deletes the profile once it's empty.

  A name that matches more than one device or profile is refused, and the candidates are
  listed. eero's built-in `Unassigned` profile (`default: true`) is never renamed or deleted.
  After every confirmed change, the tool re-reads the profiles and reports each device's
  result.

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
- **Reservations** are not in eero-go. `list_reservations` reads `GET {network}/reservations`
  directly, which returns `[{url, description, ip, mac, device}]`. Create
  (`POST {network}/reservations` with JSON `{ip, mac, description}`) and delete
  (`DELETE {reservation url}`) were learned from the open-source clients eero-api and
  Dashboard_EERO-HA, and have been confirmed against the live API. Write calls are never
  retried.
- **Profiles** are read and written directly, because eero-go drops the `default` flag and
  member URLs, and can't change profiles:
  - create: `POST {network}/profiles {"name"}`
  - rename: `PUT {profile} {"name"}`
  - delete: `DELETE {profile}`
  - members: `PUT {profile} {"devices": [{"url"}...]}`

  All four were confirmed against the live API while a network was reorganised into six
  profiles. Writing `devices` **replaces the whole member list**, so the tools always send every
  member to keep, including stale members missing from the device list. Moving a device first takes
  it out of its old profile, then adds it to the new one. Profiles are emptied before they're
  deleted.

  eero's `Unassigned` profile holds the devices that aren't in any other profile. eero includes
  it in the profile list on some reads and leaves it out on others.
- **Device name:** nickname, then display name, then hostname, then model name, then the MAC.
