---
name: pixel-art
description: >
  Low-resolution pixel art craft and taste (8px to 128px) across characters,
  seamless autotiles, 9-slice UI panels, pixel fonts, calm backgrounds, and
  CLUT palette-cycled FX. Covers clean curves and jaggies, selective outlines,
  hue-shifted ramps, optional Mega Drive RGB333 emulation, ordered Bayer
  dithering, resolution-aware face budgets, Virtual-Pixel Block Law, and
  native-pitch extraction via pixel_process.
license: Apache-2.0
metadata:
  category: game-dev
  tags: "pixel-art, palettes, dithering, autotiles, rgb333, clut, pixel-process, sprites, ui, fonts"
  author: Daniela Petruzalek (daniela@danicat.dev)
  version: "0.10.0"
---

# Pixel Art Craft and Native-Pitch Extraction (`pixel-art`)

Pixel art succeeds when every single pixel earns its place at `1x` native resolution. Never downsample blurry AI artwork with a generic filter and call it pixel art. Author or generate at strict virtual-pixel block ratios, then extract crisp `1x` pixels with `pixel_process` so every tile, character, UI panel, and effect ships with zero mixels (mixed-resolution pixels).

Use `pixel-art` for craft standards across all low-resolution asset classes (`8px`, `16px`, `32px`, `48px`, `64px`, and `128px`). Pair it with `sprite-animation` for movement and `scene-craft` for multi-plane stages.

---

## 1. Edge, line, and cluster craft

Clean clusters and disciplined outlines separate intentional pixel art from noisy downscales.

### Eliminate jaggies and doubles

- **Follow monotonic step progressions**: A clean curve steps smoothly in one direction (`4-2-1-1-2-4` or `3-2-1-1-2-3`). Irregular rhythms like `2-1-3-1` create visual dents called **jaggies**.
- **Remove corner doubles on `1px` diagonals**: A diagonal line meets corner-to-corner. Extra inner pixels that thicken a `1px` diagonal into an `L` clump make outlines look chunky and uneven.
- **Prune orphan pixels**: Isolated `1px` specks detached from any cluster read as dust or compression noise. Check `orphanPixels` in `pixel_process` QA and remove stray pixels unless they represent intentional sparks or starlight.
- **Group pixels into clean clusters**: Paint shapes as cohesive color clusters driven by a clear light direction. Avoid **pillow shading** (ringing every edge equally with dark tones regardless of light direction), which flattens volume.

### Choose the right outline style

| Outline Style | Visual Behavior | Best Resolutions & Use Cases |
| :--- | :--- | :--- |
| **Pure black (`#121216`) `1px` outer silhouette** | Maximum figure-ground pop over varied or busy backgrounds. | `16px` to `48px` action sprites, arcade platformers, `side_chibi_64` characters. |
| **Selective outline (sel-out)** | Outline pixels shift darker in each local material's shadow hue: lighter on the lit side, deepest dark in occluded crevices. | `48px` to `128px` RPG heroes, portraits, detailed props, foreground tiles. |
| **Lineless** | Shapes separate strictly by value contrast and warm/cool hue shifts without dark borders. | Distant parallax planes (`z-far`, `z-mid`), clouds, water surfaces, atmospheric backdrops. |

### Hand-tuned anti-aliasing only

Soften harsh stair-steps along bold curves by placing **1 or 2 opaque intermediate-tone pixels** in the inside corner of a step. Never apply blurry semi-transparent alpha anti-aliasing to pixel art; partial alpha pixels muddy the virtual grid and leave ugly dark or white fringes when composited in Ebitengine.

---

## 2. Color, value, and dithering discipline

Color choices control readability before a single detail pixel is drawn. Full ramp formulas, HEX tables, and Bayer matrices live in [`references/palette-and-dithering.md`](references/palette-and-dithering.md).

- **Shift hue across every value ramp**: Adding pure black to shade and pure white to highlight makes materials look chalky and dead. Shift shadows toward cool hues (blue, indigo, violet) and highlights toward warm hues (yellow, peach, warm cyan), using `3` to `5` steps per material (`Shadow -> Mid-Shadow -> Base -> Light -> Specular`).
- **Enforce tight palette budgets**: Limit characters to `8` to `24` colors and tilesets to `16` to `64` colors using `pixel_process` (`maxColors` median-cut or explicit HEX palette snapping). Shared shadow and outline tones unify disparate sprites into one cohesive world.
- **Optional retro Mega Drive RGB333 emulation**: Set `rgb333: true` in `pixel_process` when targeting authentic 16-bit SEGA Genesis / Mega Drive aesthetics. It snaps each RGB channel to 3-bit hardware steps (`0..7`), yielding punchy retro contrast and period-accurate ramps.
- **Ordered Bayer dithering (`bayer2` / `bayer4`)**: Use `dither: "bayer2"` or `"bayer4"` with `ditherStrength` (`0.0` to `1.0`) to smooth wide color transitions in skies, stone walls, and backgrounds without bloating the palette.
- **Keep `protectOutlines: true` (default)**: Outline protection skips dark `1px` silhouettes and small high-contrast eye clusters so dithering softens broad gradients without dirtying facial reads.

