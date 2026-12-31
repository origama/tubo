#!/usr/bin/env bash
# Journey A durable remote-Pipe binding end-to-end proof.
#
# Scenario (real processes, real libp2p transport over a local relay):
#   Host A: attach HTTP fixture (short lease TTL), share -> one-time invite.
#   Host B: accept --token-stdin (persists durable binding; creates no Pipe/ingress),
#           connect --remote <pipe-id> (no invite) -> local listener.
#   Traffic verified; lease expires; connection reopened WITHOUT a new invite
#   (renewal through the durable binding). Host B restarted cleanly with the
#   same TUBO_HOME and NO invite -> access reacquired. Owner (Host A) runtime
#   restarted -> accepted authoritative state survives -> traffic still works.
#   Host B removes the live ingress and reconnects on a new listener without
#   another invite. Owner revokes pipe access -> next lease acquisition denied;
#   no new target connection, application endpoint unreachable.
#
# Lease TTL is shortened via the documented TUBO_EXACT_LEASE_TTL facility (no
# production bypass; the lease stays short-lived and revocation enforcement is
# unchanged).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/tubo-journey-a-durable.XXXXXX")"
source "$ROOT/tests/integration/lifecycle.sh"
LEASE_TTL=3s

# ---- Ports ----
read -r RELAY_PORT HTTP_PORT CLIENT_PORT < <(python3 - <<'PY'
import socket
ports=[]
for _ in range(3):
    s=socket.socket(); s.bind(('127.0.0.1',0)); ports.append(s.getsockname()[1]); s.close()
print(*ports)
PY
)

# ---- Build ----
mkdir -p "$WORK/bin"
(cd "$ROOT" && go build -o "$WORK/bin/tubo" ./cmd/tubo && go build -o "$WORK/bin/http" ./cmd/test-http-server) 2>&1

wait_port() {
  local port="$1" label="$2"
  for _ in $(seq 1 60); do
    if python3 -c "import socket; s=socket.socket(); s.settimeout(0.5); s.connect(('127.0.0.1',$port)); s.close()" 2>/dev/null; then
      return 0
    fi
    sleep 0.1
  done
  echo "FAIL: timeout waiting for $label on port $port" >&2
  return 1
}

wait_json() {
  local home="$1" cmd="$2" expr="$3"
  for _ in $(seq 1 120); do
    if output="$(env TUBO_HOME="$home" sh -c "$cmd" 2>/dev/null)" && printf '%s' "$output" | python3 -c "import json,sys; value=json.load(sys.stdin); assert $expr" 2>/dev/null; then
      return 0
    fi
    sleep 0.1
  done
  return 1
}

probe() { # try an HTTP request; exit code reflects reachability
  python3 - "$CLIENT_PORT" <<'PY' 2>/dev/null
import sys, urllib.request
try:
    with urllib.request.urlopen(f"http://127.0.0.1:{sys.argv[1]}/v1/check", timeout=8) as r:
        body = r.read()
    sys.exit(0)
except Exception:
    sys.exit(1)
PY
}

echo "=== 1. relay ==="
RELAY_HOME="$WORK/relay"; mkdir -p "$RELAY_HOME"
env TUBO_HOME="$RELAY_HOME" "$T" keygen swarm --out "$WORK/swarm.key" >/dev/null
start_bg "$RELAY_HOME" "relay" "$T" relay --listen "/ip4/127.0.0.1/tcp/$RELAY_PORT" --public-addr "/ip4/127.0.0.1/tcp/$RELAY_PORT" --swarm-key "$WORK/swarm.key"
wait_json "$RELAY_HOME" "'$T' inspect relay/default --json" "value['status']=='ready'" >/dev/null
RELAY_PEER="$(env TUBO_HOME="$RELAY_HOME" "$T" inspect relay/default --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["peer_id"])')"
RELAY="/ip4/127.0.0.1/tcp/$RELAY_PORT/p2p/$RELAY_PEER"
echo "OK: relay ready"

