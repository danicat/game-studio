<p align="left">
  <img src="assets/logo.svg" alt="Game Studio logo" width="64" height="64" />
</p>

# Game Studio (`agy-game-studio`)

**Game Studio** is a 2D game development plugin for [Google Antigravity](https://antigravity.google), Go, and [Ebitengine](https://ebitengine.org/). It bundles game-dev skills, a single Go MCP server, and a WebAssembly playtest side pane with rolling 2-minute DVR video capture and Sprite Studio.

![Game Studio running Neon Bastion](assets/playtest-studio-live.png)

## Install and quickstart

Prebuilt GitHub Releases ship the Go MCP binary (`bin/agy-game-studio-mcp`) with the side-pane UI built in. You do not need Node.js or Python to install a release. You only need Go (`1.26+` recommended) to compile Ebitengine games to WebAssembly (`GOOS=js GOARCH=wasm`).

### macOS and Linux

```bash
curl -fsSL https://raw.githubusercontent.com/danicat/agy-game-studio/main/scripts/install.sh | bash
```

To pin a version or custom folder:

```bash
./scripts/install.sh --version latest --dir ~/.gemini/config/plugins/agy-game-studio
```

### Windows

Download `agy-game-studio_<version>_windows_<arch>.zip` from GitHub Releases and extract it into `%USERPROFILE%\.gemini\config\plugins\agy-game-studio`. Update `mcp_config.json` inside that folder so `command` points to `bin\agy-game-studio-mcp.exe` while keeping `"args": ["--data-dir=${PLUGIN_DATA}"]`.

### From source

```bash
git clone https://github.com/danicat/agy-game-studio.git
cd agy-game-studio
npm install && npm run build:mcp
ln -s "$(pwd)" ~/.gemini/config/plugins/agy-game-studio
```

### Enable and launch

1. Restart Antigravity once after installing a new plugin folder.
2. Turn on **Game Studio** under **Customizations -> Installed** (or run `agy plugin enable agy-game-studio`).
3. Open **Game Studio** from the Side Pane `+` menu or call `open_playtest` in chat.

Run `./scripts/check_env.sh` to check Go, `wasm_exec.js`, and AI auth.

### AI art and music setup (optional)

Built-in audio, sprites, and playtest run offline. To use `image_generate` (Nano Banana 3) and `music_generate` (Lyria 3), configure credentials in **Game Studio Settings -> MCP Server** or export environment variables:

```bash
# Option 1: Vertex AI / Google Cloud ADC
gcloud auth application-default login
export GOOGLE_CLOUD_PROJECT="your-gcp-project-id"
export GOOGLE_CLOUD_LOCATION="global"
export GOOGLE_GENAI_USE_ENTERPRISE="true"

# Option 2: Gemini API key
export GEMINI_API_KEY="your-api-key"
```

## Playtest side pane

The side pane compiles your Go game to WebAssembly and runs it live inside four compact zones:

- **Header (Zone 1)**: App home, bound checkout pill (with monochrome branch icon on linked Git worktrees), **Playtest** and **Sprites** mode switch, and Settings (`⌘,`).
- **Contextual strip (Zone 2)**: Build and run, pause (`F8` or `` ` ``), mute audio, toggle console logs, show the on-screen gamepad, and while paused scrub frame by frame through a rolling 2-minute replay buffer and mark up frames with boxes (`B`), arrows (`A`), freehand strokes (`P`), or text callouts (`T`).
- **Sprite Studio (`Sprites` tab)**: Build Character References, generate motion videos with Gemini Omni 1.2 Flash, extract frames with native-pitch Pixel Process (optional Mega Drive RGB333 snap and Bayer dithering), inspect Gait QC status pills, paint binary mask fixes on Layer 2 chroma sheets, pack Master Sheets, and export `.aseprite`, PNG + JSON, or GIF files.
- **Bottom Agent Dock (Zone 4)**: Choose **Frame** (PNG screenshot) or **Clip** (`10s`, `30s`, `60s`, or `120s` H.264 MP4 with audio), toggle **Logs**, or send build error logs. Click **Attach** (`⇧⌘↵`) to queue items for your next message, or **Send** (`⌘↵`) to post a plain-text report right away.
- **Settings (`⌘,`)**: General tab (checkout Go package in memory; replay clip length, audio mute, and theme saved in `preferences.json`) and read-only AI & Runtime tab (Layer 1 `.env` authentication status, **Open `.env`**, **Refresh Status**, and Go WebAssembly compiler status).

## Bundled skills

| Skill | Purpose |
| :--- | :--- |
| [`game-design`](skills/game-design/SKILL.md) | Runs a Socratic design interview, writes `GDD.md`, and coordinates the end-to-end build workflow across art, audio, engineering, and Playtest. |
| [`game-art`](skills/game-art/SKILL.md) | 2D Art Direction and Asset Router covering Character Sheets, Nano Banana 3 prompting, binary mask editing, 2D HD upscaling, layered SVG UI, Master Atlas stitching (`sprite_normalize`), and `.sprite` DSL compilation. |
| [`pixel-art`](skills/pixel-art/SKILL.md) | Low-resolution pixel craft (`8px` to `128px`): curves, sel-out outlines, opaque AA, hue-shifted ramps, Mega Drive RGB333 palettes, outline-protected Bayer dithering, CLUT palette cycling, and native-pitch extraction (`pixel_process`). |
| [`sprite-animation`](skills/sprite-animation/SKILL.md) | Game animation craft across Pixel Art and 2D HD: Contact/Down/Passing/Up gait curves, Pilot Gate and auto-mirroring (`side2`, `topdown4`, `iso8`), `sprite_animate` for characters, creatures, and bosses, NPC `propScope` rules, and honest Gait QC stabilization. |
| [`scene-craft`](skills/scene-craft/SKILL.md) | Multi-plane 2D parallax continuity (`z-far` to `z-near`), half-width offset seam healing with binary masks, figure-ground value/saturation ladders, and Ebitengine runtime lighting and Kage shader FX. |
| [`game-audio`](skills/game-audio/SKILL.md) | Guides 8-to-10 channel `.music` soundtracks (`@delay`, `@lpf` sweeps), BGM-key-matched multi-cue `.sfx` banks, and Lyria 3 studio tracks. |
| [`ebitengineer`](skills/ebitengineer/SKILL.md) | Pure Go and Ebitengine v2 engineering: modular `internal/` architecture, PNG + Aseprite JSON `AnimationController`, priority PCM mixer, Kage shaders, headless progression tests, and WASM builds. |
| [`setup-ai`](skills/setup-ai/SKILL.md) | Configures Layer 1 AI credentials in `${PLUGIN_DATA}/.env` (mode `0600`) via `scripts/setup-env.sh` without ever pasting raw API keys into chat. |

## MCP tools (`game-studio`)

| Tool | What it does |
| :--- | :--- |
| `open_playtest` | Opens or updates the Ebitengine WebAssembly Playtest and Sprite Studio side pane. |
| `image_generate` | Generates or edits sprites, tilesets, parallax layer stacks, binary-masked edits, upscaled key art (`2K`/`4K`/`8K`), and layered SVG UI using Google Gemini Nano Banana 3 (`gemini-nano-banana-3`). |
| `sprite_animate` | Generates smooth 2D character, creature, and boss animations using a cached Nano Banana 3 chroma anchor and Gemini Omni 1.2 Flash motion video, exporting Layer 2 chroma sheets and Layer 3 transparent PNG + Aseprite JSON. |
| `pixel_process` | Extracts true 1x native-pitch pixel art from high-resolution virtual-pixel grids, runs chroma-key BFS and outline despill, quantizes palettes (optional RGB333 and Bayer 2x2/4x4 dithering), bakes CLUT palette-cycle strips/GIFs, and audits Pixel Craft QA. |
| `sprite_normalize` | Normalizes native-RGBA or chroma-key sprite sheets, stabilizes frames (`stabilize`, `lock_head`), measures honest Gait QC (`gait_qc`, `head_ratio`), assembles auto-mirrored multi-direction sheets (`perspective`, `direction_strips`), stitches per-action strips, and exports PNG, Aseprite JSON, `.sprite`, `.aseprite`, preview, and GIF sheets. |
| `sprite_compile` | Compiles `.sprite` specs into packed PNG sheets, standard Aseprite JSON manifests, `.aseprite` files, previews, and GIF animations. |
| `music_synthesize` | Synthesizes, validates (`minChannels`, `minDurationSec`), and analyzes `.music` scores into sample-exact 16-bit 44.1 kHz stereo WAV files and optional track stems. |
| `sfx_synthesize` | Synthesizes and validates `.sfx` cues or multi-cue `sfx "<name>"` banks into 16-bit 44.1 kHz stereo WAV files. |
| `music_generate` | Generates 44.1 kHz stereo songs and soundtracks with Google Lyria 3 models. |

Games embed all baked `.png`, `.json`, `.wav`, and `.mp3` files with Go's `//go:embed`, so compiled binaries and `game.wasm` run with zero external file I/O.

## Local development and testing

```bash
npm install
npm run build:mcp
npm run typecheck
npm test
(cd mcp && go vet ./... && go test ./...)
agy plugin validate --strict .
```

- **Fast UI reload**: Set `AGY_PLAYTEST_APP_HTML=/path/to/agy-game-studio/mcp/playtest/assets/app.html`, run `npm run build:mcp:ui`, and reopen the Playtest pane to load edits without rebuilding Go.
- **Full rebuild**: Run `npm run build:mcp` and restart the `game-studio` MCP server in Antigravity.

## About and license

DISCLAIMER: I AM NOT A GAME DEVELOPER.

<img src="assets/chibi_dani_oops.png" alt="Chibi Dani Oops" width="280" />

Built by [Daniela Petruzalek](https://linkedin.com/in/petruzalek), Developer Relations Engineer at Google. Licensed under Apache-2.0.

---

## Disclaimer

This is not an officially supported Google product.

---

<p align="center">
  <a href="https://github.com/danicat/agy-paint-studio">← Paint Studio</a>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="https://danicat.dev">=^.^= Cat-Verse Plugins</a>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="https://github.com/danicat/speedgrapher">Speedgrapher →</a>
</p>
