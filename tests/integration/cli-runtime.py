"""Exercise operator commands against private-http.sh's running pair."""

from contextlib import contextmanager
import http.client
import json
import os
from pathlib import Path
import select
import signal
import subprocess
import sys
import time


if not __debug__:
    raise RuntimeError("CLI checks require Python assertions")
work = Path(sys.argv[1])
tubo = work / "bin/tubo"


# Delay signal exit until Popen has returned and cleanup owns the child.
interrupted = 0


def interrupt(signum, _frame):
    global interrupted
    interrupted = signum


def check_interrupt():
    if interrupted:
        raise SystemExit(128 + interrupted)


for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
    signal.signal(sig, interrupt)


def run(actor, *args, data=b"", failure=None, human=False):
    check_interrupt()
    cmd = [tubo, *args] + ([] if human else ["--json"])
    p = subprocess.run(cmd, input=data, env=dict(os.environ, TUBO_HOME=str(work / actor)),
                       capture_output=True, timeout=25)
    check_interrupt()
    # Never include captured output (which may contain invites) in errors.
    if failure:
        assert p.returncode > 0 and not p.stdout and failure in p.stderr, args[0]
        return
    assert p.returncode == 0 and p.stdout, args[0]
    return p.stdout if human else json.loads(p.stdout)


@contextmanager
def stream(*args):
    check_interrupt()
    child = subprocess.Popen([tubo, *args], env=dict(os.environ, TUBO_HOME=str(work / "host-b")),
                             stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    try:
        check_interrupt()
        yield child.stdout
    finally:
        if child.poll() is None:
            child.send_signal(signal.SIGINT)
        try:
            code = child.wait(timeout=5)
        except subprocess.TimeoutExpired:
            child.kill()
            child.wait()
            raise
        finally:
            child.stdout.close()
        check_interrupt()
        assert code == 0, args[0]


def receive(output, marker):
    data = b""
    deadline = time.monotonic() + 6
    while marker not in data and len(data) < 65536:
        timeout = deadline - time.monotonic()
        check_interrupt()
        assert timeout > 0, "missing live CLI output"
        if not select.select([output], [], [], min(timeout, 0.2))[0]:
            continue
        block = os.read(output.fileno(), 4096)
        assert block, "stream ended early"
        data += block
    assert marker in data
    return data


view = run("host-b", "inspect", "pipe/west")
session = view["sessions"][0]
session_ref = "session/" + session["id"]
record = run("host-b", "inspect", session_ref)
assert record["id"] == session["id"] and record["pipe_ref"] == "pipe/west"
assert session_ref.encode() in run("host-b", "inspect", session_ref, human=True)
assert run("host-b", "top")["items"][0]["sessions"] > 0
assert view["id"].encode() in run("host-b", "get", "pipes", "--wide", human=True)
with stream("top", "--interval", "200ms") as output:
    receive(output, b"pipe/west")
with stream("watch", "pipes", "--interval", "500ms", "--json") as output:
    event = json.loads(receive(output, b"\n").splitlines()[0])
    assert event["event_type"] == "added" and event["pipe_id"] == view["id"]
assert run("host-b", "logs", "pipe/west", "--tail", "0")["lines"] == []
assert len(run("host-b", "logs", "pipe/west", "--tail", "1")["lines"]) == 1
with stream("logs", "pipe/west", "--tail", "1", "-f") as output:
    receive(output, b"\n")
    host, port = view["listen"].rsplit(":", 1)
    assert host == "127.0.0.1"
    connection = http.client.HTTPConnection(host, int(port), timeout=10)
    try:
        connection.request("GET", "/")
        response = connection.getresponse()
        assert response.status == 200 and b"journey-a-origin" in response.read()
    finally:
        connection.close()
    receive(output, b"session closed")
print("OK: inspect session, live top, watch and follow actual HTTP session logs")

peer = run("relay", "inspect", "relay/default")["peer_id"]
run("host-b", "peers", "alias", peer, "--name", "fixture")
assert run("host-b", "inspect", "peer/" + peer)["name"] == "fixture"
assert any(item["name"] == "fixture" for item in run("host-b", "get", "peers")["items"])
assert run("host-b", "inspect", "overlay/default")["swarm_key"] == "configured"
assert run("host-b", "config", "print")["swarm_key_file"] == "<configured>"
assert run("host-b", "config", "validate")["status"] == "valid"
assert run("host-b", "rm", "--stale")["count"] == 0
run("host-b", "rm", "pipe/west", failure=b"conflict:")
run("host-b", "revoke", "pipe-access", "pipe/west", failure=b"invalid_input:")
run("host-a", "revoke", "pipe-publish", "pipe/origin", failure=b"invalid_input:")
invite = run("host-a", "share", "pipe/origin")["invite"].encode()
revoked = run("host-a", "revoke", "invite", "--token-stdin", data=invite)
assert revoked["revoked"] and revoked["subject_type"] == "exact.invite"
run("host-bad", "accept", "--token-stdin", data=invite, failure=b"authorization_denied")
for actor in ("host-a", "host-b", "host-bad"):
    for log in (work / actor / "logs").glob("*.log"):
        assert invite not in log.read_bytes(), "invite in runtime log"
print("OK: real peer alias, masked overlay, protected live Pipe and pre-redemption denial")