echo "=== 2. Host A: fixture + attach + share ==="
HOST_A="$WORK/host-a"; mkdir -p "$HOST_A"
env TUBO_HOME="$HOST_A" "$T" join overlay --relay "$RELAY" --swarm-key "$WORK/swarm.key" --force-reachability private --json >/dev/null
start_bg "$HOST_A" "http-a" "$WORK/bin/http" --listen "127.0.0.1:$HTTP_PORT" --instance durable-origin
wait_port "$HTTP_PORT" "origin fixture"
# Short lease TTL on the owner side; verbosity for renewal evidence.
env TUBO_HOME="$HOST_A" TUBO_EXACT_LEASE_TTL="$LEASE_TTL" TUBO_LOG_LEVEL=info "$T" attach "http://127.0.0.1:$HTTP_PORT" --name origin -d 2>/dev/null
wait_json "$HOST_A" "'$T' inspect pipe/origin --json" "value['status']=='ready'" >/dev/null
SHARE_JSON="$(env TUBO_HOME="$HOST_A" "$T" share pipe/origin --json --quiet 2>/dev/null)"
PIPE_ID="$(printf '%s' "$SHARE_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["pipe_id"])')"
INVITE="$(printf '%s' "$SHARE_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["invite"])')"
if [[ -z "$INVITE" || -z "$PIPE_ID" ]]; then echo "FAIL: share metadata" >&2; exit 1; fi
echo "OK: Host A shared pipe $PIPE_ID"

echo "=== 3. Host B: accept --token-stdin (durable binding, NO pipe/ingress) ==="
HOST_B="$WORK/host-b"; mkdir -p "$HOST_B"
env TUBO_HOME="$HOST_B" "$T" join overlay --relay "$RELAY" --swarm-key "$WORK/swarm.key" --force-reachability private --json >/dev/null
ACCEPT_JSON="$(printf '%s\n' "$INVITE" | env TUBO_HOME="$HOST_B" "$T" accept --token-stdin --json 2>"$WORK/accept.err")"
ACCEPTED_PIPE="$(printf '%s' "$ACCEPT_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["remote_pipe_id"])')"
if [[ "$ACCEPTED_PIPE" != "$PIPE_ID" ]]; then echo "FAIL: accepted pipe $ACCEPTED_PIPE != $PIPE_ID" >&2; exit 1; fi
# Accept must not have created any local Pipe/ingress.
if env TUBO_HOME="$HOST_B" "$T" inspect pipe/west --json >/dev/null 2>&1; then
  echo "FAIL: accept created a local Pipe" >&2; exit 1
fi
if env TUBO_HOME="$HOST_B" "$T" inspect "pipe/connect-$PIPE_ID" --json >/dev/null 2>&1; then
  echo "FAIL: accept created a deterministic local Pipe" >&2; exit 1
fi
echo "OK: Host B accepted $ACCEPTED_PIPE; no local Pipe/ingress created"

echo "=== 4. Host B: connect --remote (no invite) and verify traffic ==="
OUTPUT="$(env TUBO_HOME="$HOST_B" TUBO_LOG_LEVEL=info "$T" connect --remote "$PIPE_ID" --local "127.0.0.1:$CLIENT_PORT" --name west -d --json 2>/dev/null || true)"
if [[ -z "$OUTPUT" ]]; then echo "FAIL: connect --remote produced no output" >&2; cat "$HOST_B/logs/"*.log 2>/dev/null | tail -20 >&2; exit 1; fi
printf '%s' "$OUTPUT" | python3 -c 'import json,sys; run=json.load(sys.stdin); assert run["pid"] > 0 and run["ref"] == "pipe/west"'
wait_json "$HOST_B" "'$T' inspect pipe/west --json" "value['status']=='ready'" >/dev/null
wait_port "$CLIENT_PORT" "west listener"
if ! probe; then echo "FAIL: first hop through --remote failed" >&2; exit 1; fi
echo "OK: connect --remote traffic verified (initial access)"

