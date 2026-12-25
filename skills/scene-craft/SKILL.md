---
name: scene-craft
description: >
  Multi-plane 2D stage continuity, parallax seam healing, figure-ground color
  and LOD hierarchy, and dynamic 2D visual effects for Go and Ebitengine games.
  Covers shared horizon and lighting across z-far/z-mid/z-play/z-near,
  half-width offset seam healing with binary masks, wrap QA via pixel_process,
  CLUT palette cycling, 2D normal-map Kage lighting, blend modes, and clean
  scale and rotation discipline.
license: Apache-2.0
metadata:
  category: game-dev
  tags: "scene-craft, parallax, seam-healing, figure-ground, lod, shaders, kage, normal-maps, ebitengine"
  author: Daniela Petruzalek (daniela@danicat.dev)
  version: "0.12.0"
---

# Scene Craft: Parallax Continuity, Figure-Ground Hierarchy, and 2D FX (`scene-craft`)

A 2D stage succeeds when players read terrain, enemies, and projectiles within 100 milliseconds while scrolling feels seamless and cohesive. Use `scene-craft` with `image_generate` and `pixel_process` to lock horizon and lighting across depth planes, heal horizontal wrap seams with half-width offset masks, separate background contrast from foreground sprites, and choose cleanly between baked and runtime 2D effects in Ebitengine.

Implementation code for Go parallax loops and premultiplied-alpha Kage shaders lives in [`references/parallax-and-shaders.md`](references/parallax-and-shaders.md).

---

## 1. Multi-plane parallax continuity and depth speeds

Build scrolling stages from a disciplined 4-plane depth stack where every layer shares one horizon line, one camera perspective, and one key-light direction:

| Depth Plane (`role`) | Recommended Scroll Speed | Alpha Mode | Visual Role |
| :--- | :--- | :--- | :--- |
| **`z-far`** | `0.1` | Opaque full plate | Sky gradient, sun or moon, distant mountain ridges, far city skyline, atmospheric haze. |
| **`z-mid`** | `0.3` | Transparent RGBA | Midground forests, aqueducts, ruined towers, rolling hills grounded cleanly along the horizon. |
| **`z-play`** | `0.6` (or `1.0` for active play terrain) | Transparent RGBA / Tileset | Active gameplay platforms, walkable floors, walls, interactive props, and stage landmarks. |
| **`z-near`** | `1.0` (or `1.15` foreground framing) | Transparent RGBA | Occasional foreground silhouettes, foliage fringes, or arch pillars bleeding cleanly off 1 to 2 outer edges. |

### Lock horizon and lighting before generating transparent planes

1. **Generate the opaque base plate first**: Create `z-far` (or a complete reference composition) with `image_generate` (`background: "opaque"`, `aspectRatio: "16:9"`, `resolution: "2K"` or `"4K"`), specifying exact horizon height (for example, `"horizon at 58% from top"`) and key-light vector (for example, `"warm golden afternoon light from upper-left at 35 degrees"`).
2. **Anchor transparent planes to the base plate**: Pass the base plate via `inputImages` with `background: "transparent"` when generating `z-mid` and `z-near`.
3. **Enforce the 70%+ open sightline rule**: Leave at least `70%` of every transparent midground and foreground plane completely empty and transparent so the sky, horizon, and gameplay lanes remain clear. End transparent plane prompts with `"no white rim light, isolated on a completely transparent background, RGBA PNG"`.
4. **Alternative one-shot Layer Decomposition**: For fast stage prototyping, call `image_generate` with `background: "auto"`, `thinkingLevel: "high"`, and `outDir` to split a scene back-to-front into `layer_00.png` (opaque background) plus aligned transparent RGBA planes (`layer_01.png`..). Always inspect wrap continuity before shipping scrolling planes.

---

## 2. Deterministic half-width offset seam healing

Asking an image model to "make a seamless loop" rarely produces identical pixels on the left and right borders. Heal horizontal (and optional vertical) wrap seams deterministically in three steps:

1. **Check wrap error and offset by `W/2`**: Run `pixel_process` with `checkSeamlessWrap: true` (`extract: false`) to measure `qa.wrapErrorX` and `qa.wrapErrorY`. For any plane with a visible seam, roll the image horizontally by `W/2` (moving the wrap boundary to the center) and build a matching-resolution lossless binary mask PNG (`#FFFFFF` vertical band of `64` to `128` px over the center seam, `#000000` everywhere else).
2. **Inpaint only the seam (`image_generate`)**: Pass `baseImage` (the shifted image) and `maskImage` (the center-band mask) to Nano Banana 3 (`thinkingLevel: "high"`, `background: "opaque"` for `z-far` or `"transparent"` for RGBA midground planes). Because the outer borders stay locked in pure black, the original seam edges cannot drift.
3. **Unshift and verify**: Shift the healed image back by `W/2`, re-run `pixel_process` with `checkSeamlessWrap: true`, and verify in `open_playtest` that scrolling wraps with zero pop or jump.

