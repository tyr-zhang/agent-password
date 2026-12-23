#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"

FIELDS=()
REMAIN=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --field)
      [ "$#" -ge 2 ] || die 1 "--field needs a value"
      FIELDS+=("$1" "$2")
      shift 2
      ;;
    --field=*)
      FIELDS+=("$1")
      shift
      ;;
    --)
      REMAIN+=("$@")
      break
      ;;
    *)
      REMAIN+=("$1")
      shift
      ;;
  esac
done

parse_common "${REMAIN[@]}"
require_bin
unlock_if_locked

issue=("$AGENT_PWD_BIN" --vault "$vault" fill --cred "$cred")
if [ "${#FIELDS[@]}" -gt 0 ]; then
  issue+=("${FIELDS[@]}")
fi
if issued="$("${issue[@]}")"; then
  :
else
  code=$?
  printf '%s\n' "$issued"
  exit "$code"
fi

handle="$(printf '%s\n' "$issued" | python3 -c '
import json, sys
try:
    print(json.load(sys.stdin).get("handle", ""))
except Exception:
    print("")
' 2>/dev/null)" || die 1 "invalid fill response"
[ -n "$handle" ] || die 1 "fill response has no handle"

apply=("$AGENT_PWD_BIN" --vault "$vault" fill apply --handle "$handle")
if [ "${#POSITIONAL[@]}" -gt 0 ]; then
  apply+=(-- "${POSITIONAL[@]}")
fi
exec "${apply[@]}"
