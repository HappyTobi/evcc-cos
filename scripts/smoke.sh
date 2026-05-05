#!/usr/bin/env bash
# Boots the built server, curls the documented API endpoints, verifies HTTP
# status codes and the JSON envelope, and tears down. Returns non-zero on
# any failure. Intended to be invoked from `make smoke`.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN="$ROOT/bin/evcc-cos"

[[ -x "$BIN" ]] || { echo "smoke: missing $BIN (run 'make build')"; exit 1; }

# Fail fast if :8080 is already taken.
if lsof -i :8080 -sTCP:LISTEN -t >/dev/null 2>&1; then
  echo "smoke: port 8080 already in use; stop the other process and retry"
  exit 1
fi

LOG=/tmp/evcc-cos-smoke.log
BODY=/tmp/evcc-cos-smoke.body

cleanup() {
  if [[ -n "${SRV_PID:-}" ]] && kill -0 "$SRV_PID" 2>/dev/null; then
    kill "$SRV_PID" 2>/dev/null || true
    wait "$SRV_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT

( cd "$ROOT/bin" && exec ./evcc-cos ) >"$LOG" 2>&1 &
SRV_PID=$!

# Wait up to 5s for the server to start listening on :8080.
ready=0
for _ in $(seq 1 50); do
  if curl -s -o /dev/null "http://localhost:8080/api/evcc/status"; then
    ready=1
    break
  fi
  sleep 0.1
done
if [[ "$ready" -ne 1 ]]; then
  echo "smoke: server did not start"
  cat "$LOG" || true
  exit 1
fi

fail=0
check() {
  local name="$1" url="$2"
  shift 2
  local code
  code="$(curl -s -o "$BODY" -w '%{http_code}' "$url" || true)"
  for want in "$@"; do
    if [[ "$code" == "$want" ]]; then
      echo "smoke: $name OK ($url -> $code)"
      return 0
    fi
  done
  echo "smoke: $name FAIL: $url -> $code (want one of: $*)"
  cat "$BODY" || true; echo
  fail=1
}

# /api/evcc/status now requires ?charger=<name>. Without it the handler
# returns 400 with the documented envelope.
check "api/evcc/status missing charger" "http://localhost:8080/api/evcc/status" 400
if ! grep -q '"ok":false' "$BODY"; then
  echo "smoke: envelope FAIL: body did not contain \"ok\":false"
  cat "$BODY"; echo
  fail=1
fi

# Unknown charger must yield 404 with envelope.
check "api/evcc/status unknown charger" "http://localhost:8080/api/evcc/status?charger=ghost" 404

# Input validation must reject out-of-range current with 400.
check "api/evcc/maxcurrent validation" "http://localhost:8080/api/evcc/maxcurrent?charger=ghost&current=99" 400

if [[ "$fail" -ne 0 ]]; then
  echo "---- server log ----"
  cat "$LOG" || true
  exit 1
fi
echo "smoke: all checks passed"
