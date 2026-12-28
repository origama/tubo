"""Run inside private-http.sh's isolated two-home fixture, never on an installation."""

from concurrent.futures import ThreadPoolExecutor
import http.client
import json
import os
from pathlib import Path
import signal
import socket
import sqlite3
import subprocess
import sys
import time


def terminate(signum, _frame):
    # Unwind the owned foreground child's finally block on interruption.
    raise SystemExit(128 + signum)


signal.signal(signal.SIGTERM, terminate)
if not __debug__:
    raise RuntimeError("integration assertions require Python without -O")

work = Path(sys.argv[1])
tubo = work / "bin/tubo"
owner = dict(os.environ, TUBO_HOME=str(work / "host-a"))
client = dict(os.environ, TUBO_HOME=str(work / "host-b"))
ref = "pipe/east"


def cli(*args, env=client, data=None, failure=None):
    result = subprocess.run([tubo, *args, "--json"], input=data, capture_output=True,
                            env=env, timeout=25)
    if failure is not None:
        if result.returncode == 0 or failure not in result.stderr or result.stdout:
            raise RuntimeError(f"unexpected result for {args[0]} (expected {failure!r})")
        return
    if result.returncode != 0:
        raise RuntimeError(f"{args[0]} failed: exit {result.returncode}")
    return json.loads(result.stdout)


def wait_status(status):
    deadline = time.monotonic() + 15
    while time.monotonic() < deadline:
        if cli("inspect", ref)["status"] == status:
            return
        time.sleep(0.1)
    raise RuntimeError(f"timed out waiting for {status}")


def check_http(name):
    view = cli("inspect", name)
    assert view["status"] == "ready"
    host, port = view["listen"].rsplit(":", 1)
    assert host == "127.0.0.1"
    conn = http.client.HTTPConnection(host, int(port), timeout=10)
    try:
        conn.request("GET", "/")
        response = conn.getresponse()
        assert response.status == 200 and b"journey-a-origin" in response.read()
    finally:
        conn.close()


def start_contender():
    result = subprocess.run([tubo, "start", ref, "-d", "--json"], env=client,
                            capture_output=True, timeout=25)
    if result.returncode:
        assert b"conflict:" in result.stderr and not result.stdout
        return None
    run = json.loads(result.stdout)
    assert run["status"] == "ready" and run["ref"] == ref
    return run["pid"]


def concurrent(action):
    with ThreadPoolExecutor(12) as pool:
        if action == "start":
            contenders = [pool.submit(start_contender) for _ in range(5)]
        else:
            mutation = pool.submit(cli, "stop", ref)
        readers = [pool.submit(cli, *args) for args in [("ps",), ("inspect", ref)] * 3]
        other = pool.submit(check_http, "pipe/west")
        for reader in readers:
            value = reader.result()
            if "items" in value:
                refs = [item["primary_ref"] for item in value["items"]]
                assert len(refs) == len(set(refs)) and "pipe/west" in refs
            else:
                assert value["status"] in {"defined", "stopped", "stale", "starting", "ready"}
        other.result()
        if action == "stop":
            assert mutation.result()["status"] == "stopping"
        else:
            pids = {job.result() for job in contenders} - {None}
            rows = [r for r in cli("ps")["items"] if r["primary_ref"] == ref]
            assert len(rows) == 1 and rows[0]["status"] == "ready"
            assert pids == {rows[0]["pid"]}, "competing starts reported different processes"
            return rows[0]["pid"]


cli("attach", "http://127.0.0.1:" + sys.argv[2], "--name", "extra", "-d", env=owner)
invite = subprocess.run([tubo, "share", "pipe/extra"], env=owner, capture_output=True,
                        check=True, timeout=20).stdout
with socket.socket() as occupied:
    occupied.bind(("127.0.0.1", 0))
    occupied.listen()
    listen = "127.0.0.1:" + str(occupied.getsockname()[1])
    start = time.monotonic()
    cli("connect", "--token-stdin", "--local", listen, "--name", "east", "-d",
        data=invite, failure=b"readiness_failed")
    del invite
    elapsed = time.monotonic() - start
    assert cli("inspect", ref)["status"] == "defined"
    assert elapsed < 15, f"exited child consumed full readiness timeout ({elapsed:.2f}s)"

# Crash only a foreground child directly owned by this test. Never select a PID
# from ps or the database to signal, even when deliberately leaving a stale row.
child = subprocess.Popen([tubo, "start", ref], env=client, stdout=subprocess.DEVNULL,
                         stderr=subprocess.DEVNULL)
try:
    wait_status("ready")
    check_http(ref)
finally:
    child.kill()
    child.wait(timeout=10)
wait_status("stale")
pid = concurrent("start")
check_http(ref)
concurrent("stop")
wait_status("stopped")
# The runtime writes 'stopped' before its last deferred close. Observe the
# owned executable disappearing; never use ps output to select a signal target.
deadline = time.monotonic() + 10
while time.monotonic() < deadline:
    observed = subprocess.run(["ps", "-ww", "-p", str(pid), "-o", "command="],
                              capture_output=True, text=True, timeout=3)
    if observed.returncode not in (0, 1) or observed.stderr:
        raise RuntimeError("cannot observe detached process exit")
    if observed.stdout.strip() != f"{tubo} _run-pipe {ref}":
        break
    time.sleep(0.1)
else:
    raise RuntimeError("stopped runtime did not exit")
restarted = cli("restart", ref)
assert restarted["status"] == "ready"
check_http(ref)
check_http("pipe/west")
with sqlite3.connect(work / "host-b/state.db") as db:
    assert db.execute("PRAGMA integrity_check").fetchall() == [("ok",)]
    assert db.execute("SELECT primary_ref,status FROM runs ORDER BY primary_ref").fetchall() == [
        (ref, "ready"), ("pipe/west", "ready")]
print("OK: occupied port, crash recovery, concurrent lifecycle and independent HTTP traffic")
