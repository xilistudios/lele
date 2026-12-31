#!/bin/sh
# Regression test for M1: install.sh must be fail-closed when the release
# signature (.sig) is absent (HTTP 404), unless the operator explicitly opts
# out with --allow-unsigned or LELE_ALLOW_UNSIGNED=1.
#
# Serves a local release mirror with `python3 -m http.server` and runs a copy
# of install.sh whose download base URL is rewritten to that mirror (the
# signature/checksum logic under test is untouched). Installs go to a
# throwaway --prefix under a mktemp directory; nothing on the host is touched.
#
# Cases:
#   (a) no .sig, no opt-out        -> exit != 0, no binary installed
#   (b) no .sig + --allow-unsigned -> exit 0, binary installed
#   (c) invalid .sig               -> exit != 0, no binary installed
#   (d) no .sig + LELE_ALLOW_UNSIGNED=1 -> exit 0, binary installed
#
# Usage: sh tests/install-signature-test.sh   (or: bash tests/install-signature-test.sh)
# Exit status: 0 when every case passes (skips are reported, not failures).

set -u

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
INSTALL_SH="$REPO_ROOT/install.sh"

VERSION="v9.9.9"
VERSION_NUM="9.9.9"
BINARY="lele"

PASS=0
FAIL=0
SKIP=0

pass() { PASS=$((PASS + 1)); printf 'PASS: %s\n' "$1"; }
fail() { FAIL=$((FAIL + 1)); printf 'FAIL: %s\n' "$1"; }
skip() { SKIP=$((SKIP + 1)); printf 'SKIP: %s\n' "$1"; }

# check <description> <condition...>: condition is a shell command string.
check() {
  desc="$1"; shift
  if "$@"; then pass "$desc"; else fail "$desc"; fi
}

file_contains() { grep -qF -- "$2" "$1" 2>/dev/null; }
not_exists() { [ ! -e "$1" ]; }
is_executable() { [ -x "$1" ]; }

# ── Preconditions ────────────────────────────────────────────────────

for tool in python3 tar curl mktemp; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    printf 'FAIL: required tool %s is not available\n' "$tool"
    exit 1
  fi
done
if [ ! -f "$INSTALL_SH" ]; then
  printf 'FAIL: %s not found\n' "$INSTALL_SH"
  exit 1
fi

# Syntax must be valid for both interpreters the script is used with.
if bash -n "$INSTALL_SH" 2>/dev/null; then
  pass "bash -n install.sh"
else
  fail "bash -n install.sh"
fi
if sh -n "$INSTALL_SH" 2>/dev/null; then
  pass "sh -n install.sh"
else
  fail "sh -n install.sh"
fi

# Platform mapping, mirroring detect_os/detect_arch in install.sh.
case "$(uname -s)" in
  Linux*)  OS="Linux" ;;
  Darwin*) OS="Darwin" ;;
  *) printf 'SKIP: unsupported OS %s for this test\n' "$(uname -s)"; exit 0 ;;
esac
case "$(uname -m)" in
  x86_64|amd64)  ARCH="x86_64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) printf 'SKIP: unsupported arch %s for this test\n' "$(uname -m)"; exit 0 ;;
esac

ARCHIVE="${BINARY}_${OS}_${ARCH}.tar.gz"
CHECKSUMS="${BINARY}_${VERSION_NUM}_checksums.txt"
SIGNATURE="${CHECKSUMS}.sig"