echo "=== 5. lease expiry: reopen with accelerated TTL, no invite, renewal ==="
sleep 4   # cross the initial lease boundary before opening a fresh stream
BEFORE="$(grep -c 'exact lease renewed' "$HOST_B/logs/"*.log 2>/dev/null || true)"
# Use the fixture's HTTP upgrade echo endpoint. No automatic redial: check
# that one established byte stream really closes at the short lease fence.
python3 -I - "$CLIENT_PORT" <<'PY'
import socket, sys, time
with socket.create_connection(('127.0.0.1', int(sys.argv[1])), timeout=10) as stream:
    stream.sendall(b'GET /ws HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n')
    header = b''
    while b'\r\n\r\n' not in header:
        part = stream.recv(1024)
        assert part and len(header) < 8192, 'missing upgrade response'
        header += part
    assert header.startswith(b'HTTP/1.1 101 ')
    start = time.monotonic()
    stream.sendall(b'!')
    assert stream.recv(1) == b'!', 'no echo through active session'
    stream.settimeout(5)
    try:
        assert stream.recv(1) == b'', 'unexpected data while waiting for lease expiry'
    except ConnectionResetError:
        pass
    elapsed = time.monotonic() - start
    assert 1 < elapsed < 5, f'unexpected lifetime of 3s lease stream: {elapsed:.2f}s'
    print(f'OK: established echo stream closed after {elapsed:.2f}s without redial')
PY
STREAM_RENEWALS="$(grep -c 'exact lease renewed' "$HOST_B/logs/"*.log 2>/dev/null || true)"
if [[ "$STREAM_RENEWALS" -le "$BEFORE" ]]; then echo 'FAIL: stream did not renew access' >&2; exit 1; fi
BEFORE="$STREAM_RENEWALS"
renewed=false
for _ in $(seq 1 30); do
  if probe; then
    AFTER="$(grep -c 'exact lease renewed' "$HOST_B/logs/"*.log 2>/dev/null || true)"
    if [[ "$AFTER" -gt "$BEFORE" ]]; then renewed=true; fi
    break
  fi
  sleep 0.4
done
AFTER="$(grep -c 'exact lease renewed' "$HOST_B/logs/"*.log 2>/dev/null || true)"
if [[ "$AFTER" -le "$BEFORE" ]]; then
  echo "FAIL: no renewal observed after lease expiry: before=$BEFORE after=$AFTER" >&2
  cat "$HOST_B/logs/"*.log 2>/dev/null | tail -30 >&2
  exit 1
fi
if ! probe; then echo "FAIL: reopen after lease expiry failed (renewal did not restore access)" >&2; exit 1; fi
echo "OK: expire + reopen exercised exact renewal ($BEFORE -> $AFTER)"

echo "=== 6. clean Host B restart: same TUBO_HOME, NO invite, access reacquired ==="
stop_pipe "$HOST_B" pipe/west
if ! env TUBO_HOME="$HOST_B" TUBO_LOG_LEVEL=info "$T" start pipe/west -d --json >/dev/null 2>"$WORK/restart-b.err"; then
  echo "FAIL: Host B restart" >&2; cat "$WORK/restart-b.err" >&2; exit 1
fi
# Before any TCP probe the old history must not imply a new traversal.
env TUBO_HOME="$HOST_B" "$T" inspect pipe/west --json | python3 -c '
import json, sys
view = json.load(sys.stdin)
assert view["status"] == "ready" and view["sessions"]
summary = view["transport_summary"]
assert summary["current"] == "unknown" and summary["source"] == "none" and summary["recent_sessions"] == 0
print("OK: restart retained history without claiming a new Session")'
if ! probe; then echo "FAIL: post-restart traffic (no invite supplied)" >&2; cat "$HOST_B/logs/"*.log 2>/dev/null | tail -20 >&2; exit 1; fi
echo "OK: Host B clean restart reacquired access from the durable binding (no invite)"

echo "=== 7. owner restart: authoritative accepted state survives ==="
stop_pipe "$HOST_A" pipe/origin
env TUBO_HOME="$HOST_A" TUBO_EXACT_LEASE_TTL="$LEASE_TTL" TUBO_LOG_LEVEL=info "$T" start pipe/origin -d --json >/dev/null 2>"$WORK/restart-a.err"
wait_json "$HOST_A" "'$T' inspect pipe/origin --json" "value['status']=='ready'" >/dev/null
sleep 4   # let Host B's cached 3s lease expire so the next open must renew
if ! probe; then echo "FAIL: access after owner runtime restart" >&2; cat "$HOST_B/logs/"*.log 2>/dev/null | tail -20 >&2; exit 1; fi
echo "OK: owner restart preserved the accepted relationship; renewal succeeded"

