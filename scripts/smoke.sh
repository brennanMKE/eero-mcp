#!/bin/sh
# Manual, read-only smoke test against the real network. Not for CI.
# Run `bin/eero-mcp login` first. Never add a write tool here.
# Usage: scripts/smoke.sh [network name]
#   With no name and several networks on the account, it uses the first one listed.
set -eu
cd "$(dirname "$0")/.."
go build -o bin/eero-mcp ./cmd/eero-mcp

exec python3 -I - "${1:-}" <<'EOF'
import json, subprocess, sys, threading

network = sys.argv[1]
TIMEOUT = 60  # seconds for each round of calls
READ_ONLY = ["network_status", "list_eeros", "list_devices", "list_profiles", "list_reservations"]

proc = subprocess.Popen(["bin/eero-mcp", "serve"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
replies, cond = {}, threading.Condition()

def reader():
    for line in proc.stdout:
        try:
            m = json.loads(line)
        except ValueError:
            continue
        if "id" in m:
            with cond:
                replies[m["id"]] = m
                cond.notify_all()

threading.Thread(target=reader, daemon=True).start()

def send(msg):
    proc.stdin.write(json.dumps(msg) + "\n")
    proc.stdin.flush()

def wait_for(ids):
    with cond:
        cond.wait_for(lambda: all(i in replies for i in ids), timeout=TIMEOUT)
    return [i for i in ids if i not in replies]

def show(i, name):
    m = replies.get(i)
    if m is None:
        print("== %s (NO REPLY within %ds)" % (name, TIMEOUT))
        return None
    r = m.get("result") or {}
    text = "".join(c.get("text", "") for c in r.get("content", []))
    failed = r.get("isError") or "error" in m
    print("== %s%s" % (name, " (ERROR)" if failed else ""))
    print(text or m.get("error"))
    return None if failed else text

ok = True
send({"jsonrpc": "2.0", "id": 0, "method": "initialize", "params": {
    "protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "smoke", "version": "0"}}})
if wait_for([0]):
    sys.exit("smoke: server did not answer initialize")
send({"jsonrpc": "2.0", "method": "notifications/initialized"})

send({"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "list_networks", "arguments": {}}})
wait_for([1])
text = show(1, "list_networks")
ok = text is not None
if ok and not network:
    nets = json.loads(text).get("networks", [])
    if nets:
        network = nets[0]["name"]
        if len(nets) > 1:
            print("(several networks; using %r. Pass a name to test another: scripts/smoke.sh NAME)" % network)

args = {"network": network} if network else {}
ids = {}
for n, name in enumerate(READ_ONLY, start=2):
    ids[n] = name
    send({"jsonrpc": "2.0", "id": n, "method": "tools/call", "params": {"name": name, "arguments": args}})
wait_for(list(ids))
for i, name in ids.items():
    ok = show(i, name) is not None and ok

proc.stdin.close()
try:
    proc.wait(timeout=5)
except subprocess.TimeoutExpired:
    proc.kill()
sys.exit(0 if ok else 1)
EOF
