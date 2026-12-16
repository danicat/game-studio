---
title: Pixel Art Palettes, Hue Shifting, Dithering, and CLUT Cycles
---

# Pixel Art Palettes, Hue Shifting, Dithering, and CLUT Cycles

Use this reference alongside [`../SKILL.md`](../SKILL.md) when building color ramps, tuning `pixel_process` quantization and Bayer dithering parameters, or authoring palette-cycled environmental animations.

---

## 1. Hue-shifted material ramps

A flat brightness ramp (mixing pure black and pure white into a midtone) washes out highlights and turns shadows muddy grey. Move shadows toward cool hues (blue/violet) and highlights toward warm hues (yellow/cream) as luminance changes.

### Ready-to-use 4-step HEX material ramps

Use these calibrated ramps directly in `.sprite` DSL scripts (`ramp`), Nano Banana 3 prompts, or `pixel_process` explicit palette lists:

| Material | Shadow | Base | Light | Specular / Rim |
| :--- | :--- | :--- | :--- | :--- |
| **Warm Skin** | `#7A3E48` | `#C87D64` | `#F0B594` | `#FCE1C8` |
| **Forest Foliage** | `#19333F` | `#2E6F4E` | `#6AB04C` | `#C8E068` |
| **Cold Dungeon Stone** | `#1E2233` | `#444E6B` | `#7B88A8` | `#C0CBE0` |
| **Warm Terracotta / Brick** | `#4A1E2B` | `#943B3A` | `#C9684B` | `#F0AA78` |
| **Forged Steel / Armor** | `#21293D` | `#536687` | `#93ABC7` | `#E6F2FF` |
| **Gold / Brass Trim** | `#5C3216` | `#B56E22` | `#E8B838` | `#FFF6B8` |
| **Clear Water** | `#16305C` | `#2466A6` | `#47A8D8` | `#B8F2FF` |
| **Fire / Molten Lava** | `#6B1228` | `#C93322` | `#F58A1F` | `#FFF599` |
| **Dark Cloak / Leather** | `#121216` | `#2B2838` | `#524C66` | `#847D9C` |

### Shared shadow anchoring

Tie separate materials together by letting their deepest shadow steps converge toward one shared dark indigo or charcoal (`#121216` or `#1B1C2E`). Shared shadow temperature unifies characters, ground tiles, and props under one world light source.

---

## 2. Value separation and luminance budgets

Before judging hue, squint at a grayscale preview of the scene. Gameplay readability depends on distinct value bands:

| Layer | Target Luminance Band | Saturation Target | Rationale |
| :--- | :--- | :--- | :--- |
| **Far Sky / `z-far`** | Narrow mid-high (`55%..80%`) or dark night (`10%..25%`) | Low (`10%..30%`) | Creates open breathing room behind silhouettes. |
| **Playable Floor / `z-play` Tiles** | Mid-low (`25%..50%`), low internal contrast | Low-to-moderate (`20%..45%`) | Anchors feet without competing against small pickups or projectiles. |
| **Characters, Enemies, Projectiles** | Full dynamic range (`8%` outline to `95%` catchlight) | High (`60%..95%`) | Draws the player's eye within milliseconds. |
| **UI Frames & Text** | Crisp dark backing (`<15%`) + bright text (`>90%`) | Controlled accent hues | Keeps HP, score, and dialogue readable over any biome. |

---

## 3. Hardware and aesthetic palette tiers

Pick one target color discipline per game and hold every asset to it:

| Tier | Color Budget | `pixel_process` Settings | Aesthetic Feel |
| :--- | :--- | :--- | :--- |
| **Handheld 4-Tone (Game Boy)** | 4 exact colors total | Explicit 4-HEX palette + optional `bayer2` | Stark graphic readability; every cluster must carry pure value design. |
| **8-Bit Console (NES)** | 3 colors + transparent per sprite, 16-to-24 master colors | Explicit master palette, `dither: "none"` on sprites | Bold silhouettes, crisp flat color blocks, iconic arcade clarity. |
| **16-Bit Mega Drive (RGB333)** | 15 colors + transparent per sub-palette, 3-bit RGB steps (`0..7`) | `rgb333: true`, `maxColors: 16` or `32`, `dither: "bayer2"` on backgrounds | Punchy, high-contrast 16-bit hardware color with vivid saturation jumps. |
| **16-Bit SNES / GBA (RGB555)** | 16 to 32 colors per character, 64+ scene palette | `maxColors: 32`, `dither: "bayer4"` for skies only | Lush painterly pixel art with smooth hue-shifted ramps and sel-out lines. |
| **Modern Indie Pixel** | 32 to 64 curated master colors | Explicit curated palette, `protectOutlines: true` | Unifies clean retro clusters with contemporary lighting and atmospheric depth. |

