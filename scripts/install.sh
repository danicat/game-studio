#!/usr/bin/env bash
# Copyright 2026 Daniela Petruzalek
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

set -euo pipefail

REPO="danicat/game-studio"
VERSION=""
TARGET_DIR="${HOME}/.gemini/config/plugins/game-studio"

usage() {
  cat <<EOF
Install game-studio plugin from GitHub Releases.

Usage:
  install.sh [--version <tag>] [--dir <path>]

Options:
  --version <tag>  Release tag to install (defaults to latest GitHub release)
  --dir <path>     Target plugin directory (default: ${TARGET_DIR})
  -h, --help       Show this help message
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version)
      [ $# -ge 2 ] || { echo "ERROR: --version requires an argument" >&2; exit 1; }
      VERSION="$2"
      shift 2
      ;;
    --dir)
      [ $# -ge 2 ] || { echo "ERROR: --dir requires an argument" >&2; exit 1; }
      TARGET_DIR="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "ERROR: Unknown argument: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

for cmd in curl tar; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "ERROR: Required command '$cmd' not found in PATH." >&2
    exit 1
  fi
done

UNAME_S="$(uname -s)"
UNAME_M="$(uname -m)"

case "$UNAME_S" in
  Darwin) OS="darwin" ;;
  Linux)  OS="linux" ;;
  *)
    echo "ERROR: Unsupported OS '$UNAME_S'. Supported: macOS (darwin) and Linux. Windows users can download the .zip archive from GitHub Releases." >&2
    exit 1
    ;;
esac

case "$UNAME_M" in
  arm64|aarch64) ARCH="arm64" ;;
  x86_64|amd64)  ARCH="amd64" ;;
  *)
    echo "ERROR: Unsupported architecture '$UNAME_M'. Supported: arm64, amd64." >&2
    exit 1
    ;;
esac

if [ -z "$VERSION" ]; then
  API_URL="https://api.github.com/repos/${REPO}/releases/latest"
  VERSION="$(curl -fsSL "$API_URL" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
  if [ -z "$VERSION" ]; then
    echo "ERROR: Failed to resolve latest release tag from ${API_URL}." >&2
    exit 1
  fi
fi

ARCHIVE_NAME="game-studio-${VERSION}.tar.gz"
BINARY_ASSET="game-studio-mcp-${VERSION}-${OS}-${ARCH}"
BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

verify_sha256() {
  local asset_name="$1"
  local file_path="$2"
  local expected_sha actual_sha
  expected_sha="$(awk -v name="$asset_name" '$2 == name { print $1 }' "${TMP_DIR}/checksums.txt")"
  if [ -z "$expected_sha" ]; then
    echo "ERROR: Checksum entry for '${asset_name}' not found in checksums.txt." >&2
    exit 1
  fi
  if command -v shasum >/dev/null 2>&1; then
    actual_sha="$(shasum -a 256 "$file_path" | awk '{print $1}')"
  elif command -v sha256sum >/dev/null 2>&1; then
    actual_sha="$(sha256sum "$file_path" | awk '{print $1}')"
  else
    echo "ERROR: Neither shasum nor sha256sum is installed; cannot verify download integrity." >&2
    exit 1
  fi
  if [ "$actual_sha" != "$expected_sha" ]; then
    echo "ERROR: SHA-256 mismatch for ${asset_name} (expected ${expected_sha}, got ${actual_sha})." >&2
    exit 1
  fi
}

echo "Downloading ${ARCHIVE_NAME} and ${BINARY_ASSET} (${VERSION})..."
curl -fsSL -o "${TMP_DIR}/${ARCHIVE_NAME}" "${BASE_URL}/${ARCHIVE_NAME}"
curl -fsSL -o "${TMP_DIR}/${BINARY_ASSET}" "${BASE_URL}/${BINARY_ASSET}"
curl -fsSL -o "${TMP_DIR}/checksums.txt" "${BASE_URL}/checksums.txt"

verify_sha256 "$ARCHIVE_NAME" "${TMP_DIR}/${ARCHIVE_NAME}"
verify_sha256 "$BINARY_ASSET" "${TMP_DIR}/${BINARY_ASSET}"

STAGE_DIR="${TMP_DIR}/stage"
mkdir -p "$STAGE_DIR"
tar -xzf "${TMP_DIR}/${ARCHIVE_NAME}" -C "$STAGE_DIR"

mkdir -p "${STAGE_DIR}/bin"
mv "${TMP_DIR}/${BINARY_ASSET}" "${STAGE_DIR}/bin/game-studio-mcp"
chmod +x "${STAGE_DIR}/bin/game-studio-mcp"

if [ -f "${STAGE_DIR}/bin/launch.mjs" ]; then
  chmod +x "${STAGE_DIR}/bin/launch.mjs"
  if [ -f "${STAGE_DIR}/bin/launch.config.json" ]; then
    chmod 0644 "${STAGE_DIR}/bin/launch.config.json"
  fi
elif [ -f "${STAGE_DIR}/mcp_config.json" ] && grep -q 'bin/launch\.mjs' "${STAGE_DIR}/mcp_config.json"; then
  echo "ERROR: Extracted archive references bin/launch.mjs in mcp_config.json but is missing bin/launch.mjs." >&2
  exit 1
fi

mkdir -p "$(dirname "$TARGET_DIR")"
if [ -L "$TARGET_DIR" ]; then
  rm -f "$TARGET_DIR"
elif [ -d "$TARGET_DIR" ]; then
  rm -rf "$TARGET_DIR"
fi
mv "$STAGE_DIR" "$TARGET_DIR"

echo "Installed game-studio ${VERSION} (${OS}/${ARCH}) to ${TARGET_DIR}."