echo "=== 7b. remove live ingress, reconnect from the binding without an invite ==="
env TUBO_HOME="$HOST_B" "$T" rm pipe/west --force --json >/dev/null
wait_stopped pipe/west
if env TUBO_HOME="$HOST_B" "$T" inspect pipe/west --json >/dev/null 2>&1; then
  echo "FAIL: rm left the west definition" >&2; exit 1
fi
# The retained identity must be unavailable to manual key provisioning.
if env TUBO_HOME="$HOST_B" "$T" pipe create "connect-$PIPE_ID" --target pipe/pip_other --ingress local://127.0.0.1:0 >/dev/null 2>"$WORK/collision.err" || ! grep -q 'reserved' "$WORK/collision.err"; then
  echo "FAIL: recipient key name not protected after removal" >&2; exit 1
fi
sleep 4   # the fresh connect must renew, not rely on the cached lease
if ! OUTPUT="$(env TUBO_HOME="$HOST_B" TUBO_LOG_LEVEL=info "$T" connect --remote "$PIPE_ID" --local 127.0.0.1:0 --name west -d --json 2>"$WORK/reconnect.err")"; then
  echo "FAIL: connect --remote after rm" >&2
  if grep -q 'no accepted recipient identity' "$WORK/reconnect.err"; then
    echo "FAIL: accepted recipient identity lost" >&2
  fi
  exit 1
fi
CLIENT_PORT="$(printf '%s' "$OUTPUT" | python3 -c '
import json, sys
run = json.load(sys.stdin)
host, port = run["local"].rsplit(":", 1)
assert run["ref"] == "pipe/west" and host == "127.0.0.1" and int(port) > 0
print(int(port))')"
if ! probe; then echo "FAIL: traffic after rm and reconnect" >&2; exit 1; fi
echo "OK: fresh ingress renewed access after rm without another invite"

echo "=== 8. revocation: renewal denied, no new connection, endpoint unreachable ==="
DENIED_BEFORE="$(grep -c 'renewal_failed' "$HOST_B/logs/"*.log || true)"
env TUBO_HOME="$HOST_A" "$T" revoke pipe-access "$PIPE_ID" --json >/dev/null
sleep 4   # cross the current lease fence
if probe; then
  echo "FAIL: revoked pipe still reachable" >&2
  exit 1
fi
DENIED_AFTER="$(grep -c 'renewal_failed' "$HOST_B/logs/"*.log || true)"
if [[ "$DENIED_AFTER" -le "$DENIED_BEFORE" ]]; then
  echo "FAIL: no new renewal denial on reconnected ingress" >&2; exit 1
fi
echo "OK: revocation denied renewal; no new Pipe open; endpoint unreachable"

# ---- invite JTI helper: decode base64url JSON and print a field ----
invite_field() {
  printf '%s' "$1" | python3 -c '
import base64, json, sys
raw = sys.stdin.read()
raw += "=" * (-len(raw) % 4)
try:
    value = json.loads(base64.urlsafe_b64decode(raw))
    print(value.get(sys.argv[1], ""))
except Exception:
    print("")
' "$2"
}

echo "=== 9. post-revocation re-authorization: fresh invite at new epoch restores access ==="
# Host A shares the SAME Pipe again: the fresh invite is minted at the NEW
# pipe-access epoch (1), so it is valid even though the previous one is stale.
SHARE2_JSON="$(env TUBO_HOME="$HOST_A" "$T" share pipe/origin --json --quiet 2>/dev/null)"
INVITE2="$(printf '%s' "$SHARE2_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["invite"])')"
if [[ -z "$INVITE2" ]]; then echo "FAIL: second share" >&2; exit 1; fi
# Re-accept on Host B: same recipient identity and same durable remote Pipe.
ACCEPT2_JSON="$(printf '%s\n' "$INVITE2" | env TUBO_HOME="$HOST_B" "$T" accept --token-stdin --json 2>"$WORK/accept2.err")"
ACCEPTED2="$(printf '%s' "$ACCEPT2_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["remote_pipe_id"])')"
if [[ "$ACCEPTED2" != "$PIPE_ID" ]]; then echo "FAIL: re-accepted pipe $ACCEPTED2 != $PIPE_ID" >&2; exit 1; fi
# Wait past the previous 3s lease fence: the new-epoch accepted relationship
# re-authorizes and the tunnel reopens (renewal, no original invite).
sleep 4
renewed=false
for _ in $(seq 1 40); do
  if probe; then renewed=true; break; fi
  sleep 0.4
