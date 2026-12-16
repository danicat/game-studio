---
name: setup-ai
description: >
  Configure intentional Layer 1 AI credentials for Game Studio (Nano Banana 3,
  Gemini Omni 1.2 Flash, and Lyria 3) in ${PLUGIN_DATA}/.env (mode 0600) without
  ever pasting API keys into chat. Activate when the user asks to set up or
  enable AI features for Game Studio, or when Game Studio reports missing
  authentication.
license: Apache-2.0
metadata:
  category: game-dev
  tags: "setup, auth, gemini, vertex-ai, credentials, env, game-studio"
  author: Daniela Petruzalek (daniela@danicat.dev)
  version: "0.7.3"
---

# Set up AI credentials for Game Studio

Game Studio uses `${PLUGIN_DATA}/.env` (`~/.gemini/antigravity/plugin_data/agy-game-studio/.env`, mode `0600`) as the single default source of truth for Layer 1 AI credentials powering **Nano Banana 3** (`image_generate`), **Gemini Omni 1.2 Flash** (`sprite_animate`), and **Lyria** (`music_generate`). Explicit process environment variables override `.env` for CLI and CI runs.

> [!CAUTION]
> **Never ask the user to paste raw API keys or tokens into chat.** Chat transcripts persist on disk. Agents may write non-secret configuration (such as Vertex AI project and location), while raw API keys must be entered directly by the user into the `0600` `.env` file or via the silent-stdin terminal prompt (`scripts/setup-env.sh --api-key`).

---

## 1. Check current status first

Run the secret-free diagnostic check before making changes:

```bash
bash "${PLUGIN_ROOT:-$HOME/.gemini/config/plugins/agy-game-studio}/scripts/setup-env.sh" --check
```

This reports the active backend (`Gemini Developer API`, `Vertex AI / Gemini Enterprise`, or `Not configured`), the resolved source, the exact `.env` path, and Go WebAssembly readiness without printing any secrets.

---

## 2. Choose one authentication backend

Ask the user which backend they want to use if they have not already specified one:

### Option A: Vertex AI / Gemini Enterprise (Application Default Credentials)

1. Have the user authenticate with Google Cloud ADC in their terminal if not already signed in:
   ```bash
   gcloud auth application-default login
   ```
2. Write the non-secret enterprise settings to `${PLUGIN_DATA}/.env` (`mode 0600`):
   ```bash
   bash "${PLUGIN_ROOT:-$HOME/.gemini/config/plugins/agy-game-studio}/scripts/setup-env.sh" \
     --vertex --project "<gcp-project-id>" --location "global"
   ```
   Use `"global"` as the location when running Gemini Omni 1.2 Flash or Nano Banana 3 models that require the global Vertex AI endpoint.

### Option B: Gemini Developer API (API Key)

Never pass the key as a command-line argument or paste it into chat. Give the user one of these two direct paths:

1. **Silent terminal prompt** (writes directly to `0600` `.env` using `read -rs`):
   ```bash
   bash "${PLUGIN_ROOT:-$HOME/.gemini/config/plugins/agy-game-studio}/scripts/setup-env.sh" --api-key
   ```
2. **Edit `.env` directly**: Open Game Studio Settings (`⌘,`) and click **Open `.env`** (or run `setup-env.sh --init` to create a commented `0600` template at `~/.gemini/antigravity/plugin_data/agy-game-studio/.env`), uncomment `GEMINI_API_KEY="..."`, and save.

---

## 3. Verify and hot-reload without restarting

Run the secret-free check again to confirm the exact same Layer 1 resolver used by live tool calls detects the credentials:

```bash
bash "${PLUGIN_ROOT:-$HOME/.gemini/config/plugins/agy-game-studio}/scripts/setup-env.sh" --check
```

If Game Studio is already open in the side pane, click **Refresh Status** inside Settings (`⌘,`) to hot-reload `.env` in place without restarting the MCP server.
