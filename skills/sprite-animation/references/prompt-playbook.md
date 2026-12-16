---
title: Sprite Animation Prompt Playbook and Repair Recipes
---

# Sprite Animation Prompt Playbook and Repair Recipes

Use these tested prompt structures and tool recipes alongside [`../SKILL.md`](../SKILL.md) for `image_generate`, `sprite_animate`, `pixel_process`, Layer 2 binary-mask frame repairs, and animated props.

---

## 1. Nano Banana 3 prompt templates (true-pixel directional strips)

Pass your Layer 1 Character Sheet (`assets/raw/<hero>/reference.png`) into `image_generate` via `inputImages` (and add your approved pilot strip as Image 2 for subsequent directions so proportions and block pitch stay locked).

### Template A: `side2` 64x64 4-frame `1x4` walk strip

```text
Render a 4-frame horizontal pixel-art sprite strip (1x4 equal cells) of the character from Image 1 performing a smooth right-facing walk cycle (Frame 1: right-foot forward Contact; Frame 2: low Down recoil; Frame 3: Passing stride; Frame 4: Up push-off returning seamlessly to Frame 1).
Use crisp, flat, hard-edged virtual pixel blocks aligned to an exact 64x64 virtual pixel grid per cell with a closed 1px dark outer outline, readable 2x3 eyes with 1px catchlights, zero painterly blur, zero anti-aliased alpha edges, and zero ground shadows.
Keep every frame centered horizontally on the exact same bottom foot baseline, isolated on a flat solid #FF00FF magenta chroma background with generous margin inside each cell.
```

- `resolution`: `"2K"`, `aspectRatio`: `"16:9"`, `background`: `"opaque"`, `thinkingLevel`: `"high"`.
- Next step: run `pixel_process` (`filePath`, `slotCols: 4`, `slotRows: 1`, `targetCellW: 64`, `targetCellH: 64`, `chromaKey: "#FF00FF"`, `outPngPath`, `outPreviewPath`), then run `sprite_normalize` with `stabilize: true` and `gait_qc: true` to verify Gait QC before generating other actions.

### Template B: `topdown4` / `iso8` 8-frame `2x4` directional strip

```text
Render an 8-frame 2x4 pixel-art sprite grid of the character from Image 1 facing <DIRECTION_LABEL> (for example: South-East isometric 2:1 view) performing a smooth looping <ACTION> cycle.
Preserve exact virtual pixel block sizing across all 8 cells with crisp opaque color clusters, hue-shifted shadows, no blurry alpha gradients, no cast shadows on the floor, and a flat solid #FF00FF chroma background.
Prop scope: <none (empty hands) | handheld: carrying a small wooden lantern in the right hand only, zero furniture or background props>.
```

- `resolution`: `"2K"`, `aspectRatio`: `"4:3"`, `background`: `"opaque"`, `thinkingLevel`: `"high"`.
- Canonical directions to generate and pass into `sprite_normalize` (`perspective` + `direction_strips`):
  - `topdown4`: `S`, `E`, `N` (auto-mirror `W`).
  - `iso8`: `S`, `SE`, `E`, `NE`, `N` (auto-mirror `NW`, `W`, `SW`).

---

## 2. `sprite_animate` motion notes (2D HD, creatures, bosses, combos)

`sprite_animate` automatically caches one `1280x720` flat-chroma single-pose anchor (`anchorPosePath`) from your Layer 1 Character Sheet, animates it with Gemini Omni 1.2 Flash, extracts clean poses, and writes both Layer 2 (`*_chroma.png`) and Layer 3 (`<action>.png` + `<action>.json`).

### Recommended frame counts and `note` phrasing

| Action / Entity | `frames` | Concrete `note` Example |
| :--- | :--- | :--- |
| **2D HD Hero `run`** | `10` | `"Athletic forward sprint facing right, clear heel-strike contact and high knee drive, cape streaming behind with 1-frame follow-through, seamless treadmill loop"` |
| **2D HD Hero `attack`** | `6` | `"Crisp 3-part melee slash: 1-frame wind-up pulling blade back, 1-frame wide bright energy smear arc forward, 2-frame heavy follow-through settling cleanly to combat stance"` |
| **Quadruped Beast `run`** | `10` | `"Four-legged bounding gallop facing right, spine flexing on gather and extending on leap, ears and tail trailing smoothly, locked side camera"` |
| **Winged Boss `idle` / `hover`** | `6` | `"Powerful rhythmic wingbeat hover in place, body bobbing gently against downstroke, clawed feet dangling loosely, seamless hover loop"` |
| **Slime / Blob `move`** | `6` | `"Bouncy gelatinous hop facing right: squash flat on anticipation, stretch tall on launch arc, wobble and settle cleanly on landing"` |
| **Combat `hit`** | `4` | `"Sharp recoil backward on chest impact, head snapping back, arms flinging outward before stabilizing"` |

