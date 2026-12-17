#!/usr/bin/env bash
# agent-pwd installer for macOS and Linux.
#
#   curl -fsSL https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.sh | bash
#   curl -fsSL https://raw.githubusercontent.com/tyr-zhang/agent-password/main/scripts/install.sh | bash -s -- --version v1.3.0
#
# Environment overrides:
#   AGENT_PWD_VERSION       pin a release tag (e.g. v1.3.0)
#   AGENT_PWD_INSTALL_DIR   install directory (default ~/.local/bin)
#   AGENT_PWD_DOWNLOAD_BASE release download base URL (for mirrors / air-gapped hosts)
set -euo pipefail

REPO="tyr-zhang/agent-password"

say() { printf '==> %s\n' "$*"; }
fail() { printf 'error: %s\n' "$*" >&2; exit 1; }

usage() {
  sed -n '2,12p' "$0"
}

VERSION="${AGENT_PWD_VERSION:-}"
INSTALL_DIR="${AGENT_PWD_INSTALL_DIR:-$HOME/.local/bin}"
BASE_URL="${AGENT_PWD_DOWNLOAD_BASE:-}"

while [ $# -gt 0 ]; do
  case "$1" in
    --version)
      [ $# -ge 2 ] || fail "--version needs a value"
      VERSION="$2"; shift 2
      ;;
    --version=*)
      VERSION="${1#*=}"; shift
      ;;
    -h|--help)
      usage; exit 0
      ;;
    *)
      fail "unknown argument: $1"
      ;;
  esac
done

case "$(uname -s)" in
  Darwin) GOOS=darwin ;;
  Linux)  GOOS=linux ;;
  MINGW*|MSYS*|CYGWIN*) fail "Windows detected: run install.ps1 from PowerShell instead" ;;
  *) fail "unsupported OS: $(uname -s)" ;;
esac
case "$(uname -m)" in
  arm64|aarch64) GOARCH=arm64 ;;
  x86_64|amd64)  GOARCH=amd64 ;;
  *) fail "unsupported architecture: $(uname -m) (releases ship arm64 and amd64)" ;;
esac

if [ -z "$VERSION" ]; then
  say "resolving the latest release"
  # Follow where the releases page points, as `agent-pwd upgrade` does. The
  # API is not asked: its allowance for anonymous callers is small, and it
  # answers 403 long before the download endpoints refuse anyone.
  VERSION="$(curl -fsSIL -o /dev/null -w '%{url_effective}' \
    "https://github.com/$REPO/releases/latest" 2>/dev/null \
    | sed -n 's|.*/tag/||p' | tail -n 1)" || true
  [ -n "$VERSION" ] || fail "could not resolve the latest release (no release published yet, or GitHub unreachable); set AGENT_PWD_VERSION"
fi
case "$VERSION" in v*) ;; *) VERSION="v$VERSION" ;; esac

ASSET="agent-pwd_${VERSION}_${GOOS}_${GOARCH}.tar.gz"
[ -n "$BASE_URL" ] || BASE_URL="https://github.com/$REPO/releases/download/$VERSION"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

say "downloading $ASSET"
curl -fsSL -o "$TMP/$ASSET" "$BASE_URL/$ASSET" \
  || fail "download failed: $BASE_URL/$ASSET (does release $VERSION exist?)"
curl -fsSL -o "$TMP/checksums.txt" "$BASE_URL/checksums.txt" \
  || fail "download failed: $BASE_URL/checksums.txt"

EXPECTED="$(grep -E "^[0-9a-fA-F]{64}  ${ASSET}\$" "$TMP/checksums.txt" | cut -d' ' -f1)"
[ -n "$EXPECTED" ] || fail "no checksum for $ASSET in checksums.txt"
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "$TMP/$ASSET" | cut -d' ' -f1)"
else
  ACTUAL="$(shasum -a 256 "$TMP/$ASSET" | awk '{print $1}')"
fi
[ "$ACTUAL" = "$EXPECTED" ] \
  || fail "checksum mismatch for $ASSET (expected $EXPECTED, got $ACTUAL)"
say "checksum OK"

tar -xzf "$TMP/$ASSET" -C "$TMP"
[ -f "$TMP/agent-pwd" ] || fail "archive did not contain agent-pwd"

mkdir -p "$INSTALL_DIR"
if ! mv "$TMP/agent-pwd" "$INSTALL_DIR/agent-pwd"; then
  fail "could not write to $INSTALL_DIR (permissions? set AGENT_PWD_INSTALL_DIR)"
fi
chmod 0755 "$INSTALL_DIR/agent-pwd"

case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *)
    printf 'note: %s is not on your PATH; add it with:\n  export PATH="%s:$PATH"\n' "$INSTALL_DIR" "$INSTALL_DIR" >&2
    ;;
esac

say "installed agent-pwd to $INSTALL_DIR/agent-pwd"
"$INSTALL_DIR/agent-pwd" version || true

printf '\nNext steps:\n'
printf '  agent-pwd init             # create the vault and master password\n'
printf '  agent-pwd service install  # optional: autostart the daemon\n'
printf '  agent-pwd daemon &         # start the daemon\n'
printf '  agent-pwd unlock           # unlock the session\n'
