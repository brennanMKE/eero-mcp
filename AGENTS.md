# AGENTS.md

Instructions for AI agents working in this repository. Do not create a `CLAUDE.md`.

## What this is

A local MCP server, in Go, that lets Claude read and manage Brennan's eero mesh network. It
wraps the unofficial eero cloud API through `github.com/arvarik/eero-go` and runs over
**stdio**, registered with Claude Code and Claude Desktop.

**The spec is [docs/HANDOFF.md](docs/HANDOFF.md). Read it first.** It is the source of truth for
tools, auth flow, layout, testing and acceptance criteria.

## Additions to the spec

- `list_devices` also returns, per device, **signal strength, band (2.4/5/6 GHz) and rx/tx
  bitrate** when the API provides them, so Claude can answer "who has a weak connection, and
  which eero are they on?". Omit a field when the API leaves it empty; never invent values.

## Status

All tools, `login`, `logout` and `serve` are implemented and unit-tested against a fake client.
Not yet run against a real eero network: acceptance criteria 1–4 need a manual check
(`bin/eero-mcp login`, then `scripts/smoke.sh`, then Claude Code). API differences from the spec
are in README.md.

## First steps

1. `go list -m -versions github.com/arvarik/eero-go`, and use the newest major version. The
   v1.2.1 package path is reported missing from the latest version. Record any API differences
   from HANDOFF.md in README.md.
2. Check the current version and API of `github.com/modelcontextprotocol/go-sdk` from its docs,
   not from memory.
3. Pick a Keychain library (`github.com/zalando/go-keyring` or equivalent), service `eero-mcp`.
4. Fill in `internal/eeroapi` (the **only** package that imports eero-go), then `internal/auth`,
   then `internal/tools`, then wire `serve` in `cmd/eero-mcp`.

## Rules

- **stdout belongs to MCP in `serve`.** Never print to stdout there; log to stderr. Never read
  stdin outside the MCP transport.
- **The user token never goes to a file, a log or an error message.** Keychain only.
- **Write tools take `confirm: true`**, or return a dry-run description and change nothing.
- **Automated tests never call a write endpoint**, and never call the real API at all; use a
  fake `eeroapi.Client`. `scripts/smoke.sh` is manual and read-only.
- Tool output is compact JSON with only the listed fields, never raw API payloads.
- `go vet ./...` and `go test ./...` pass before work is called done.

## Commits

Short descriptive subject lines. Commit only when asked.
