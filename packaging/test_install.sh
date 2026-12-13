#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
INSTALL_SH="${SCRIPT_DIR}/install.sh"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

assert_eq() {
  local expected="$1"
  local actual="$2"
  local msg="$3"
  if [ "$expected" != "$actual" ]; then
    echo "FAIL: ${msg}: expected '${expected}', got '${actual}'" >&2
    exit 1
  fi
}

check_dry_run() {
  local os_val="$1"
  local arch_val="$2"
  local exp_artifact="$3"
  local out
  out="$(VERSION=0.1.0 GOGRAFT_TEST_OS="$os_val" GOGRAFT_TEST_ARCH="$arch_val" bash "$INSTALL_SH" --dry-run)"
  local artifact
  artifact="$(printf '%s\n' "$out" | sed -n 's/^artifact=//p')"
  assert_eq "$exp_artifact" "$artifact" "${os_val}/${arch_val}"
}

check_dry_run "Linux" "x86_64" "gograft_0.1.0_Linux_x86_64.tar.gz"
check_dry_run "Linux" "aarch64" "gograft_0.1.0_Linux_arm64.tar.gz"
check_dry_run "Darwin" "x86_64" "gograft_0.1.0_macOS_x86_64.tar.gz"
check_dry_run "Darwin" "arm64" "gograft_0.1.0_macOS_arm64.tar.gz"

if VERSION=0.1.0 GOGRAFT_TEST_OS="Linux" GOGRAFT_TEST_ARCH="armv7l" bash "$INSTALL_SH" --dry-run >/dev/null 2>&1; then
  echo "FAIL: expected unsupported architecture armv7l to fail" >&2
  exit 1
fi

# End-to-end local mock archive tests (Cosign failure, checksum mismatch, verified install)
TMP_ROOT="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_ROOT"
}
trap cleanup EXIT

OS_NAME="$(uname -s)"
case "$OS_NAME" in
  Linux) TEST_OS="Linux" ;;
  Darwin) TEST_OS="macOS" ;;
  *)
    echo "SKIP: E2E mock archive test on unsupported uname '$OS_NAME'"
    exit 0
    ;;
esac

RAW_ARCH="$(uname -m)"
case "$RAW_ARCH" in
  x86_64|amd64) TEST_ARCH="x86_64" ;;
  arm64|aarch64) TEST_ARCH="arm64" ;;
  *)
    echo "SKIP: E2E mock archive test on unsupported arch '$RAW_ARCH'"
    exit 0
    ;;
esac

MOCK_RELEASE="${TMP_ROOT}/release/v0.1.0"
BUILD_DIR="${TMP_ROOT}/build"
INSTALL_DIR="${TMP_ROOT}/installed"
BIN_PASS="${TMP_ROOT}/bin-pass"
BIN_FAIL="${TMP_ROOT}/bin-fail"
mkdir -p "$MOCK_RELEASE" "$BUILD_DIR" "$INSTALL_DIR" "$BIN_PASS" "$BIN_FAIL"

go build -ldflags "-X main.Version=0.1.0" -o "${BUILD_DIR}/gograft" "${REPO_ROOT}/cmd/gograft"

ARTIFACT="gograft_0.1.0_${TEST_OS}_${TEST_ARCH}.tar.gz"
tar -czf "${MOCK_RELEASE}/${ARTIFACT}" -C "$BUILD_DIR" gograft

if command -v sha256sum >/dev/null 2>&1; then
  REAL_HASH="$(sha256sum "${MOCK_RELEASE}/${ARTIFACT}" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  REAL_HASH="$(shasum -a 256 "${MOCK_RELEASE}/${ARTIFACT}" | awk '{print $1}')"
else
  echo "FAIL: neither sha256sum nor shasum found" >&2
  exit 1
fi
BAD_HASH="0000000000000000000000000000000000000000000000000000000000000000"

printf '{"mock":"bundle"}\n' > "${MOCK_RELEASE}/checksums.txt.sigstore.json"

cat > "${BIN_PASS}/cosign" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "${BIN_PASS}/cosign"

cat > "${BIN_FAIL}/cosign" <<'EOF'
#!/usr/bin/env bash
exit 1
EOF
chmod +x "${BIN_FAIL}/cosign"

BASE_URL="file://${TMP_ROOT}/release"

# 0. Missing cosign must abort fail-closed when --skip-cosign is not passed
EMPTY_BIN="${TMP_ROOT}/empty-bin"
mkdir -p "$EMPTY_BIN"
if PATH="${EMPTY_BIN}:/usr/bin:/bin" GOGRAFT_BASE_URL="$BASE_URL" \
  bash -c 'command -v cosign >/dev/null 2>&1' ; then
  echo "SKIP: cosign exists in /usr/bin or /bin; skipping missing-cosign check"
else
  if PATH="${EMPTY_BIN}:/usr/bin:/bin" GOGRAFT_BASE_URL="$BASE_URL" \
    bash "$INSTALL_SH" --version 0.1.0 --install-dir "$INSTALL_DIR" >/dev/null 2>&1; then
    echo "FAIL: expected missing cosign to abort installation" >&2
    exit 1
  fi
fi

# 1. Cosign verification failure must abort fail-closed
printf '%s  %s\n' "$REAL_HASH" "$ARTIFACT" > "${MOCK_RELEASE}/checksums.txt"
if PATH="${BIN_FAIL}:${PATH}" GOGRAFT_BASE_URL="$BASE_URL" \
  bash "$INSTALL_SH" --version 0.1.0 --install-dir "$INSTALL_DIR" >/dev/null 2>&1; then
  echo "FAIL: expected Cosign verification failure to abort installation" >&2
  exit 1
fi
if [ -e "${INSTALL_DIR}/gograft" ]; then
  echo "FAIL: binary must not be installed when Cosign verification fails" >&2
  exit 1
fi

# 2. Checksum mismatch must abort fail-closed
printf '%s  %s\n' "$BAD_HASH" "$ARTIFACT" > "${MOCK_RELEASE}/checksums.txt"
if PATH="${BIN_PASS}:${PATH}" GOGRAFT_BASE_URL="$BASE_URL" \
  bash "$INSTALL_SH" --version 0.1.0 --install-dir "$INSTALL_DIR" >/dev/null 2>&1; then
  echo "FAIL: expected SHA-256 checksum mismatch to abort installation" >&2
  exit 1
fi
if [ -e "${INSTALL_DIR}/gograft" ]; then
  echo "FAIL: binary must not be installed when checksum verification fails" >&2
  exit 1
fi

# 3. Successful verified installation (Cosign + SHA-256, ignoring .sbom.json substring matches)
printf '%s  %s\n%s  %s.sbom.json\n' "$REAL_HASH" "$ARTIFACT" "$BAD_HASH" "$ARTIFACT" > "${MOCK_RELEASE}/checksums.txt"
PATH="${BIN_PASS}:${PATH}" GOGRAFT_BASE_URL="$BASE_URL" \
  bash "$INSTALL_SH" --version 0.1.0 --install-dir "$INSTALL_DIR" >/dev/null

VERSION_OUT="$("${INSTALL_DIR}/gograft" version)"
case "$VERSION_OUT" in
  "gograft 0.1.0"*) ;;
  *)
    echo "FAIL: unexpected version output: ${VERSION_OUT}" >&2
    exit 1
    ;;
esac

echo "PASS: install.sh platform matrix, Cosign failure, checksum mismatch, and verified install tests passed (${VERSION_OUT})"
