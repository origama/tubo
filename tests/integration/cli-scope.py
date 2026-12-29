"""Real scoped CLI, private loopback relay, no detached processes or installation."""

from contextlib import ExitStack
import json
import os
from pathlib import Path
import select
import signal
import socket
import subprocess
import tempfile
import time


if not __debug__:
    raise RuntimeError("integration assertions require Python without -O")

# Defer interruption until each child is registered for cleanup. All waits are bounded.
interrupted = 0


def interrupt(signum, _frame):
    global interrupted
    interrupted = signum


def check_interrupt():
    if interrupted:
        raise SystemExit(128 + interrupted)


def stop(child):
    if child.poll() is None:
        child.terminate()
        try:
            child.wait(timeout=5)
        except subprocess.TimeoutExpired:
            child.kill()
            child.wait()
    if child.stdout:
        child.stdout.close()


def exercise(work, children):
    tubo = work / "tubo"
    subprocess.run(["go", "build", "-o", tubo, "./cmd/tubo"], check=True, timeout=180)

    def env(actor):
        check_interrupt()
        home = str(work / actor)
        return {"PATH": os.environ["PATH"], "HOME": home, "TUBO_HOME": home,
                "TMPDIR": str(work), "LIBP2P_FORCE_PNET": "1"}

    def cli(actor, *args, data=b"", failure=None, json_output=True):
        command = [tubo, *args]
        if json_output:
            command.append("--json")
        result = subprocess.run(command, env=env(actor), input=data, capture_output=True, timeout=25)
        # Never include captured output in diagnostics: invites contain namespace keys.
        if failure:
            if result.returncode != 1 or failure not in result.stderr or result.stdout:
                classes = ("authority_unreachable", "authorization_denied", "persistence_failed",
                           "invalid_input", "not_found", "conflict")
                kind = next((c for c in classes if c.encode() + b":" in result.stderr), "unknown")
                raise RuntimeError(f"{actor} {args[0]}: expected {failure!r}, got {kind} (exit {result.returncode})")
            return
        if result.returncode:
            if args[0] == "inspect" and b"not_found:" in result.stderr:
                return {}
            raise RuntimeError(f"{actor} {args[0]} {args[1]} failed: exit {result.returncode}")
        return json.loads(result.stdout)

    def start(actor, *args, stdout=subprocess.DEVNULL):
        child = subprocess.Popen([tubo, *args], env=env(actor), stdin=subprocess.DEVNULL,
                                 stdout=stdout, stderr=subprocess.DEVNULL)
        children.callback(stop, child)
        return child

    def wait_ready(actor, ref, child):
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline and child.poll() is None:
            view = cli(actor, "inspect", ref)
            if view.get("status") == "ready":
                assert view.get("pid", child.pid) == child.pid
                return view
            time.sleep(0.1)
        raise RuntimeError(f"{ref} did not become ready")

    key = work / "swarm.key"
    cli("relay", "keygen", "swarm", "--out", key)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        address = f"/ip4/127.0.0.1/tcp/{sock.getsockname()[1]}"
    server = start("relay", "relay", "--listen", address, "--public-addr", address, "--swarm-key", key)
    relay = wait_ready("relay", "relay/default", server)
    route = address + "/p2p/" + relay["peer_id"]
    for actor in ("owner", "viewer", "recipient"):
        overlay = cli(actor, "join", "overlay", "--relay", route, "--swarm-key", key,
                      "--force-reachability", "private")
        assert overlay["relay"] == route and overlay["status"] == "configured"

    scope = "solar/default"
    ref = "scope/" + scope
    created = cli("owner", "scope", "create", scope)
    assert created == {"ref": ref, "status": "created"}
    invite_args = ("scope", "invite", scope, "--role", "viewer", "--expires", "10m")
    cli("owner", *invite_args, failure=b"authority_unreachable:")
    authority = start("owner", "authority", "start", "solar", "--scope", scope)
    wait_ready("owner", "authority/solar", authority)
    invite = cli("owner", *invite_args)
    assert invite["scope"] == scope and invite["role"] == "viewer"
    joined = cli("viewer", "scope", "join", "--token-stdin", data=invite["token"].encode() + b"\n")
    del invite
    assert joined == {"ref": ref, "role": "viewer", "status": "joined"}
    # A second local scope ensures 'current' isn't just the single-scope fallback.
    cli("viewer", "scope", "create", "other/default")
    current = cli("viewer", "scope", "use", scope)
    assert current == {"ref": ref, "status": "current"}
    scopes = {row["name"]: row for row in cli("viewer", "get", "scopes")["items"]}
    assert scopes[scope]["current"] and not scopes[scope]["authority"]
    assert scopes[scope]["role"] == "viewer" and scopes[scope]["ref"] == ref
    assert scopes["other/default"]["authority"] and not scopes["other/default"]["current"]
    print("OK: scope create, authority readiness, invite, stdin join, use and get scopes")

    # Discovery exposes metadata only. A separate nonmember will use an exact invite.
    origin = children.enter_context(socket.socket())
    origin.bind(("127.0.0.1", 0))
    origin.listen()
    origin.settimeout(10)
    target = f"tcp://127.0.0.1:{origin.getsockname()[1]}"
    cli("owner", "service", "create", "origin", "--target", target)
    pipe = cli("owner", "pipe", "create", "team", "--target", "service/origin", "--ingress", "tubo",
               "--scope", scope, "--visibility", "discoverable", "--access", "members")
    published = start("owner", "start", "pipe/team")
    wait_ready("owner", "pipe/team", published)
    for mode in ("--refresh", "--cached-only"):
        listing = cli("viewer", "get", "pipes", "--scope", scope, mode)
        assert target not in json.dumps(listing)
        cache, = listing["scopes"]
        assert cache["scope"] == scope and cache["cache_state"] == "fresh"
        assert cache["refresh_attempted"] == (mode == "--refresh") and "refresh_error" not in cache
        item, = listing["items"]
        assert item["scope"] == scope and item["id"] == pipe["id"] and item["name"] == "team"
        assert item["status"] == "available" and item["source"] == "network" and "target" not in item
    assert not cli("viewer", "get", "pipes", "--scope", "other/default", "--cached-only")["items"]
    watch = start("viewer", "watch", "pipes", "--scope", scope, "--json", stdout=subprocess.PIPE)
    assert select.select([watch.stdout], [], [], 10)[0], "missing scoped watch event"
    event = json.loads(os.read(watch.stdout.fileno(), 65536).splitlines()[0])
    assert event["event_type"] == "added" and event["scope"] == scope
    assert event["pipe_id"] == pipe["id"] and event["item"]["source"] == "network"
    stop(watch)
    print("OK: scoped publish, get pipes refresh/cache/filter and watch added")

    # Exact access is a different authorization domain from publication.
    # Both spellings must fence even a cached, unexpired lease on a live listener.
    for target_ref in ("pipe/team", pipe["id"]):
        exact = cli("owner", "share", "pipe/team")["invite"].encode()
        accepted = cli("recipient", "accept", "--token-stdin", data=exact)
        del exact
        assert accepted["remote_pipe_id"] == pipe["id"]
        listener = start("recipient", "connect", "--remote", pipe["id"], "--name", "local",
                         "--local", "127.0.0.1:0")
        view = wait_ready("recipient", "pipe/local", listener)
        host, port = view["listen"].rsplit(":", 1)
        assert host == "127.0.0.1"
        with socket.create_connection((host, int(port)), timeout=10) as stream:
            stream.sendall(b"x")
            with origin.accept()[0] as backend:
                backend.settimeout(10)
                assert backend.recv(1) == b"x"
                backend.sendall(b"y")
                assert stream.recv(1) == b"y"
        revoked = cli("owner", "revoke", "pipe-access", target_ref)
        assert revoked["revoked"] and revoked["scope"] == pipe["id"]
        with socket.create_connection((host, int(port)), timeout=10) as stream:
            try:
                stream.sendall(b"z")
                assert stream.recv(1) == b"", "revoked stream still usable"
            except ConnectionResetError:
                pass
        assert not select.select([origin], [], [], 0.2)[0], "revoked open reached TCP target"
        assert listener.poll() is None and published.poll() is None
        stop(listener)
    print("OK: exact TCP on scoped publication, ref and ID revocation fence cached access")

    # Synthetic legacy scoped JTI, not a membership credential or exact invite.
    cli("viewer", "revoke", "invite", "jti_test_session", failure=b"authorization_denied: role cannot revoke")
    stop(published)
    revoked = cli("owner", "revoke", "pipe-publish", "pipe/team")
    assert revoked == {"scope": scope, "subject_type": "pipe-publish",
                       "subject_jti": pipe["id"], "revoked": True}
    cli("owner", "start", "pipe/team", json_output=False, failure=b"authorization_denied: publish epoch revoked")
    print("OK: viewer revocation denied; scoped pipe-publish revocation blocks stale grant restart")

    # Use a short private path: Darwin sun_path is limited to 104 bytes.
    short = children.enter_context(tempfile.TemporaryDirectory(prefix="tubo-unix-", dir="/tmp"))
    endpoint = children.enter_context(socket.socket(socket.AF_UNIX))
    path = Path(short) / "echo.sock"
    endpoint.bind(str(path))
    endpoint.listen()
    endpoint.settimeout(10)
    publisher = start("owner", "attach", "unix://" + str(path), "--name", "unix")
    wait_ready("owner", "pipe/unix", publisher)
    exact = cli("owner", "share", "pipe/unix")["invite"].encode()
    remote = cli("recipient", "accept", "--token-stdin", data=exact)["remote_pipe_id"]
    del exact
    consumer = start("recipient", "connect", "--remote", remote, "--name", "socket",
                     "--local", "127.0.0.1:0")
    view = wait_ready("recipient", "pipe/socket", consumer)
    host, port = view["listen"].rsplit(":", 1)
    assert host == "127.0.0.1"
    with socket.create_connection((host, int(port)), timeout=10) as stream:
        stream.sendall(b"u")
        with endpoint.accept()[0] as backend:
            backend.settimeout(10)
            assert backend.recv(1) == b"u"
            backend.sendall(b"s")
            assert stream.recv(1) == b"s"
    removed = cli("recipient", "rm", "pipe/socket", "--force")
    assert removed["status"] == "removed" and consumer.wait(timeout=5) == 0
    cli("recipient", "inspect", "pipe/socket", failure=b"not_found:")
    assert publisher.poll() is None and path.is_socket()
    print("OK: exact Unix socket traffic and removal of a live listener with --force")


for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
    signal.signal(sig, interrupt)
with tempfile.TemporaryDirectory(prefix="tubo-cli-scope-") as tmp, ExitStack() as children:
    exercise(Path(tmp), children)
check_interrupt()
