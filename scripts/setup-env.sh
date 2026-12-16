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

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PLUGIN_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
DATA_DIR="${PLUGIN_DATA:-${HOME}/.gemini/antigravity/plugin_data/agy-game-studio}"
ENV_FILE="${DATA_DIR}/.env"
MCP_BIN="${PLUGIN_ROOT}/bin/agy-game-studio-mcp"

usage() {
  cat <<'EOF'
Game Studio Layer 1 AI credential setup (${PLUGIN_DATA}/.env, mode 0600)

Usage:
  setup-env.sh --check
      Verify AI credentials and Go WASM toolchain without printing secrets.
  setup-env.sh --init
      Create a commented mode 0600 .env template if absent (never overwrites).
  setup-env.sh --vertex --project <gcp-project-id> [--location <region>]
      Write non-secret Vertex AI / Gemini Enterprise settings to .env (default location: global).
  setup-env.sh --api-key
      Prompt silently on stdin (read -rs) and save GEMINI_API_KEY to mode 0600 .env.
  setup-env.sh --clear
      Remove the plugin .env file.
EOF
}

write_env_atomic() {
  local content="$1"
  mkdir -p "${DATA_DIR}"
  chmod 700 "${DATA_DIR}"
  local tmp_file
  tmp_file="$(mktemp "${DATA_DIR}/.env.XXXXXX")"
  chmod 600 "${tmp_file}"
  printf '%s' "${content}" > "${tmp_file}"
  mv "${tmp_file}" "${ENV_FILE}"
  chmod 600 "${ENV_FILE}"
}

ensure_template() {
  if [[ -f "${ENV_FILE}" ]]; then
    chmod 600 "${ENV_FILE}"
    echo "Existing .env kept untouched: ${ENV_FILE}"
    return 0
  fi
  local tmpl
  tmpl="# Game Studio Layer 1 AI Credentials (mode 0600)
# Single default source of truth for Nano Banana 3, Gemini Omni 1.2, and Lyria.
# Explicit process environment variables override values in this file for CLI/CI runs.
# Never commit this file or paste raw API keys into chat.
#
# Option 1: Gemini Developer API (API Key)
# GEMINI_API_KEY=\"your-api-key\"
#
# Option 2: Vertex AI / Gemini Enterprise (Application Default Credentials)
# Run \"gcloud auth application-default login\" in your terminal, then set:
# GOOGLE_GENAI_USE_ENTERPRISE=\"true\"
# GOOGLE_CLOUD_PROJECT=\"your-gcp-project-id\"
# GOOGLE_CLOUD_LOCATION=\"global\"
"
  write_env_atomic "${tmpl}"
  echo "Created commented .env template (mode 0600): ${ENV_FILE}"
}

run_check() {
  if [[ -x "${MCP_BIN}" ]]; then
    exec "${MCP_BIN}" --data-dir="${DATA_DIR}" --setup-check
  fi

  local mode="Not configured"
  local source="None"
  local configured=0

  if [[ -n "${GEMINI_API_KEY:-}" || -n "${GOOGLE_API_KEY:-}" ]]; then
    mode="Gemini Developer API"
    source="Process environment"
    configured=1
  elif [[ -n "${GOOGLE_GENAI_USE_ENTERPRISE:-}" || -n "${GOOGLE_GENAI_USE_VERTEXAI:-}" || -n "${GOOGLE_CLOUD_PROJECT:-}" ]]; then
    mode="Vertex AI / Gemini Enterprise"
    source="Process environment"
    configured=1
  elif [[ -f "${ENV_FILE}" ]]; then
    if grep -Eq '^[[:space:]]*(export[[:space:]]+)?(GEMINI_API_KEY|GOOGLE_API_KEY)=[^[:space:]#]+' "${ENV_FILE}"; then
      mode="Gemini Developer API"
      source="${ENV_FILE}"
      configured=1
    elif grep -Eq '^[[:space:]]*(export[[:space:]]+)?(GOOGLE_GENAI_USE_ENTERPRISE|GOOGLE_GENAI_USE_VERTEXAI|GOOGLE_CLOUD_PROJECT)=[^[:space:]#]+' "${ENV_FILE}"; then
      mode="Vertex AI / Gemini Enterprise"
      source="${ENV_FILE}"
      configured=1
    fi
  fi

  echo "AI Backend:   ${mode}"
  echo "Source:       ${source}"
  echo "Env File:     ${ENV_FILE} (exists: $([[ -f "${ENV_FILE}" ]] && echo true || echo false))"
  if [[ "${configured}" -eq 1 ]]; then
    return 0
  fi
  return 1
}

if [[ $# -eq 0 ]]; then
  usage
  exit 1
fi

case "$1" in
  --check)
    run_check
    ;;
  --init)
    ensure_template
    ;;
  --vertex)
    shift
    PROJECT=""
    LOCATION="global"
    while [[ $# -gt 0 ]]; do
      case "$1" in
        --project)
          PROJECT="${2:-}"
          shift 2
          ;;
        --location)
          LOCATION="${2:-global}"
          shift 2
          ;;
        *)
          echo "Unknown argument: $1" >&2
          usage >&2
          exit 1
          ;;
      esac
    done
    if [[ -z "${PROJECT}" ]]; then
      echo "Error: --project <gcp-project-id> is required with --vertex." >&2
      exit 1
    fi
    CONTENT="# Game Studio Layer 1 AI Credentials (mode 0600)
GOOGLE_GENAI_USE_ENTERPRISE=\"true\"
GOOGLE_CLOUD_PROJECT=\"${PROJECT}\"
GOOGLE_CLOUD_LOCATION=\"${LOCATION}\"
"
    write_env_atomic "${CONTENT}"
    echo "Saved Vertex AI / Gemini Enterprise configuration (mode 0600): ${ENV_FILE}"
    ;;
  --api-key)
    if [[ ! -t 0 ]]; then
      echo "Error: --api-key requires an interactive terminal (never pipe keys via chat or shell history)." >&2
      exit 1
    fi
    printf 'Enter GEMINI_API_KEY (input hidden): ' >&2
    IFS= read -rs API_KEY
    printf '\n' >&2
    if [[ -z "${API_KEY}" ]]; then
      echo "Error: empty API key; nothing written." >&2
      exit 1
    fi
    CONTENT="# Game Studio Layer 1 AI Credentials (mode 0600)
GEMINI_API_KEY=\"${API_KEY}\"
"
    write_env_atomic "${CONTENT}"
    echo "Saved GEMINI_API_KEY to mode 0600 .env: ${ENV_FILE}"
    ;;
  --clear)
    if [[ -f "${ENV_FILE}" ]]; then
      rm -f "${ENV_FILE}"
      echo "Removed ${ENV_FILE}"
    else
      echo "No .env file present at ${ENV_FILE}"
    fi
    ;;
  -h|--help)
    usage
    ;;
  *)
    echo "Unknown command: $1" >&2
    usage >&2
    exit 1
    ;;
esac
