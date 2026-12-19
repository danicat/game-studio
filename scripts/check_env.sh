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

# ==============================================================================
# Antigravity 2D Game Studio (game-studio): Environment Doctor Script
# Validates required toolchain, WASM runtime assets, and optional tooling.
# ==============================================================================

set -euo pipefail

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  cat <<EOF
Usage: $(basename "$0")

Validates local environment prerequisites for Antigravity 2D Game Studio:
  - go (Go 1.26+ compiler for WASM builds and the bundled MCP engine server)
  - wasm_exec.js (Go WebAssembly runtime support in GOROOT)
  - node (Node.js 18+ runtime for bin/launch.mjs and Playtest MCP App UI builds)
  - godoctor (Optional/Recommended: Go verification, linting, and mutation testing)
  - kungfu (Optional/Recommended: On-demand agent skills gateway)
  - gemini auth (Optional: Gemini API or Vertex AI / Gemini Enterprise credentials in plugin_data/.env for image_generate, sprite_animate, and music_generate)
EOF
  exit 0
fi

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
BOLD='\033[1m'
NC='\033[0m'

ERRORS=0
WARNINGS=0
REMEDIATIONS=()
NOTES=()

is_unset_value() {
  local val="${1:-}"
  [[ -z "$val" || "$val" =~ ^\$\{[^}]+\}$ ]]
}

extract_check_field() {
  local out="$1"
  local label="$2"
  printf '%s\n' "$out" | awk -v lbl="${label}:" '
    index($0, lbl) == 1 {
      val = substr($0, length(lbl) + 1)
      sub(/^[[:space:]]+/, "", val)
      sub(/[[:space:]]+$/, "", val)
      print val
      exit
    }
  '
}

record_row() {
  local component="$1"
  local status="$2"
  local details="$3"
  local fix="${4:-}"

  local color="$GREEN"
  if [[ "$status" == "FAIL" ]]; then
    color="$RED"
    ERRORS=$((ERRORS + 1))
    REMEDIATIONS+=("${BOLD}${component}${NC}: ${fix}")
  elif [[ "$status" == "WARN" ]]; then
    color="$YELLOW"
    WARNINGS=$((WARNINGS + 1))
    [[ -n "$fix" ]] && NOTES+=("${BOLD}${component}${NC}: ${fix}")
  fi

  printf "│ %-22s │ ${color}%-6s${NC} │ %-44s │\n" "$component" "$status" "${details:0:44}"
}

echo -e "${BLUE}${BOLD}==================================================================================${NC}"
echo -e "${BLUE}${BOLD}        Antigravity 2D Game Studio (game-studio): Environment Doctor        ${NC}"
echo -e "${BLUE}${BOLD}==================================================================================${NC}"
echo ""
printf "┌────────────────────────┬────────┬──────────────────────────────────────────────┐\n"
printf "│ %-22s │ %-6s │ %-44s │\n" "Component" "Status" "Details"
printf "├────────────────────────┼────────┼──────────────────────────────────────────────┤\n"

# 1. Check Go (1.26+)
if command -v go >/dev/null 2>&1; then
  GO_RAW="$(go version | awk '{print $3}')"
  GO_VER="${GO_RAW#go}"
  GO_MAJOR="$(echo "$GO_VER" | cut -d. -f1)"
  GO_MINOR="$(echo "$GO_VER" | cut -d. -f2)"
  if [[ "$GO_MAJOR" -gt 1 ]] || { [[ "$GO_MAJOR" -eq 1 ]] && [[ "$GO_MINOR" -ge 26 ]]; }; then
    record_row "go" "PASS" "Go ${GO_VER} installed"
  else
    record_row "go" "FAIL" "Go ${GO_VER} found (1.26+ required)" \
      "Upgrade Go to 1.26+: 'brew upgrade go' or download from https://go.dev/dl/"
  fi
else
  record_row "go" "FAIL" "go binary not found in PATH" \
    "Install Go 1.26+: 'brew install go' or download from https://go.dev/dl/"
fi

# 2. Check Go WebAssembly Support (wasm_exec.js)
if command -v go >/dev/null 2>&1; then
  GOROOT_PATH="$(go env GOROOT)"
  if [[ -f "${GOROOT_PATH}/lib/wasm/wasm_exec.js" ]]; then
    record_row "wasm_exec.js" "PASS" "Found in GOROOT/lib/wasm/wasm_exec.js"
  elif [[ -f "${GOROOT_PATH}/misc/wasm/wasm_exec.js" ]]; then
    record_row "wasm_exec.js" "PASS" "Found in GOROOT/misc/wasm/wasm_exec.js"
  else
    record_row "wasm_exec.js" "FAIL" "Missing wasm_exec.js in ${GOROOT_PATH}" \
      "Reinstall Go 1.26+ standard library from https://go.dev/dl/"
  fi
else
  record_row "wasm_exec.js" "FAIL" "Cannot check (go not installed)" \
    "Install Go 1.26+ first"
fi

# 3. Check Node.js 18+ (for bin/launch.mjs launcher and Playtest MCP App UI build)
if command -v node >/dev/null 2>&1; then
  NODE_VER="$(node --version 2>&1 | head -n1)"
  NODE_MAJOR="${NODE_VER#v}"
  NODE_MAJOR="${NODE_MAJOR%%.*}"
  if [[ "$NODE_MAJOR" =~ ^[0-9]+$ ]] && [[ "$NODE_MAJOR" -ge 18 ]]; then
    record_row "node" "PASS" "Node.js ${NODE_VER}"
  else
    record_row "node" "FAIL" "Node.js ${NODE_VER} found (18+ required)" \
      "Upgrade Node.js to 18+: 'brew upgrade node' or https://nodejs.org/"
  fi
