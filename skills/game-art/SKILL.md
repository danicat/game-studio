---
name: game-art
description: >
  2D Art Direction and Asset Router for Go and Ebitengine games in
  agy-game-studio. Routes deep pixel craft to pixel-art, motion and rigging to
  sprite-animation, and multi-plane stages and shaders to scene-craft, while
  covering Character Sheets, 2D HD art, Nano Banana 3 (image_generate),
  editable layered SVG UI, upscaling, uniform sprite_normalize atlases, and
  procedural .sprite DSL (sprite_compile).
license: Apache-2.0
metadata:
  category: game-dev
  tags: "sprites, art, art-direction, nano-banana-3, 2d-hd, svg, sprite-compile, sprite-normalize, router"
  author: Daniela Petruzalek (daniela@danicat.dev)
  version: "0.7.3"
---

# Game Art: 2D Art Direction and Asset Router (`game-art`)

Use `game-art` as the visual entry point for Phase 2 of any 2D Go and Ebitengine game. It establishes universal art-direction rules, covers **2D HD art**, **editable layered SVG UI**, **Nano Banana 3 (`image_generate`)**, **uniform atlas packing (`sprite_normalize`)**, and **procedural `.sprite` DSL (`sprite_compile`)**, and routes specialist craft directly to three companion skills.

---

## 1. Visual craft skill router

Load the matching specialist skill whenever a task goes beyond a quick single-asset generation:

| Visual Task | Load Skill | Primary MCP Tools |
| :--- | :--- | :--- |
| **Low-res pixel art (`8px` to `128px`)**: curves, outlines, hue-shifted palettes, Mega Drive `RGB333`, Bayer dithering, autotiles, pixel fonts, CLUT liquid/fire FX, Virtual-Pixel Block Law extraction | **`pixel-art`** | `image_generate`, `pixel_process`, `sprite_compile` |
| **Animation & rigging**: gait curves, multi-dir `side2`/`topdown4`/`iso8` pixel humanoids, Pilot Gate, Omni 1.2 Flash 2D HD / creature / boss motion, NPC `propScope`, props, honest Gait QC | **`sprite-animation`** | `sprite_animate`, `image_generate`, `pixel_process`, `sprite_normalize`, `sprite_compile` |
| **Multi-plane stages & 2D FX**: `z-far`/`z-mid`/`z-play`/`z-near` parallax continuity, half-width offset seam healing, figure-ground luminance/LOD hierarchy, Kage normal-map lighting, blend modes, rotation rules | **`scene-craft`** | `image_generate`, `pixel_process` |
| **Character Sheets, 2D HD key art, upscaling, layered SVG UI/HUDs, `.sprite` DSL, and Master Atlas packing** | **`game-art`** *(this skill)* | `image_generate`, `sprite_normalize`, `sprite_compile`, `open_playtest` |

---

## 2. Universal art-direction rules

Apply these six rules across every visual asset regardless of style or genre:

1. **Character Sheet first, Sprite Sheet second**: Generate **1 Character Sheet** per character first (`image_generate`, `resolution: "2K"`, `aspectRatio: "16:9"`, `background: "opaque"`): full-body turnarounds (front, side, 3/4, back), expression headshots, props, and HEX color swatches. Never mix animation grids onto a Character Sheet.
2. **One character per Sprite Sheet**: Never pack multiple characters onto the same sheet. Give each character dedicated per-action strips so anatomy and proportions stay locked.
3. **Uniform scale across every action**: Pass all per-action strips for one character together in a single `sprite_normalize` call (`inputs: [...]`) so `idle`, `walk`, `run`, `jump`, and `attack` share one `uniformScale`. Never normalize actions in separate calls or the character will shrink and grow mid-game.
4. **Fixed foot baseline and core torso anchor**: Pass `ground: true` and `center: true` to `sprite_normalize` for grounded characters (`ground: false` for flying projectiles and hit sparks). Core torso anchoring prevents wide swings or capes from pushing the sprite off-center, and grounding eliminates baked jump whitespace so physics owns Y displacement.
5. **Surgical edits via binary masks**: To fix a single animation frame, swap a weapon, or patch a seam without drifting surrounding pixels, pass `baseImage` and a matching-resolution lossless `.png` `maskImage` (pure white `#FFFFFF` = edit, pure black `#000000` = preserve) into `image_generate`, keeping Layer 2 (`*_chroma.png`) as your editable source of truth.
6. **Visual QA before writing Go code**: Pass `outPreviewPath` to `sprite_normalize` and inspect it via `read_file`, or open the **Sprites** tab in Game Studio (`open_playtest`) to verify live playback, onion-skinning, Flip X mirroring, and alignment guides.

