# Shared by the local Journey A scripts. Each run builds its own binaries.
# Use physical paths: detached Tubo launches os.Executable(), which may
# resolve a symlink in TMPDIR (notably /var on macOS).
WORK="$(cd "$WORK" && pwd -P)"
T="$WORK/bin/tubo"

start_bg() {
  local home="$1" log="$2"; shift 2
  env TUBO_HOME="$home" "$@" >"$WORK/$log.log" 2>&1 &
}

# Observe only this run's binaries, including replacement detached processes.
# Never use the process list to select PIDs to signal.
remaining_processes() {
  ps -axww -o pid= -o command= | awk -v bin="$WORK/bin/" -v ref="${1:-}" '
    { pid=$1; sub(/^[[:space:]]*[0-9]+[[:space:]]+/, "") }
    ref != "" { if ($0 == bin "tubo _run-pipe " ref) print pid; next }
    index($0, bin "tubo ") == 1 || index($0, bin "http ") == 1 { print pid }
  '
}

wait_stopped() {
  local left i
  for ((i=0; i<100; i++)); do
    left="$(remaining_processes "${1:-}")" || return 1
    [[ -n "$left" ]] || return 0
    sleep 0.1
  done
  echo "FAIL: integration processes still running (PIDs: $left)" >&2
  return 1
}

stop_pipe() {
  # The CLI checks the stored process identity before signaling. Its reply
  # means 'stopping', not 'stopped': wait before restarting or removing state.
  if [[ -z "$(remaining_processes "$2")" ]]; then
    echo "FAIL: no running test process for $2" >&2
    return 1
  fi
  env TUBO_HOME="$1" "$T" stop "$2" --json >/dev/null || return 1
  wait_stopped "$2"
}

# A launcher can outlive an interrupted test driver. During handoff the CLI
# refuses to signal a starting owner. Retry only fixture refs, never PIDs, and
# stop retrying a ref once the CLI has accepted its interrupt.
stop_failed_fixture() {
  local i home ref left pending='host-b:east host-b:west host-a:extra host-a:origin' next pair
  for ((i=0; i<30; i++)); do
    left="$(remaining_processes)" || return 1
    [[ -n "$left" && -n "$pending" ]] || return 0
    next=''
    for pair in $pending; do
      home="$WORK/${pair%:*}"
      ref="pipe/${pair#*:}"
      [[ -d "$home" ]] || continue
      if ! env TUBO_HOME="$home" "$T" stop "$ref" --json >/dev/null 2>&1; then
        next="$next $pair"
      fi
    done
    pending="$next"
    sleep 0.1
  done
}

cleanup() {
  local status=$? pid
  trap - EXIT
  trap '' INT TERM
  # Only direct shell jobs (foreground-mode relay and HTTP fixture).
  for pid in $(jobs -pr); do kill -TERM "$pid" 2>/dev/null || true; done
  if [[ "$status" != 0 && -x "$T" ]]; then
    stop_failed_fixture || status=1
  fi
  if wait_stopped; then
    wait || true
    rm -rf "$WORK" || status=1
  else
    echo 'FAIL: cannot confirm cleanup; retaining isolated test directory' >&2
    status=1
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