WORK=$(mktemp -d)
HTTP_PID=""
cleanup() {
  if [ -n "$HTTP_PID" ]; then
    kill "$HTTP_PID" 2>/dev/null || true
    wait "$HTTP_PID" 2>/dev/null || true
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT INT TERM

WWW="$WORK/www"
HOME_DIR="$WORK/home"
TMP_ROOT="$WORK/tmp"
mkdir -p "$WWW" "$HOME_DIR" "$TMP_ROOT"

# ── Build release assets ─────────────────────────────────────────────

STAGE="$WORK/stage"
mkdir -p "$STAGE"
printf '#!/bin/sh\necho lele %s\n' "$VERSION_NUM" > "$STAGE/$BINARY"
chmod +x "$STAGE/$BINARY"
tar -czf "$WWW/$ARCHIVE" -C "$STAGE" "$BINARY"

if command -v sha256sum >/dev/null 2>&1; then
  SUM=$(sha256sum "$WWW/$ARCHIVE" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  SUM=$(shasum -a 256 "$WWW/$ARCHIVE" | awk '{print $1}')
else
  printf 'FAIL: no sha256sum/shasum available\n'
  exit 1
fi
printf '%s  %s\n' "$SUM" "$ARCHIVE" > "$WWW/$CHECKSUMS"

# ── Start local mirror ───────────────────────────────────────────────

PORT=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')
python3 -m http.server "$PORT" --bind 127.0.0.1 --directory "$WWW" >"$WORK/http.log" 2>&1 &
HTTP_PID=$!

attempt=0
while [ "$attempt" -lt 50 ]; do
  if curl -fsS -o /dev/null "http://127.0.0.1:$PORT/$CHECKSUMS" 2>/dev/null; then
    break
  fi
  attempt=$((attempt + 1))
  sleep 0.2
done
if ! curl -fsS -o /dev/null "http://127.0.0.1:$PORT/$CHECKSUMS" 2>/dev/null; then
  printf 'FAIL: local HTTP mirror did not come up on port %s\n' "$PORT"
  cat "$WORK/http.log" >&2 || true
  exit 1
fi
pass "local HTTP mirror serving $WWW on 127.0.0.1:$PORT"

# ── Copy of install.sh pointed at the mirror ─────────────────────────
# Only the download base URL is rewritten; every signature/checksum
# decision in the copy is the code under test.

INSTALL_COPY="$WORK/install.sh"
cp "$INSTALL_SH" "$INSTALL_COPY"
python3 - "$INSTALL_COPY" "$PORT" <<'PY'
import sys
path, port = sys.argv[1], sys.argv[2]
with open(path) as fh:
    text = fh.read()
old = "https://github.com/${REPO}/releases/download/${VERSION}/"
new = f"http://127.0.0.1:{port}/"
if text.count(old) != 2:
    sys.exit(f"expected 2 download base URLs in install.sh, found {text.count(old)}")
with open(path, "w") as fh:
    fh.write(text.replace(old, new))
PY
if [ $? -ne 0 ]; then
  fail "rewriting download base URL in install.sh copy"
  exit 1
fi
chmod +x "$INSTALL_COPY"
if grep -qF "http://127.0.0.1:$PORT/" "$INSTALL_COPY"; then
  pass "install.sh copy points at the local mirror"
else
  fail "install.sh copy points at the local mirror"
fi

# run_install <prefix> [extra install.sh args...]
# Captures combined output to <prefix>.log and sets RUN_RC.
run_install() {
  prefix="$1"; shift
  HOME="$HOME_DIR" TMPDIR="$TMP_ROOT" sh "$INSTALL_COPY" \
    --version "$VERSION" --prefix "$prefix" "$@" >"$prefix.log" 2>&1
  RUN_RC=$?
}

# ── (a) Missing .sig, no opt-out: must fail closed ───────────────────

rm -f "$WWW/$SIGNATURE"
PREFIX_A="$WORK/prefix-a"
run_install "$PREFIX_A"
printf '%s\n' "--- (a) no .sig, no opt-out: exit=$RUN_RC ---"
cat "$PREFIX_A.log" || true
check "(a) missing .sig without opt-out exits non-zero" test "$RUN_RC" -ne 0
check "(a) missing .sig reports 'Release signature not found'" file_contains "$PREFIX_A.log" "Release signature not found"
check "(a) missing .sig refuses an unsigned release" file_contains "$PREFIX_A.log" "Refusing to install an unsigned release"
check "(a) missing .sig mentions --allow-unsigned" file_contains "$PREFIX_A.log" "--allow-unsigned"
check "(a) missing .sig installs no binary" not_exists "$PREFIX_A/bin/$BINARY"

# ── (b) Missing .sig + --allow-unsigned: must install ────────────────

PREFIX_B="$WORK/prefix-b"
run_install "$PREFIX_B" --allow-unsigned
printf '%s\n' "--- (b) no .sig + --allow-unsigned: exit=$RUN_RC ---"
cat "$PREFIX_B.log" || true
check "(b) --allow-unsigned installs despite missing .sig" test "$RUN_RC" -eq 0
check "(b) installed binary is executable" is_executable "$PREFIX_B/bin/$BINARY"
check "(b) warns the release is not signed" file_contains "$PREFIX_B.log" "not signed"

# ── (c) Invalid .sig: must fail closed ───────────────────────────────

if command -v openssl >/dev/null 2>&1 && openssl pkeyutl -help 2>&1 | grep -q -- '-rawin'; then
  printf 'invalid-signature-not-produced-by-the-pinned-key' > "$WWW/$SIGNATURE"
  PREFIX_C="$WORK/prefix-c"
  run_install "$PREFIX_C"
  printf '%s\n' "--- (c) invalid .sig: exit=$RUN_RC ---"
  cat "$PREFIX_C.log" || true
  check "(c) invalid .sig exits non-zero" test "$RUN_RC" -ne 0
  check "(c) invalid .sig reports verification failure" file_contains "$PREFIX_C.log" "Release signature verification failed"
  check "(c) invalid .sig installs no binary" not_exists "$PREFIX_C/bin/$BINARY"
else
  skip "(c) invalid .sig: openssl >= 3.0 (-rawin) not available, cannot distinguish invalid from unverifiable"
fi

# ── (d) Missing .sig + LELE_ALLOW_UNSIGNED=1: must install ──────────

rm -f "$WWW/$SIGNATURE"
PREFIX_D="$WORK/prefix-d"
HOME="$HOME_DIR" TMPDIR="$TMP_ROOT" LELE_ALLOW_UNSIGNED=1 sh "$INSTALL_COPY" \
  --version "$VERSION" --prefix "$PREFIX_D" >"$PREFIX_D.log" 2>&1
RUN_RC=$?
printf '%s\n' "--- (d) no .sig + LELE_ALLOW_UNSIGNED=1: exit=$RUN_RC ---"
cat "$PREFIX_D.log" || true
check "(d) LELE_ALLOW_UNSIGNED=1 installs despite missing .sig" test "$RUN_RC" -eq 0
check "(d) installed binary is executable" is_executable "$PREFIX_D/bin/$BINARY"

# ── Help documents the opt-out ───────────────────────────────────────

if sh "$INSTALL_COPY" --help >"$WORK/help.log" 2>&1 && grep -qF -- '--allow-unsigned' "$WORK/help.log"; then
  pass "--help documents --allow-unsigned"
else
  fail "--help documents --allow-unsigned"
fi

printf '\nSummary: %s passed, %s failed, %s skipped\n' "$PASS" "$FAIL" "$SKIP"
[ "$FAIL" -eq 0 ]