else
  record_row "node" "FAIL" "node binary not found in PATH" \
    "Install Node.js 18+: 'brew install node' or https://nodejs.org/"
fi

# 4. Check godoctor (Recommended / Optional)
if command -v godoctor >/dev/null 2>&1; then
  GD_PATH="$(command -v godoctor)"
  record_row "godoctor (optional)" "PASS" "Found (${GD_PATH:0:36})"
else
  record_row "godoctor (optional)" "WARN" "Not installed (recommended)" \
    "Optional: 'go install github.com/danicat/godoctor/cmd/godoctor@latest'"
fi

# 5. Check kungfu (Recommended / Optional)
if command -v kungfu >/dev/null 2>&1; then
  KF_PATH="$(command -v kungfu)"
  record_row "kungfu (optional)" "PASS" "Found (${KF_PATH:0:36})"
else
  record_row "kungfu (optional)" "WARN" "Not installed (recommended)" \
    "Optional: 'go install github.com/danicat/kungfu@latest'"
fi

# 6. Check Gemini / Vertex AI Auth (Optional, for image_generate, sprite_animate, and music_generate)
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
PLUGIN_DATA_DIR="${PLUGIN_DATA:-}"
if is_unset_value "$PLUGIN_DATA_DIR"; then
  PLUGIN_DATA_DIR="${HOME}/.gemini/antigravity/plugin_data/game-studio"
fi
ENV_FILE="${PLUGIN_DATA_DIR}/.env"
AUTH_SETUP_HINT="Open Configure AI support in Game Studio Settings (⌘,) or run 'node bin/launch.mjs setup auth --check'"

HAS_READY_BINARY=false
if [[ -x "${REPO_ROOT}/bin/game-studio-mcp" ]]; then
  HAS_READY_BINARY=true
elif [[ -f "${REPO_ROOT}/plugin.json" ]]; then
  PLUGIN_VER="$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "${REPO_ROOT}/plugin.json" | head -n 1)"
  PLUGIN_VER="${PLUGIN_VER#v}"
  if [[ -n "$PLUGIN_VER" ]] && compgen -G "${PLUGIN_DATA_DIR}/bin/game-studio-mcp-v${PLUGIN_VER}-*" >/dev/null 2>&1; then
    HAS_READY_BINARY=true
  fi
fi

AUTH_OUT=""
AUTH_RC=0
if [[ "$HAS_READY_BINARY" == "true" ]] && command -v node >/dev/null 2>&1 && [[ -f "${REPO_ROOT}/bin/launch.mjs" ]]; then
  AUTH_OUT="$(node "${REPO_ROOT}/bin/launch.mjs" setup auth --check --data-dir "${PLUGIN_DATA_DIR}" 2>/dev/null)" || AUTH_RC=$?
elif command -v go >/dev/null 2>&1 && [[ -f "${REPO_ROOT}/mcp/go.mod" ]]; then
  AUTH_OUT="$(go run -C "${REPO_ROOT}/mcp" . setup auth --check --data-dir "${PLUGIN_DATA_DIR}" 2>/dev/null)" || AUTH_RC=$?
fi

if [[ -n "$AUTH_OUT" ]]; then
  AUTH_STATUS="$(extract_check_field "$AUTH_OUT" "Status")"
  AUTH_SOURCE="$(extract_check_field "$AUTH_OUT" "Source")"
  AUTH_PROJECT="$(extract_check_field "$AUTH_OUT" "Project")"
  if [[ "$AUTH_RC" -eq 0 ]]; then
    if [[ "$AUTH_SOURCE" == "$ENV_FILE" || "$AUTH_SOURCE" == */.env ]]; then
      AUTH_SOURCE="plugin_data/.env"
    fi
    if [[ -n "$AUTH_PROJECT" && "$AUTH_PROJECT" != "(none)" ]]; then
      AUTH_SUMMARY="${AUTH_STATUS:-Configured} (${AUTH_PROJECT})"
    elif [[ -n "$AUTH_SOURCE" ]]; then
      AUTH_SUMMARY="${AUTH_STATUS:-Configured} (${AUTH_SOURCE})"
    else
      AUTH_SUMMARY="${AUTH_STATUS:-Configured}"
    fi
    record_row "gemini auth (optional)" "PASS" "$AUTH_SUMMARY"
  else
    record_row "gemini auth (optional)" "WARN" "${AUTH_STATUS:-Not configured} (optional for AI tools)" "$AUTH_SETUP_HINT"
  fi
else
  record_row "gemini auth (optional)" "WARN" "Unable to verify (run setup auth --check)" "$AUTH_SETUP_HINT"
fi
printf "└────────────────────────┴────────┴──────────────────────────────────────────────┘\n"

if [[ "$WARNINGS" -gt 0 ]]; then
  echo ""
  echo -e "${YELLOW}${BOLD}Optional Recommendations:${NC}"
  for note in "${NOTES[@]}"; do
    echo -e "  • ${note}"
  done
fi

if [[ "$ERRORS" -gt 0 ]]; then
  echo ""
  echo -e "${RED}${BOLD}❌ ENVIRONMENT CHECK FAILED: ${ERRORS} required check(s) did not pass.${NC}"
  echo -e "${YELLOW}${BOLD}Actionable Remediation Steps:${NC}"
  for fix in "${REMEDIATIONS[@]}"; do
    echo -e "  • ${fix}"
  done
  exit 1
fi

echo ""
echo -e "${GREEN}${BOLD}✅ ENVIRONMENT CHECK PASSED: All required tools are ready.${NC}"
exit 0