Always pass the `anchorPosePath` returned from the first action into every subsequent `sprite_animate` call for that character so proportions never drift between `idle`, `run`, and `attack`.

---

## 3. Layer 2 binary mask frame repair recipe

When Gait QC flags one defective cell (face pixel boil, clipped sword tip, or floating foot on Frame 3 of a 6-frame sheet), never regenerate the entire sheet from scratch. Repair only the broken cell on **Layer 2 (`*_chroma.png`)**:

1. Create a matching-resolution lossless `.png` binary mask (`mask.png`): paint **pure white (`#FFFFFF`)** strictly over the defective cell rectangle and **pure black (`#000000`)** across all healthy neighboring frames.
2. Call `image_generate` with:
   - `baseImage`: `"assets/raw/hero/walk_chroma.png"`
   - `maskImage`: `"assets/raw/hero/walk_mask_f3.png"`
   - `inputImages`: `["assets/raw/hero/reference.png"]`
   - `background`: `"opaque"`
   - `thinkingLevel`: `"high"`
   - `prompt`: `"Edit ONLY the white masked cell (frame 3). Fix the planted front foot so the heel rests cleanly on the exact same floor baseline as frames 1 and 2, and match the exact head width, eye pixels, and #FF00FF flat chroma background of the locked neighboring frames."`
3. Re-cascade the repaired Layer 2 sheet through `sprite_normalize` (together with all other actions in `inputs: [...]`) and re-check Gait QC.

---

## 4. NPC everyday action prompt rules (`propScope`)

Keep every NPC action free of baked environment geometry so Ebitengine Y-sorting handles depth cleanly:

- **Sweeping (`propScope: "handheld"`)**: `"Holding a short wooden broom with both hands, sweeping smoothly left-to-right across the floor in front of the boots; no dust piles, rugs, or furniture on the ground."`
- **Blacksmith forging (`propScope: "handheld"`)**: `"Right hand raising and striking downward with a small iron hammer in a rhythmic 6-frame forge swing; empty space below the hammer strike, zero anvil or workbench drawn in the sprite."` (Place the anvil as a separate world prop sprite.)
- **Tavern seated idle (`propScope: "handheld"`)**: `"Seated posture with bent knees lifting a small wooden mug to drink and lowering it; transparent space beneath the hips, zero chair, stool, or table drawn in the sprite."` (Render the chair behind and table in front via Y-sort.)
- **Townsfolk chatting (`propScope: "none"`)**: `"Expressive gesturing with open empty hands, subtle head nod and weight shift between feet, zero props or speech bubbles."`

---

## 5. Non-character props, water, and projectile templates

### Staggered 4-frame prop strip (`image_generate`)

Use custom `WxH` dimensions (`resolution: "1024x256"`, omit `aspectRatio`) with `background: "transparent"` for crisp 4-frame loops:

```text
4-frame horizontal sprite strip (4 equal 256x256 cells, 4x1 grid) of a wall-mounted medieval iron torch burning brightly in crisp 16-bit pixel art style.
Keep the iron bracket and wooden handle 100% locked in the exact same pixel position across all 4 cells.
Animate only the flame tongue and rising ember sparks in a seamless 4-frame staggered loop using warm hue-shifted fire colors (#6B1228, #C93322, #F58A1F, #FFF599).
No glow halo bleeding across cell edges, no white rim light, isolated on a completely transparent background, RGBA PNG.
```

### Center-anchored projectile normalization (`sprite_normalize`)

Normalize flying fireballs, arrows, slash waves, and hit sparks with `ground: false` and `center: true` so the sprite rotates or spawns accurately around its hitbox center:

```json
{
  "inputs": [
    { "path": "assets/raw/fireball_4x1.png", "cols": 4, "rows": 1, "tag": "fly", "durationMs": 70 }
  ],
  "frameWidth": 32,
  "frameHeight": 32,
  "pixelArt": true,
  "center": true,
  "ground": false,
  "outPngPath": "internal/assets/fireball.png",
  "outJsonPath": "internal/assets/fireball.json"
}
```
