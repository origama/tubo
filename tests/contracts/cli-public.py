"""Discover the public CLI like a user. Help/parse checks do NOT prove behavior."""

import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


if not __debug__:
    raise RuntimeError("CLI contracts require Python assertions")

# Each executable must have a behavioral owner. New public commands require a
# test plan, not merely another successful --help invocation.
scenarios = {
    "resource contracts": {
        "version", "keygen swarm", "join overlay", "config validate", "config print",
        "get overlays", "get services", "get peers", "peers alias", "doctor",
        "service create", "pipe create", "rm",
    },
    "HTTP and durable binding": {
        "attach", "share", "accept", "connect", "start", "stop", "restart", "revoke",
        "relay", "ps", "inspect", "top", "logs", "watch pipes", "get pipes",
    },
    "isolated scope": {
        "authority start", "scope create", "scope invite", "scope join", "scope use", "get scopes",
    },
    "supervision (simulated system manager)": {
        "supervise install", "supervise status", "supervise uninstall",
    },
}


def run(*args, fails=False):
    p = subprocess.run([sys.argv[1], *args], env=env, stdin=subprocess.DEVNULL,
                       capture_output=True, timeout=10, text=True)
    if fails:
        assert p.returncode > 0 and not p.stdout and p.stderr.strip(), args
        return p.stderr
    assert p.returncode == 0 and p.stdout.strip() and not p.stderr, args
    return p.stdout


def names(help_text):
    return re.findall(r"^  ([a-z]+) +\S", help_text, re.MULTILINE)


with tempfile.TemporaryDirectory() as work:
    home = Path(work) / "clean"
    env = dict(os.environ, TUBO_HOME=str(home))
    root = run("help")
    assert root == run("--help") and "_run-pipe" not in root
    public = set()
    groups = 0
    for command in names(root):
        text = run(command, "--help")
        if "Subcommands:" in text:
            groups += 1
            for sub in names(text):
                public.add(command + " " + sub)
        else:
            public.add(command)
    expected = set.union(*scenarios.values())
    assert public == expected, ("unmapped", public - expected, "not advertised", expected - public)
    flags = obsolete = 0
    for command in sorted(public):
        args = command.split()
        usage = run(*args, "--help")
        assert usage == run("help", *args) and "Usage:" in usage and "tubo " + command in usage, command
        assert "unknown flag" in run(*args, "--unknown-option", fails=True), command
        # Check every advertised flag against the real parser without reaching
        # dispatch. Never send a credential or a valid launchd operation.
        options = re.findall(r"^  (--[a-z-]+)( <value>)? +(.+)$", usage, re.MULTILINE)
        assert options, command
        for flag, takes_value, desc in options:
            if desc.startswith("obsolete;"):
                assert "obsolete" in run(*args, flag, fails=True), (command, flag)
                obsolete += 1
                continue
            flags += 1
            if takes_value:
                assert "requires a value" in run(*args, flag, fails=True), (command, flag)
                duplicate = [flag + "=test", flag, "test"]
            else:
                assert "expects true or false" in run(*args, flag + "=bad", fails=True), (command, flag)
                alias = re.search(r"\(also (-[a-z])\)", desc)
                duplicate = [flag + "=false", alias[1] if alias else flag]
            assert "duplicate flag" in run(*args, *duplicate, fails=True), (command, flag)
    print(f"[contract] {flags} flags: malformed and duplicate inputs PASS; {obsolete} obsolete rejected")
    assert not home.exists(), "help or invalid flag unexpectedly initialized state"
    print(f"[contract] {len(public)} public commands, {groups} groups: help and invalid flags PASS")
    assert json.loads(run("doctor", "--bootstrap-only", "--json"))["checks"][0]["name"] == "bootstrap"
    assert not home.exists(), "offline doctor wrote user state"
    for args in [("config", "print"), ("config", "validate"), ("inspect", "overlay/default"),
                 ("start", "pipe/missing", "-d"), ("revoke", "pipe-access", "pip_missing"),
                 ("revoke", "session", "ses_missing"), ("rm", "--stale", "pipe/missing"),
                 ("rm", "--stale", "--force"), ("logs", "authority/demo"), ("stop", "relay/default"),
                 ("watch", "pipes", "--interval", "1ms"), ("top", "--once", "--interval", "1ms")]:
        error = run(*args, fails=True)
        assert str(home) not in error, args
    assert "Try:" not in run("stop", "pipe/missing", "--quiet", fails=True)
    assert "Try:" in run("stop", "pipe/missing", fails=True)
    assert json.loads(run("rm", "--stale", "--json")) == {"removed": [], "count": 0}
    assert json.loads(run("ps", "--json"))["items"] == []
    print("[contract] clean installation and operational errors PASS")
    run("service", "create", "keep", "--target", "http://127.0.0.1:8000")
    assert "--force" in run("rm", "service/keep", "--force", fails=True)
    assert json.loads(run("get", "services", "--json"))["items"][0]["ref"] == "service/keep"

    # Never replace an existing secret, follow a symlink, or chmod a user's
    # output directory. Check behavior with disposable synthetic files only.
    target = Path(work) / "output"
    target.mkdir()
    target.chmod(0o755)
    key = target / "swarm.key"
    run("keygen", "swarm", "--out", key)
    assert key.stat().st_mode & 0o777 == 0o600
    assert target.stat().st_mode & 0o777 == 0o755
    original = key.read_bytes()
    run("keygen", "swarm", "--out", key, fails=True)
    alias = target / "alias"
    alias.symlink_to(key)
    run("keygen", "swarm", "--out", alias, fails=True)
    assert key.read_bytes() == original
    print("[contract] swarm key mode and no-clobber PASS")