### When NOT to dither

Never dither in these four situations:

1. **Small moving sprites (`<=48px`)**: Checkerboard patterns shimmer, crawl, and dissolve into visual static when scrolling or animating.
2. **Faces, eyes, and `1px` outlines**: Dither speckles inside small facial planes destroy expression immediately.
3. **High-contrast value jumps**: Dithering between two colors with a huge luminance gap looks like a coarse screen mesh instead of a smooth blend.
4. **Already-clean flat cel clusters**: If a 3-step hue-shifted ramp reads cleanly on a cape or helmet, adding dithering adds noise without improving form.

---

## 3. Magic pixels and resolution-aware face budgets

A **magic pixel** is a single intentional high-contrast pixel (an eye catchlight, nose highlight, blade glint, or buckle specular) that sells expression or material finish at `1x` zoom. Respect the pixel budget of your chosen tier:

| Tier | Typical Role | Face & Eye Budget | Craft Rules |
| :--- | :--- | :--- | :--- |
| **`8px` / `16px`** | Pickups, icons, micro-enemies, tiles | `1x1` or `1x2` dark dot eyes; no mouth or nose pixels. | Silhouette alone carries identity; `4` to `8` colors max; zero dithering. |
| **`32px` (`chibi_32`)** | Retro top-down / action characters | `1x2` vertical dark dot eyes; zero sclera noise; bold hair/hat crown. | Pure black `1px` closed outer outline; `1px` magic highlight on hair or weapon. |
| **`48px` (`cozy_48`)** | Cozy RPGs, tactical units | `1x2` or `2x2` expressive eyes with `1px` cheek blush or brow accent. | Keep interior clothing lines minimal; let torso color blocks read cleanly. |
| **`64px` (`studio_64` / `side_chibi_64`)** | Heroic indie sprites & chibi platformers | `2x3` jewel eyes with a crisp `1px` white specular catchlight in the upper corner; distinct brow and collar separation. | For `side_chibi_64`, pair a `24 deg` 3/4 cute face with a `72 deg` side body and a closed `1px` black outline. |
| **`128px` (`heroic_128`)** | HD pixel fighters, portraits, bosses | Full facial planes, readable iris + specular dot, layered armor trim and cloth folds. | Use sel-out outlines and structured clusters; keep the `1px` virtual grid razor-sharp with zero painterly blur. |

---

## 4. Asset-class craft guides

Apply pixel craft deliberately to every asset class in the game, not only the hero.

### Characters and creatures
- Run the **silhouette test** at `1x`: fill the sprite solid black and confirm posture, weapon, and silhouette read instantly without internal color clues.
- Keep a single consistent light direction (usually top-left) across every character and creature in the project.

### Seamless tilesets and autotiles (16-tile and 47-tile)
- Build terrain on strict power-of-two tiles (`16x16` or `32x32`).
- Use a **16-tile bitmask** (4 cardinal neighbors: N, E, S, W) for simple platforms and walls, or a **47-tile blob autotile** (cardinal + inner/outer corners) for organic grass, cliff faces, water shores, and dungeon rooms.
- Break **grid tiling**: never place bright specular pebbles or stark dark cracks right along tile borders, because they repeat into an obvious checkerboard grid. Keep center fill tiles low-contrast and reserve sharp highlights for overhanging grass edges and cliff ledges.
- Verify tile seams with `pixel_process` wrap QA (`wrapErrorX` and `wrapErrorY` close to `0`).

### UI, menus, 9-slice panels, and pixel fonts
- Author dialogue boxes, inventory frames, and buttons as **9-slice panels** (4 fixed corners, 4 repeatable edges, 1 center fill) using `sprite_compile` (`.sprite` DSL) or exact grid-snapped pixel sheets so UI scales cleanly without stretching `1px` borders.
- Keep **pixel fonts** on strict bitmap cell metrics (`5x7`, `6x8`, or `8x8`) rendered at integer scale in Ebitengine (`1x`, `2x`, `3x`). Pair light glyph fills with a crisp `1px` dark drop shadow or `1px` outline so HUD text stays legible over both bright skies and dark dungeons.

### Calm dithered backgrounds
- Compress background contrast and desaturate colors so foreground characters pop effortlessly.
- Use `bayer4` ordered dithering sparingly across broad sky bands, distant mountains, or fog gradients. See `scene-craft` for full multi-plane luminance and LOD rules.