---

## 3. Nano Banana 3 (`image_generate`) quick reference

Only **Gemini Nano Banana 3** (`nano-banana-3` / `gemini-nano-banana-3`) is supported. Earlier Nano Banana models (`2`, `2.1`, `2-lite`, `pro`) and Imagen models are removed.

| Parameter | Values | Best Use |
| :--- | :--- | :--- |
| `resolution` | `1K` (default), `2K`, `4K`, `8K`, or custom `WxH` (`~512x512` to `~2048x2048`) | Exact sprite strip grids (`1024x256`, `1536x256`), tilesets (`1024x1024`), fast drafts (`512x512`), or ultra-high-res key art (`4K`/`8K`). Omit `aspectRatio` whenever using custom `WxH`. |
| `aspectRatio` | All 14 (`1:1`, `16:9`, `4:3`, `4:1`, `8:1`, `21:9`, etc.) | Character Sheets (`16:9`), multi-frame reference strips (`16:9` or `4:3`), key art, and wide panoramas with preset resolution tiers. |
| `background` | `auto` (default), `transparent`, `opaque` | `transparent` for native 4-channel RGBA props and parallax cutouts; `auto` for one-shot raster layer decomposition; `opaque` for Character Sheets, Layer 2 chroma sheets, and `z-far` backdrops. |
| `task` | `upscale` (`2K`/`4K`/`8K`) or `svg_layering` | Composition-preserving upsampling (zero thinking tokens) or editable layered SVG UI/logos with live `<text>` plus flattened PNG preview. |
| `baseImage` + `maskImage` | Base image + matching `.png` binary mask (white = edit, black = preserve) | Surgical Layer 2 frame repairs, armor/weapon swaps, and half-width offset seam healing. |
| `inputImages` | Up to 14 local reference paths | Character Sheets, pose anchors, lighting plates, and palette anchors. |
| `outDir` | Output directory path | Multi-image outputs: layer decomposition (`layer_00.png`..), batch upscales, or `.svg` + `_preview.png` pairs. |
| `thinkingLevel` | `minimal`, `medium` (default), `high` | Use `high` for sprite sheets, layer decomposition, dense UI typography, and seam heals. |
| `previousInteractionId` | Previous `interactionId` (`apiMode: "interactions"`) | Stateful multi-turn art refinement without re-uploading references. |

- On Vertex AI, `gemini-nano-banana-3` requires the `global` endpoint (`Region: global` in Game Studio Settings -> MCP Server).
- Fail fast on auth or validation errors; never add silent fallbacks or placeholder shapes.

---

## 4. 2D HD art, editable SVG UI, and `.sprite` DSL

### Native 2D HD sprites, portraits, and key art
- Target `frameWidth >= 128` (`256x256` or `512x512` for hero fighters and bosses) with `pixelArt: false` in `sprite_normalize`.
- `sprite_normalize` never upscales above `1.0` and applies smooth Catmull-Rom downsampling with premultiplied RGBA output ready for Ebitengine `FilterLinear`.
- Use `task: "upscale"` (`2K`, `4K`, or `8K`) on finished title illustrations, dialog portraits, or key art to sharpen details without shifting composition.
- For animated 2D HD characters and creatures, load `sprite-animation` and run `sprite_animate` (NB3 cached anchor + Omni 1.2 Flash).

