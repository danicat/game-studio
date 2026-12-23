# Helper Scripts

This folder contains environment check, release installer, and release automation scripts for this repository.

## `check_env.sh`

Checks that your local machine has the tools needed to build Ebitengine WASM games, compile the Go MCP server, and run Game Studio:

```bash
./scripts/check_env.sh
./scripts/check_env.sh --help
```

* **Required**: `go` (1.26+), `wasm_exec.js` (in `GOROOT`), and `node` (18+, required for `bin/launch.mjs` and Playtest UI builds).
* **Recommended (optional)**: [`godoctor`](https://github.com/danicat/godoctor) and [`kungfu`](https://github.com/danicat/kungfu).
* **Gemini / Vertex AI Auth (optional)**: Checks AI credentials for `image_generate` (Nano Banana 3) and `sprite_animate` (Gemini Omni 1.2 Flash). When a local or cached MCP binary is available, it runs `node bin/launch.mjs setup auth --check`; otherwise it inspects `${PLUGIN_DATA:-~/.gemini/antigravity/plugin_data/game-studio}/.env` (and any process environment overrides). To configure credentials, open **Configure AI support** in Game Studio (**Settings `⌘,`**), edit the `.env` file directly for API keys (using the path from `--path`), or run:

```bash
node bin/launch.mjs setup auth --path
node bin/launch.mjs setup auth --check
node bin/launch.mjs setup auth --enterprise <gcp-project-id> --location global
```

Optional checks emit `WARN` rather than `FAIL`, so `./scripts/check_env.sh` still exits `0` when all required tools pass.

## `install.sh`

Downloads the `game-studio` plugin archive (`game-studio-<tag>.tar.gz`) and prebuilt MCP binary (`game-studio-mcp-<tag>-<os>-<arch>`) from GitHub Releases (macOS or Linux, `arm64` or `amd64`), verifies both SHA-256 checksums against `checksums.txt`, sets executable permissions on `bin/game-studio-mcp` and `bin/launch.mjs` while preserving `bin/launch.config.json`, and installs the plugin into `~/.gemini/config/plugins/game-studio`:

```bash
./scripts/install.sh
./scripts/install.sh --version v0.9.3 --dir ~/.gemini/config/plugins/game-studio
./scripts/install.sh --help
```

## `release.sh`

Cuts a tagged release from a clean `main` branch. It updates the version across `plugin.json`, `package.json`, `skills/*/SKILL.md`, and `mcp/server.go`, rebuilds and runs all JavaScript, launcher, and Go tests plus `agy plugin validate --strict .`, commits the release, and creates an annotated `v<X.Y.Z>` tag:

```bash
./scripts/release.sh 0.9.3
./scripts/release.sh 0.9.3 --push
```
