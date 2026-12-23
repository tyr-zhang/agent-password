#!/usr/bin/env bash
# Shared helpers for the agent-pwd skill's one-shot action scripts.
# Contract: stdout is the CLI's JSON only; diagnostics go to stderr.

AGENT_PWD_BIN="${AGENT_PWD_BIN:-agent-pwd}"
EXTRA=()

die() {
  local code="$1"
  shift
  printf '{"ok":false,"error":{"code":%d,"message":"%s"}}\n' "$code" "$*" >&2
  exit "$code"
}

require_bin() {
  command -v "$AGENT_PWD_BIN" >/dev/null 2>&1 || die 1 "agent-pwd binary not found: $AGENT_PWD_BIN"
}

# parse_common consumes --vault/--cred and leaves positional arguments in
# POSITIONAL. Extra flags are consumed by each script before calling this.
parse_common() {
  vault=""
  cred=""
  POSITIONAL=()
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --vault)
        [ "$#" -ge 2 ] || die 1 "--vault needs a value"
        vault="$2"
        shift 2
        ;;
      --vault=*)
        vault="${1#*=}"
        shift
        ;;
      --cred)
        [ "$#" -ge 2 ] || die 1 "--cred needs a value"
        cred="$2"
        shift 2
        ;;
      --cred=*)
        cred="${1#*=}"
        shift
        ;;
      --)
        shift
        POSITIONAL=("$@")
        break
        ;;
      *)
        die 1 "unknown flag $1"
        ;;
    esac
  done
  [ -n "$vault" ] || die 1 "--vault is required"
  [ -n "$cred" ] || die 1 "--cred is required"
}

# unlock_if_locked reads the vault status. A locked vault is unlocked only
# when the user has supplied AGENT_PWD_<VAULT>; the value is never printed,
# logged, or passed to any child other than the CLI's unlock command.
unlock_if_locked() {
  local status unlocked env_name master
  env_name="AGENT_PWD_$(printf '%s' "$vault" | tr '[:lower:]-.' '[:upper:]__')"
  master="$(printenv "$env_name" 2>/dev/null || true)"
  status="$("$AGENT_PWD_BIN" --vault "$vault" status 2>/dev/null)" || die 20 "cannot read vault status"
  unlocked="$(printf '%s\n' "$status" | python3 -c '
import json, sys
try:
    print("yes" if json.load(sys.stdin).get("unlocked") else "no")
except Exception:
    print("bad")
' 2>/dev/null)" || die 1 "invalid status response"
  case "$unlocked" in
    yes) return 0 ;;
    bad) die 1 "invalid status response" ;;
  esac
  [ -n "$master" ] || die 20 "vault is locked; set $env_name or unlock it first"
  "$AGENT_PWD_BIN" --vault "$vault" unlock --password "$master" >/dev/null || die 20 "unlock failed"
}

# run_action appends positional arguments only when present, which keeps the
# scripts working under bash 3.2 with `set -u`.
run_action() {
  local cmd=("$AGENT_PWD_BIN" --vault "$vault")
  while [ "$#" -gt 0 ]; do
    cmd+=("$1")
    shift
  done
  if [ "${#EXTRA[@]}" -gt 0 ]; then
    cmd+=("${EXTRA[@]}")
  fi
  if [ "${#POSITIONAL[@]}" -gt 0 ]; then
    cmd+=(-- "${POSITIONAL[@]}")
  fi
  exec "${cmd[@]}"
}