---

## 3. Color theory, value compression, and LOD figure-ground hierarchy

Backgrounds support the action; they must never compete with player characters, enemies, or projectiles. Separate planes cleanly across three visual levers:

### The Figure-Ground Ladder

| Visual Lever | `z-far` (Distant) | `z-mid` (Midground) | `z-play` (Terrain) | Sprites & Hazards |
| :--- | :--- | :--- | :--- | :--- |
| **Value Contrast (Luminance)** | Heavily compressed toward sky/ambient haze | Moderate contrast, soft shadows | Controlled mid-values, low floor noise | Full dynamic range (darkest outline to brightest specular) |
| **Saturation** | Low (`10%..30%`), shifted toward atmospheric tint | Muted (`25%..45%`) | Grounded, natural (`35%..55%`) | Highest (`65%..95%`), vivid focal accents |
| **Detail Frequency (LOD / Edge Density)** | Broad silhouettes, soft gradients, lineless | Medium structural shapes | Crisp playable edges, calm interior fills | Sharpest outlines, magic pixels, clear motion arcs |

### Visual figure-ground checklist

Before wiring a stage into Ebitengine, inspect the stacked planes with a sample player sprite overlaid via `read_file` or `open_playtest`:

- **Value separation**: Confirm `z-far` and `z-mid` contrast stays noticeably compressed compared to `z-play` and foreground actors.
- **Saturation hierarchy**: Confirm distant skies and midground foliage stay muted so vivid sprite accents pop immediately.
- **Detail frequency (LOD)**: Simplify noisy brick walls or busy foliage patterns behind small bullets or enemies.
- **Open sightlines**: Keep transparent `z-mid` and `z-near` planes at `<=30%` opaque coverage (`>=70%` open sightline).
- **Seamless wrap check**: Confirm `qa.wrapErrorX` (from `pixel_process` with `checkSeamlessWrap: true`) shows no hard border jump.

---

## 4. Dynamic 2D effects: baked vs. runtime in Ebitengine

Decide deliberately which visual effects belong baked into assets at build time and which belong at runtime in Ebitengine (`Kage` shaders or `ebiten.DrawImageOptions`).

| Effect | Baked vs. Runtime | Recommended Technique |
| :--- | :--- | :--- |
| **Waterfalls, lava, plasma, shimmering mana** | **Baked (CLUT)** | Author one indexed base frame and bake a gapless horizontal strip + Aseprite JSON via `pixel_process` (`cycles` + `cycleFrames`). Zero shader cost on Desktop and WASM. |
| **Dynamic point lights (torches, spells, explosions)** | **Runtime (Kage + Normal Maps)** | Pass finished sprites or tilesets into `image_generate` (`inputImages`) to generate pixel-aligned camera-space 3D surface normal maps, then light them dynamically in a Kage fragment shader. |
| **Glow halos, laser cores, magic sparks** | **Runtime (Additive Blend)** | Render with `ebiten.BlendLighter` (premultiplied additive) over dark or midtone scenes for vibrant light buildup without muddy gray edges. |
| **Contact shadows, day/night washes, vignettes** | **Runtime (Multiply Blend)** | Composite soft shadow ovals or ambient dusk tints using multiply blending (`BlendFactorDestinationColor`). |
| **Retro 16-bit ghosts, stealth, spawn dissolves** | **Runtime (Kage Bayer Dither)** | Discard pixels against a `4x4` Bayer threshold matrix in Kage instead of smooth semi-transparent alpha so transparency honors a strict pixel-art aesthetic. |
| **Damage hit-flash, poison tint, invulnerability blink** | **Runtime (Kage / `ColorScale`)** | Run a tiny Kage tint/flash shader for `2` to `4` ticks on hit instead of baking duplicate all-white sprite sheets. |

### Clean scale and rotation discipline

Treat pixel art and 2D HD differently whenever scaling or rotating sprites at runtime:

- **Pixel art (`<=128px`)**: Never call `GeoM.Rotate` arbitrarily on a detailed `32x32` or `64x64` pixel sprite with nearest-neighbor filtering. Naive runtime rotation shears `1px` outlines, creates jagged mixels, and makes pixel clusters crawl visibly as the angle changes. Instead:
  - Scale strictly by **integer multiples** (`1x`, `2x`, `3x`, `4x`) on a fixed virtual canvas (`320x180` or `640x360`).
  - Pre-bake `8` or `16` clean directional angles on the sprite sheet (or use offline RotSprite pre-baking) for rotating turrets, ships, or projectiles.
  - Snap camera scroll offsets to integer virtual pixels so background planes never shimmer during slow pans.
- **2D HD (`>=128px` premultiplied RGBA)**: Smooth `GeoM.Scale(sx, sy)` squash-and-stretch, sub-pixel camera pans, and continuous `GeoM.Rotate` with `ebiten.FilterLinear` look fluid and crisp when sprites are authored at full native resolution and never upscaled past `1.0`.
