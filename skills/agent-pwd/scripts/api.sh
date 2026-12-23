#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"

EXTRA=()
REMAIN=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --data|--header)
      [ "$#" -ge 2 ] || die 1 "$1 needs a value"
      EXTRA+=("$1" "$2")
      shift 2
      ;;
    --data=*|--header=*)
      EXTRA+=("$1")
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
run_action api call --cred "$cred"