### Editable layered SVG UI, HUDs, and logos
- Call `image_generate` with `task: "svg_layering"` and `outDir` (or `outPath`) to generate crisp title logos, menu panels, dialogue frames, and vector HUD badges containing live editable `<text>` elements alongside a flattened PNG preview.
- Keep pixel-art 9-slice frames and bitmap fonts in `pixel-art` / `sprite_compile` so retro HUDs match the virtual pixel grid.

### Procedural `.sprite` DSL (`sprite_compile`)
- Use `sprite_compile` for deterministic pixel-art tilesets, UI 9-slice panels, geometric projectiles, pickups, and sheet slicing.
- Author `.sprite` scripts using 4-step hue-shifted `ramp` definitions, SDF primitives, and frame tags (`tag idle frames=0..3 loop=forward`).
- `sprite_compile` validates QA metrics before writing outputs and fails fast on out-of-range tags.
- Full DSL grammar and binary `.aseprite` details:
  - [`references/dsl-reference.md`](references/dsl-reference.md)
  - [`references/aseprite_format.md`](references/aseprite_format.md)

### Example `sprite_normalize` Master Atlas call

```json
{
  "inputs": [
    { "path": "assets/raw/hero/idle_chroma.png", "cols": 3, "rows": 2, "tag": "idle", "durationMs": 140 },
    { "path": "assets/raw/hero/run_chroma.png", "cols": 5, "rows": 2, "tag": "run", "durationMs": 85 },
    { "path": "assets/raw/hero/attack_chroma.png", "cols": 3, "rows": 2, "tag": "attack", "durationMs": 75 }
  ],
  "frameWidth": 256,
  "frameHeight": 256,
  "chromaKey": "#FF00FF",
  "center": true,
  "ground": true,
  "pad": 2,
  "outPngPath": "internal/assets/hero.png",
  "outJsonPath": "internal/assets/hero.json",
  "outPreviewPath": "assets/raw/hero/hero_qa.png"
}
```

Output JSON uses standard Aseprite `meta.frameTags` (`name`, `from`, `to`, `direction`), directly compatible with `ebitengineer`'s `AnimationController` and the Game Studio Sprite Editor.

---

## 5. Common failure modes and prevention

| Failure Mode | Root Cause | Prevention |
| :--- | :--- | :--- |
| **HTTP 400 on custom resolution** | Passing both `aspectRatio` and custom `WxH` `resolution` together. | Omit `aspectRatio` whenever `resolution` is custom `WxH` (`1024x256`, `1536x256`). |
| **HTTP 404 on Vertex AI** | Regional Vertex AI location configured (such as `us-central1`). | Set Region to `global` in Game Studio Settings -> MCP Server (`GOOGLE_CLOUD_LOCATION="global"`). |
| **Character shrinks or grows between actions** | Running `sprite_normalize` separately per action strip. | Pass all per-action strips in one `inputs: [...]` manifest call so one `uniformScale` is shared. |
| **Blurry mixels on AI pixel art** | Downscaling low-res AI art directly instead of native-pitch extraction. | Follow `pixel-art`: generate at `>=10x` virtual block scale and extract via `pixel_process`. |
| **Body drift when repairing one frame** | Regenerating the entire sheet from text instead of masking. | Edit Layer 2 (`*_chroma.png`) via `baseImage` + lossless `.png` `maskImage`, then re-cascade with `sprite_normalize`. |
| **Visible parallax wrap seam or noisy backdrop** | Generating unverified scrolling layers directly into Ebitengine. | Follow `scene-craft`: check wrap errors with `pixel_process`, heal half-width offset seams with binary masks, and verify figure-ground contrast before wiring code. |