### CLUT palette-cycled FX (waterfalls, lava, plasma, shimmer)
- Classic 16-bit environmental animation moves pixels without redrawing geometry by rotating contiguous color indices in a **Color Lookup Table (CLUT)**.
- Author one crisp pixel-art base frame where the animated liquid or energy uses an ordered ramp of `4` to `6` palette entries (for example, indices `8..11` for waterfall foam and current).
- Run `pixel_process` with `filePath`, `palette`, `cycles` (`[{name, from, to, step}]`), `cycleFrames` (`0` = automatic LCM), `outStripPath`, `outJsonPath`, `outGifPath`, and optional `outCycleMetaPath` to bake a gapless horizontal PNG strip, standard Aseprite JSON manifest, and animated GIF preview in one deterministic step.

---

## 5. AI-to-true-pixel extraction discipline (`pixel_process`)

Diffusion image models cannot reliably draw raw `32x32` or `64x64` pixel art directly because they introduce irregular sub-pixel shifts, soft edge blur, and inconsistent block sizes (**mixels**). Enforce the **Virtual-Pixel Block Law** on every AI-generated pixel asset:

### The Virtual-Pixel Block Law

Generate source sheets at high resolution (`2K` or custom `WxH`) so **each intended virtual pixel occupies at least `10x10` real image pixels**:

- `4x1` strip of `64x64` sprites (`256x64` virtual pixels) -> generate at `2560x640` or `2K` `16:9` (`>=10` real px per virtual pixel).
- `2x4` pose card of `64x64` sprites (`256x128` virtual pixels) -> generate at `2K` `4:3` (`>=10` real px per virtual pixel).
- `16x16` tileset (`8x8` tiles = `128x128` virtual pixels) -> generate at `1536x1536` or `2K` `1:1` (`>=12` real px per virtual pixel).

### Native-pitch extraction workflow

Pass the generated 2K sheet into `pixel_process`. Never use naive bilinear or nearest-neighbor downscaling at an arbitrary ratio.

1. **Native-pitch detection**: `pixel_process` runs 1D mean RGB gradient autocorrelation along X and Y around the nominal pitch (`nominalPitch` / `nominalPitchX` / `nominalPitchY`, scanning `0.75x..1.30x`) to discover the exact rendered virtual block spacing (`pitch.stepX`, `pitch.stepY`), or accepts explicit `stepX`/`stepY` overrides.
2. **Per-slot sub-pixel phase search**: For each grid cell (`slotCols`, `slotRows`, `targetCellW`, `targetCellH`), it shifts the sampling grid by sub-pixel offsets to minimize intra-block variance and chroma fringe, preventing samples from landing on blurry block seams.
3. **Inner-core `3x3` median sampling**: Samples the central `40%..60%` core of each virtual pixel block, discarding edge compression and yielding **0% mixels**.
4. **Clean alpha and outline despill**: Performs border-seeded BFS chroma removal (`chromaKey`: `"auto"`, `"none"`, or `#RRGGBB`, with `keyTolerance`), cleans enclosed pure-key holes, prunes edge slivers (`pruneEdgeSlivers`, `<12%` area touching cut seams), and despills chroma tint from outer dark/warm outlines (`despillOutlines`).
5. **Palette & dithering pass**: Optionally snaps to an explicit HEX `palette`, median-cut `maxColors`, or `rgb333: true`, with outline-protected `bayer2`/`bayer4` dithering (`dither`, `ditherStrength`, `protectOutlines`), writing `outPngPath`, `outJsonPath`, and magnified `outPreviewPath` (`scale`).

### Pixel craft QA acceptance gates

Inspect the `qa` report returned by `pixel_process` before wiring any sprite or tile into Ebitengine:

| QA Metric | What It Catches | Action When High |
| :--- | :--- | :--- |
| **`mixelScore`** | High intra-block color variance (blurry or irregular virtual pixels). | Increase source resolution to meet the `>=10x` block law or prompt for flat, hard-edged pixel blocks with zero painterly blur. |
| **`orphanPixels`** | Isolated `1px` foreground specks floating outside clusters. | Check chroma tolerance or patch stray specks on Layer 2 via binary mask edit. |
| **`uniqueColors`** | Bloated palettes caused by soft shading or compression gradients. | Snap with `maxColors`, explicit HEX palette, or `rgb333: true`. |
| **`chromaLeakPct`** | Magenta/green halo pixels clinging to outer outlines. | Pick a chroma key absent from the character's palette (avoid `#00FF00` for green foliage/slimes) and re-extract. |
| **`wrapErrorX` / `wrapErrorY`** | Visible seam discontinuity on left/right or top/bottom tile edges. | Heal seams deterministically via `stage_pack` offset + binary mask inpaint, or author the tile in `.sprite` DSL (`sprite_compile`). |
