#!/usr/bin/env bash
# Offline release fixture: no network, real Tubo executable or user install dir.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/tubo-installer.XXXXXX")"
trap 'rm -rf "$work"' EXIT
bin="$work/tools"
release="$work/release"
name=tubo_0.99.1_linux_amd64
asset="$name.tar.gz"
sums="$release/SHA256SUMS.txt"
mkdir -p "$release/$name" "$bin" "$work/home" "$work/dest" "$work/tmp"

# Give the installer an allowlisted PATH so the missing-tool case is real.
for tool in awk chmod cp grep gzip install mkdir mktemp rm; do
  ln -s "$(command -v "$tool")" "$bin/$tool"
done
cat >"$bin/uname" <<'SH'
#!/bin/sh
case "$1" in -s) echo Linux;; -m) echo x86_64;; *) exit 1;; esac
SH
cat >"$bin/curl" <<'SH'
#!/bin/sh
set -eu
[ "$1" = -fL ] && [ "$3" = -o ] || exit 1
printf '%s\n' "$2" >>"$FIXTURE/downloads"
cp "$FIXTURE/release/${2##*/}" "$4"
SH
cat >"$bin/tar" <<'SH'
#!/bin/sh
: >"$FIXTURE/extracted"
exec "$REAL_TAR" "$@"
SH
cat >"$release/$name/tubo" <<'SH'
#!/bin/sh
[ "$1" = version ] || exit 1
: >"$FIXTURE/executed"
SH
chmod +x "$bin/curl" "$bin/uname" "$bin/tar" "$release/$name/tubo"
tar -czf "$release/$asset" -C "$release" "$name"
digest="$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$release/$asset")"
other="$(printf '%064d' 0)"

check() {
  local label="$1" expected="$2" result=ok
  shift 2
  rm -f "$work/extracted" "$work/executed" "$work/downloads"
  printf 'original\n' >"$work/dest/tubo"
  env -i PATH="$bin" HOME="$work/home" TMPDIR="$work/tmp" FIXTURE="$work" \
    REAL_TAR="$(command -v tar)" TUBO_VERIFY_CHECKSUM="${verify_env:-1}" \
    "${INSTALLER_SHELL:-/bin/sh}" "$root/site/install.sh" --install-dir "$work/dest" --version v0.99.1 "$@" \
    >"$work/output" 2>&1 || result=denied
  if [[ "$result" != "$expected" ]]; then
    echo "FAIL: installer $label: got $result, expected $expected" >&2
    exit 1
  fi
  if [[ "$expected" == denied ]]; then
    [[ ! -e "$work/extracted" && ! -e "$work/executed" ]]
    grep -qx original "$work/dest/tubo"
  else
    [[ -e "$work/extracted" && -e "$work/executed" ]]
    cmp "$work/dest/tubo" "$release/$name/tubo"
  fi
}

printf '%s  %s\n' "$digest" "$asset" >"$sums"
check missing-tool denied
[[ ! -e "$work/downloads" ]]
check explicit-opt-out ok --no-verify
grep -q 'checksum verification disabled' "$work/output"
[[ "$(wc -l <"$work/downloads")" -eq 1 ]]

for tool in sha256sum shasum; do
  if command -v "$tool" >/dev/null; then
    ln -s "$(command -v "$tool")" "$bin/$tool"
    check "$tool" ok
    rm "$bin/$tool"
    available="$tool"
  fi
done
ln -s "$(command -v "${available:?need sha256sum or shasum for installer tests}")" "$bin/$available"

check unsafe-tag denied --version 'v0.99.1/other'
[[ ! -e "$work/downloads" ]]

# A similar filename is not the requested asset, even if a regex would match.
lookalike="${asset//./x}"
printf '%s  %s\n' "$digest" "$lookalike" >"$sums"
check wrong-filename denied
printf '%s  %s\n' "$digest" "$asset" >>"$sums"
check exact-among-similar ok
printf '%s  %s\n' "$digest" "$asset" >>"$sums"
check duplicate denied
printf '%s  %s\n' "$digest" "$asset" "$other" "$asset" >"$sums"
check conflicting denied
printf '%s  %s\n' "$digest" "$asset" bad "$asset" >"$sums"
check malformed-duplicate denied
printf '%s  %s\n' "z${digest:1}" "$asset" >"$sums"
check nonhex denied
printf '%s %s\n' "$digest" "$asset" >"$sums"
check malformed-separator denied
printf '%s  %s\n' "$other" "$asset" >"$sums"
check wrong-digest denied
verify_env=0 check inherited-opt-out denied
: >"$sums"
check empty denied
rm "$sums"
check missing-manifest denied

echo '[contract] offline installer checksum policy PASS'