done
if ! $renewed; then echo "FAIL: access not restored after fresh share+accept" >&2; cat "$HOST_B/logs/"*.log 2>/dev/null | tail -20 >&2; exit 1; fi
# Expire that fresh lease and prove renewal at the new epoch still works.
sleep 4
RENEW2_BEFORE="$(grep -c 'exact lease renewed' "$HOST_B/logs/"*.log 2>/dev/null || true)"
if ! probe; then echo "FAIL: traffic after new-epoch lease expiry" >&2; cat "$HOST_B/logs/"*.log 2>/dev/null | tail -10 >&2; exit 1; fi
RENEW2_AFTER="$(grep -c 'exact lease renewed' "$HOST_B/logs/"*.log 2>/dev/null || true)"
if [[ "$RENEW2_AFTER" -le "$RENEW2_BEFORE" ]]; then
  echo "FAIL: no renewal observed at the new epoch: before=$RENEW2_BEFORE after=$RENEW2_AFTER" >&2
  exit 1
fi
echo "OK: re-authorization works - same pipe id, fresh epoch, renewal at new epoch"

echo "=== 10. multi-invite determinism: obsolete invite revocation vs current ==="
# Host A shares AGAIN: invite3. The newest accepted invite becomes the
# authoritative current relationship (deterministic per pipe+recipient).
SHARE3_JSON="$(env TUBO_HOME="$HOST_A" "$T" share pipe/origin --json --quiet 2>/dev/null)"
INVITE3="$(printf '%s' "$SHARE3_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["invite"])')"
if printf '%s\n' "$INVITE3" | env TUBO_HOME="$HOST_B" "$T" accept --token-stdin --json >/dev/null 2>"$WORK/accept3.err"; then
  echo "OK: third invite accepted by the same recipient"
else
  echo "FAIL: third invite accept" >&2; exit 1
fi
JTI2="$(invite_field "$INVITE2" jti)"
JTI3="$(invite_field "$INVITE3" jti)"
if [[ -z "$JTI2" || -z "$JTI3" || "$JTI2" == "$JTI3" ]]; then echo "FAIL: invite JTIs" >&2; exit 1; fi
# Revoke the OBSOLETE invite (the one replaced by INVITE3): the current
# relationship is backed by INVITE3, so renewal must keep working after the
# cached lease fence. The revoke command must succeed (no || true masking).
if ! env TUBO_HOME="$HOST_A" "$T" revoke invite "$JTI2" --json >"$WORK/revoke-old.err" 2>&1; then
  echo "FAIL: revoke obsolete invite failed" >&2
  cat "$WORK/revoke-old.err" >&2
  exit 1
fi
sleep 4
if ! probe; then sleep 3; fi
if ! probe; then echo "FAIL: obsolete-invite revocation must not break renewal" >&2; exit 1; fi
# Revoke the CURRENT invite (JTI3): renewal must be denied once the cached
# lease expires, so the endpoint becomes unreachable. The revoke must succeed.
if ! env TUBO_HOME="$HOST_A" "$T" revoke invite "$JTI3" --json >"$WORK/revoke-current.err" 2>&1; then
  echo "FAIL: revoke current invite failed" >&2
  cat "$WORK/revoke-current.err" >&2
  exit 1
fi
sleep 5   # cross the 3s lease fence with margin
if probe; then
  echo "FAIL: current-invite revocation did not deny renewal (endpoint still reachable)" >&2
  exit 1
fi
echo "OK: obsolete invite revocation harmless; current invite revocation denies renewal"

stop_pipe "$HOST_B" pipe/west
stop_pipe "$HOST_A" pipe/origin

echo ""
echo "[integration] Journey A durable binding PASS (expiry + restart + owner restart + rm/reconnect + revoke + re-authorize + multi-invite determinism)"