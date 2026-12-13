#!/usr/bin/env bash
set -euo pipefail

REPO="mohammedrefaat/gograft"
API_URL="${GOGRAFT_API_URL:-https://api.github.com/repos/${REPO}/releases/latest}"
BASE_URL="${GOGRAFT_BASE_URL:-https://github.com/${REPO}/releases/download}"
INSTALL_DIR="${GOGRAFT_INSTALL_DIR:-}"
VERSION="${VERSION:-}"
SKIP_COSIGN=0
DRY_RUN=0

usage() {
  cat <<'EOF'
Install gograft from verified GitHub Release artifacts.

Usage:
  install.sh [--version <vX.Y.Z|X.Y.Z>] [--install-dir <dir>] [--skip-cosign] [--dry-run]

Options:
  --version <ver>      Release version to install (default: latest GitHub release)
  --install-dir <dir>  Destination directory (default: /usr/local/bin if writable, else ~/.local/bin)
  --skip-cosign        Skip Cosign signature verification (NOT recommended; reduces trust to SHA-256 only)
  --dry-run            Print resolved OS, arch, version, and artifact URL without downloading
  -h, --help           Show this help message
EOF
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --version)
      [ "$#" -ge 2 ] || { echo "error: --version requires a value" >&2; exit 2; }
      VERSION="$2"
      shift 2
      ;;
    --install-dir)
      [ "$#" -ge 2 ] || { echo "error: --install-dir requires a value" >&2; exit 2; }
      INSTALL_DIR="$2"
      shift 2
      ;;
    --skip-cosign)
      SKIP_COSIGN=1
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

resolve_os() {
  local raw_os="${1:-$(uname -s)}"
  case "$raw_os" in
    Linux|linux) echo "Linux" ;;
    Darwin|darwin) echo "macOS" ;;
    *)
      echo "error: unsupported operating system '${raw_os}'. Supported: Linux, macOS. For Windows use install.ps1." >&2
      return 1
      ;;
  esac
}

resolve_arch() {
  local raw_arch="${1:-$(uname -m)}"
  case "$raw_arch" in
    x86_64|amd64) echo "x86_64" ;;
    arm64|aarch64) echo "arm64" ;;
    *)
      echo "error: unsupported architecture '${raw_arch}'. Supported: x86_64 (amd64), arm64 (aarch64)." >&2
      return 1
      ;;
  esac
}

resolve_latest_version() {
  local json tag
  json="$(curl -fsSL "$API_URL")"
  tag="$(printf '%s\n' "$json" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
  if [ -z "$tag" ]; then
    echo "error: failed to resolve latest release tag from ${API_URL}" >&2
    return 1
  fi
  echo "${tag#v}"
}

OS_NAME="$(resolve_os "${GOGRAFT_TEST_OS:-}")"
ARCH_NAME="$(resolve_arch "${GOGRAFT_TEST_ARCH:-}")"

if [ -z "$VERSION" ]; then
  VERSION="$(resolve_latest_version)"
fi
VERSION="${VERSION#v}"

ARTIFACT="gograft_${VERSION}_${OS_NAME}_${ARCH_NAME}.tar.gz"
RELEASE_URL="${BASE_URL}/v${VERSION}"

if [ "$DRY_RUN" -eq 1 ]; then
  echo "version=${VERSION}"
  echo "os=${OS_NAME}"
  echo "arch=${ARCH_NAME}"
  echo "artifact=${ARTIFACT}"
  echo "url=${RELEASE_URL}/${ARTIFACT}"
  exit 0
fi

if [ "$SKIP_COSIGN" -eq 0 ] && ! command -v cosign >/dev/null 2>&1; then
  cat >&2 <<'EOF'
error: 'cosign' is required for cryptographic signature verification of checksums.txt.
Install cosign (https://docs.sigstore.dev/cosign/system_config/installation/) and re-run,
or pass --skip-cosign to fall back to SHA-256 verification only (NOT equivalent to signed verification).
EOF
  exit 1
fi

TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

echo "Downloading gograft v${VERSION} (${OS_NAME}/${ARCH_NAME})..."
curl -fsSL "${RELEASE_URL}/${ARTIFACT}" -o "${TMP_DIR}/${ARTIFACT}"
curl -fsSL "${RELEASE_URL}/checksums.txt" -o "${TMP_DIR}/checksums.txt"

if [ "$SKIP_COSIGN" -eq 0 ]; then
  curl -fsSL "${RELEASE_URL}/checksums.txt.sigstore.json" -o "${TMP_DIR}/checksums.txt.sigstore.json"
  echo "Verifying Cosign signature bundle..."
  cosign verify-blob \
    --bundle "${TMP_DIR}/checksums.txt.sigstore.json" \
    --certificate-identity-regexp '^https://github\.com/mohammedrefaat/gograft/\.github/workflows/release\.yml@refs/tags/v.*$' \
    --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' \
    "${TMP_DIR}/checksums.txt"
else
  echo "WARNING: --skip-cosign specified. Skipping Sigstore Cosign signature verification!" >&2
fi

echo "Verifying SHA-256 checksum..."
(
  cd "$TMP_DIR"
  CHECKSUM_LINE="$(awk -v file="${ARTIFACT}" '$2 == file { print; exit }' checksums.txt)"
  if [ -z "$CHECKSUM_LINE" ]; then
    echo "error: SHA-256 checksum for ${ARTIFACT} not found in checksums.txt" >&2
    exit 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    printf '%s\n' "$CHECKSUM_LINE" | sha256sum -c -
  elif command -v shasum >/dev/null 2>&1; then
    printf '%s\n' "$CHECKSUM_LINE" | shasum -a 256 -c -
  else
    echo "error: neither sha256sum nor shasum is installed" >&2
    exit 1
  fi
)

tar -xzf "${TMP_DIR}/${ARTIFACT}" -C "$TMP_DIR" gograft

if [ -z "$INSTALL_DIR" ]; then
  if [ -w "/usr/local/bin" ]; then
    INSTALL_DIR="/usr/local/bin"
  else
    INSTALL_DIR="${HOME}/.local/bin"
  fi
fi

mkdir -p "$INSTALL_DIR"
install -m 0755 "${TMP_DIR}/gograft" "${INSTALL_DIR}/gograft"

echo "Installed gograft v${VERSION} to ${INSTALL_DIR}/gograft"
case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ;;
  *)
    echo "Note: add ${INSTALL_DIR} to your PATH:"
    echo "  export PATH=\"${INSTALL_DIR}:\$PATH\""
    ;;
esac

"${INSTALL_DIR}/gograft" version