---

## 4. Ordered Bayer dithering rules

Ordered dithering breaks flat banding by interleaving two adjacent ramp tones using a fixed spatial threshold matrix (`Bayer 2x2` or `Bayer 4x4`), producing clean, predictable textures that compress well and never introduce random film grain.

### Matrix patterns

- **`bayer2` (`2x2` matrix)**: Produces a tight checkerboard transition (`0, 2 / 3, 1`). Ideal for subtle 16-bit textures, small stone gradients, and retro shading on static tiles.
- **`bayer4` (`4x4` matrix)**: Produces 16 stepped density levels (`0..15`). Ideal for wide sky gradients, sunrise horizons, fog banks, and large static backdrops.

### Dither vs. No-Dither decision table

| Asset Element | Recommended Setting | Why |
| :--- | :--- | :--- |
| **Sky gradient (`z-far`)** | `dither: "bayer4"`, `ditherStrength: 0.35..0.55` | Eliminates harsh horizontal sky bands under tight color budgets. |
| **Static stone wall or cliff tile** | `dither: "bayer2"`, `ditherStrength: 0.2..0.35` | Adds tactile mineral texture without noisy randomness. |
| **Player / enemy sprites (`<=48px`)** | `dither: "none"` | Moving checkerboards shimmer and break silhouette clarity. |
| **Heroic `64px`/`128px` cloak or armor** | `dither: "none"` (or `bayer2` at `<=0.2` with `protectOutlines: true`) | Clean cel clusters animate cleanly; outline protection keeps eyes and `1px` lines untouched. |
| **UI 9-slice panels & pixel text** | `dither: "none"` | Crisp borders and solid fills maximize text legibility. |

---

## 5. CLUT palette-cycled FX (`pixel_process` `cycles`)

Palette cycling animates liquid, fire, plasma, and shimmering portals by shifting contiguous index ranges inside a fixed indexed palette once per frame. Geometry stays 100% crisp and loop boundaries stay mathematically seamless.

### Designing a cycle-ready base frame

1. Reserve a contiguous slice of your palette exclusively for the animated material (for example, indices `4..7` for flowing water, `8..11` for rising foam).
2. Paint diagonal or vertical streaks that step monotonically through those indices (`4 -> 5 -> 6 -> 7 -> 4`).
3. Keep static rocks, banks, and outlines on separate indices outside the cycling range so they stay locked while the fluid moves.

### Example `pixel_process` cycle configuration

```json
{
  "filePath": "assets/raw/waterfall_tile.png",
  "palette": [
    "#121216", "#2A3042", "#4E5B78", "#8998B8",
    "#16305C", "#2466A6", "#47A8D8", "#B8F2FF"
  ],
  "cycles": [
    { "name": "waterfall", "from": 4, "to": 7, "step": 1 }
  ],
  "cycleFrames": 4,
  "frameDurationMs": 100,
  "scale": 4,
  "outStripPath": "internal/assets/waterfall_strip.png",
  "outJsonPath": "internal/assets/waterfall_strip.json",
  "outGifPath": "assets/raw/waterfall_preview.gif",
  "outCycleMetaPath": "assets/raw/waterfall_cycles.json"
}
```

- **Waterfall / conveyor belt**: `step: 1` shifts color bands forward across `N` frames (`cycleFrames` equals the ramp length `4` for a clean 1-step seamless loop).
- **Pulsing lava / magic core**: Use a symmetric ping-pong ramp in the palette (`dark -> mid -> bright -> mid`) and cycle forward (`step: 1`) so brightness breathes smoothly without popping on wrap-around.
- **Multi-speed FX**: Combine two `cycles` entries on separate index ranges (for example, `4..7` for fast waterfall spray and `8..13` for slower deep-water shimmer) with `cycleFrames` set to their least common multiple (`12`).
