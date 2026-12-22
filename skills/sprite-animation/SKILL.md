---
name: sprite-animation
description: >
  2D game animation craft for characters, creatures, bosses, and props across
  Pixel Art and 2D HD. Covers anticipation, Contact/Down/Passing/Up gait
  curves, smear frames, hit-stop, squash and stretch, sub-pixel motion,
  multi-directional Pilot Gate and auto-mirroring workflows, Omni 1.2 Flash
  sprite_animate motion capture, NPC propScope rules, and honest Gait QC
  stabilization.
license: Apache-2.0
metadata:
  category: game-dev
  tags: "animation, sprites, sprite-animate, sprite-normalize, pixel-process, gait-qc, pixel-art, 2d-hd, creatures, props"
  author: Daniela Petruzalek (daniela@danicat.dev)
  version: "0.10.0"
---

# Sprite Animation for Characters, Creatures, and Props (`sprite-animation`)

Good game animation sells weight, speed, and gameplay timing at 60 ticks per second. Route every animated asset to the `game-studio` MCP tool built for its silhouette and art tier, run a **Pilot Gate** before generating multi-directional sheets, and verify frame stability with honest **Gait QC** metrics before wiring Go code.

Pair this skill with `pixel-art` for low-resolution extraction (`pixel_process`) and `game-art` for Character Sheets and Layer 2 binary mask repairs. Copy-ready prompts and workflows live in [`references/prompt-playbook.md`](references/prompt-playbook.md).

---

## 1. Game animation principles

Apply these eight craft rules whether you are animating a `32px` chibi hero, a `256px` 2D HD boss, or a flickering dungeon torch:

1. **Anticipation (Telegraphing)**: Dedicate `1` to `2` wind-up frames moving opposite the action direction (crouching before a jump, drawing a sword back before slashing) so players read enemy attacks and feel weight in their own controls.
2. **Contact / Down / Passing / Up gait curves**:
   - **Contact**: Front heel strikes the ground at maximum stride span (`minFootSpanPx`); back toe pushes off.
   - **Down (Recoil)**: Torso drops to its lowest Y (`1px` to `3px` compression) as weight absorbs impact.
   - **Passing**: Trailing leg passes directly under the torso; arms cross near the waist as the body rises.
   - **Up (High Point)**: Body peaks vertically off the push-off foot just before the opposite Contact frame.
3. **Follow-through and secondary motion**: Hair, capes, scarves, tails, and sleeves lag `1` to `2` frames behind torso acceleration and keep settling after the body stops.
4. **Smear frames**: On rapid `attack` or `dash` swings, replace slow intermediate frames with `1` wide motion-arc smear frame. The swing stays snappy (low startup latency) while reading clearly during fast motion.
5. **Hit-stop (Impact freeze)**: Never bake duplicate frozen contact frames onto the sprite sheet. Trigger a `3` to `6` tick (`50ms` to `100ms`) animation pause in Ebitengine on heavy melee hits so impact feels crunchy without bloating VRAM.
6. **Squash and stretch**: Preserve total sprite volume on jumps, landings, and slime hops (wider and shorter on landing compression, taller and narrower on launch).
7. **Sub-pixel animation**: On low-resolution `16px` to `64px` idle cycles, shift internal highlight or shadow pixels by `1px` inside a stable silhouette to sell breathing, breathing armor glint, or gentle cape sway without causing distracting head bobbing.
8. **Zero baked jump airspace**: Anchor every grounded action to the floor (`ground: true`, `center: true` in `sprite_normalize`). Let gameplay physics handle vertical jump displacement and knockback arcs.

---

## 2. Pipeline routing decision matrix

Pick the right Go MCP pipeline for each asset class instead of forcing one workflow onto every sprite:

| Asset Class & Art Tier | Recommended Tool Chain | Why It Wins |
| :--- | :--- | :--- |
| **True-pixel multi-dir humanoids** (`side2`, `topdown4`, `iso8` at `32px` to `128px`) | `sprite_animate` (or `image_generate` Pilot Gate) -> `pixel_process` -> `sprite_normalize` | Omni 1.2 Flash or high-res virtual-pixel strips lock gait phase; native-pitch extraction yields 0% mixels; auto-mirroring saves 25% to 50% of generation calls. |
| **2D HD characters** (`128px` to `512px`), **non-humanoid creatures, bosses, and fluid combat combos** | `sprite_animate` (NB3 `1280x720` anchor + Gemini Omni 1.2 Flash 3s video) -> `sprite_normalize` | Captures organic momentum, wings, tails, multi-limb bosses, and cloth follow-through automatically into an editable Layer 2 chroma sheet + Layer 3 RGBA sprite. |
| **Deterministic props, projectiles, chests, flags, and pickups** | `sprite_compile` (`.sprite` DSL) or `image_generate` (`1024x256` 4-frame RGBA strip) | Guarantees exact hitboxes, crisp geometric rotations, and frame-exact state transitions (`closed -> opening -> open`). |
| **Repeating liquid, fire, and energy FX** (waterfalls, lava, torches, plasma) | `pixel_process` CLUT palette cycling (`cycles` + `cycleFrames`) | Animates pixels mathematically from one base frame with zero jitter and gapless loops. |

---

## 3. True-pixel multi-directional humanoid workflow

For pixel-art heroes and NPCs that walk across multiple camera angles, follow this disciplined workflow from onboarding through auto-mirror assembly.

### Step 1: 4-question onboarding

Lock these four decisions before generating any animation strips:

1. **Archetype and target cell size**:
   - `32x32` chibi (~1.8 heads tall)
   - `48x48` cozy (~2.2 heads tall)
   - `64x64` studio or side-chibi (~1.8 to 2.7 heads tall)
   - `128x128` heroic (~3.7 heads tall)
2. **Camera perspective and canonical directions**:
   - `side2`: Generate **`R`** only; auto-mirror **`L`** (**50% call savings**).
   - `topdown4`: Generate **`S`, `E`, `N`**; auto-mirror **`W`** (**25% call savings**).
   - `iso8` (`2:1` isometric `26.565 deg`): Generate **`S`, `SE`, `E`, `NE`, `N`**; auto-mirror **`NW`, `W`, `SW`** (**37.5% call savings**).
3. **Action set**: Pick required cycles (`idle`, `walk`, `run`, `jump`, `attack`, or everyday NPC actions).
4. **Prop scope (`propScope`)**: Declare `"none"` (unarmed) or `"handheld"` (small held item). See Section 4 for strict Y-sorting prop rules.

### Step 2: Mandatory Pilot Gate

Never generate all directions and all actions in one blind batch.

1. Generate **1 pilot strip** first (usually `walk` facing `R` for `side2` via `sprite_animate`, or `S` / `E` for `topdown4` and `iso8` via `image_generate` with the Layer 1 Character Sheet in `inputImages` at `2K` on flat `#FF00FF` or `#00FF00` chroma).
2. Extract true `1x` native pixels with `pixel_process` (zero mixels, clean chroma despill, optional `rgb333` and `dither`).
3. Run `sprite_normalize` with `stabilize: true` and `gait_qc: true`, and visually inspect the magnified QA preview PNG and animated GIF via `read_file`.
4. Confirm silhouette clarity, eye budget, limb stride, and palette fidelity with the user before generating the remaining canonical directions and actions.

### Step 3: Auto-mirror assembly and uniform scaling

After all canonical directional strips pass QC, call `sprite_normalize` with `perspective` (`"side2"`, `"topdown4"`, `"iso8"`, `"action2"`, or `"action4"`) and `direction_strips` (`{"S": "...", "E": "...", "N": "..."}`) to auto-mirror the remaining directions (`L`, `W`, or `NW`/`W`/`SW`) and pack standard Aseprite `meta.frameTags` (`directions` and `mirrored_from` appear in the report). For multi-action sheets, pass all per-action strips for the character together in one `sprite_normalize` `inputs: [...]` manifest so every action shares one `uniformScale`.

---

## 4. NPC everyday actions, creatures, bosses, and props

### NPC everyday actions (`propScope` rule)

When animating townsfolk, merchants, or companions performing daily activities (sweeping, forging, carrying a crate, reading, drinking tea, fishing):

- Set **`propScope: "none"`** for body-only gestures (waving, laughing, sitting pose, meditating, cheering).
- Set **`propScope: "handheld"`** only for light objects physically held in the hands (broom, hammer, mug, open book, lantern, small crate).
- **Zero baked furniture**: Never draw chairs, tables, benches, shop counters, anvils, or bedframes inside an NPC sprite frame. Keep furniture as separate world tiles or prop sprites so Ebitengine Y-sorting layers characters cleanly in front of and behind objects.

### Non-humanoid creatures and bosses (`sprite_animate`)

For quadrupeds, winged dragons, slimes, floating eyeballs, and multi-armed bosses, use `sprite_animate`:

1. Generate a crisp Layer 1 Character Sheet (`image_generate`, `2K`, `16:9`, `background: "opaque"`) establishing silhouette, limbs, and markings.
2. Call `sprite_animate` with `refPath`, `action`, `style` (`"2d-hd"` or `"pixel-art"`), and a concrete motion `note` describing primary drive and secondary follow-through (for example, `"heavy wing downstroke with tail whipping upward, seamless hover loop"`).
3. Reuse the cached `1280x720` flat-chroma `anchorPosePath` across every action (`idle`, `move`, `attack`, `hit`, `death`) so body scale stays locked.
4. Keep the exported Layer 2 opaque chroma sheet (`*_chroma.png`) as your editable source of truth. Fix any single bad frame via `image_generate` binary mask editing (`baseImage` = `*_chroma.png`, `maskImage` = white on target cell only, black on neighboring frames) and re-cascade through `sprite_normalize`.

### Animated props, traps, and projectiles

| Prop Type | Recommended Format | Authoring Rules |
| :--- | :--- | :--- |
| **Torches, campfires, glowing crystals** | 4-frame staggered horizontal strip (`1024x256`, `background: "transparent"`) or `pixel_process` CLUT cycles | Offset flame tips and sparks across frames so the loop flows continuously at `80ms` to `110ms` per frame. |
| **Flags, banners, grass tufts** | 4-frame sine-wave strip | Keep the pole or root pixels 100% locked while shifting the free edge `1px` to `2px` per frame. |
| **Chests, levers, doors, breakable crates** | 3-to-4 frame non-looping strip (`direction: "forward"`) | Frame 0 = closed/intact, middle frames = anticipation + peak motion, final frame = open/settled resting state. |
| **Projectiles & hit sparks** | `sprite_compile` `.sprite` DSL or 4-frame RGBA strip | Pass `ground: false` and `center: true` in `sprite_normalize` so projectiles pivot around their geometric center instead of sitting on the floor baseline. |

---

## 5. Honest Gait QC, stabilization, and `lock_head` rules

Never eyeball a static contact sheet and assume it loops cleanly. Pass `gait_qc: true` (and `stabilize: true` when aligning strips) to `sprite_normalize` to inspect honest **Gait QC** metrics (`gait_qc` and `stabilize_result`), and preview live playback in the Game Studio **Sprites** tab (`open_playtest`).

### Gait QC diagnostic table

| Metric | Meaning | Healthy Target & Repair Action |
| :--- | :--- | :--- |
| **`passed`** / **`issues`** | Overall Gait QC boolean verdict and concrete defect list. | Resolve every reported issue before shipping the sheet. |
| **`headPixelBoilPct`** | Bob-compensated frame-to-frame pixel churn inside the head region compared to Frame 1. | Keep low (`<=15%` for clean pixel walk/idle). High boil means face or hair pixels flicker like static; repair the drifting cell via Layer 2 binary mask edit or re-extract with `pixel_process`. |
| **`floatingFootAlert`** | Flags Contact frames where the planted stance foot hangs above the ground baseline. | Must be `false` on grounded cycles (`idle`, `walk`, `run`). Fix pose contact or normalize with `ground: true`. |
| **`neckShearSpanPx`** | Horizontal drift between head center and upper-torso neck anchor across frames. | Keep `<=1px` at `32px..64px`. Large shear reveals a detached "frozen chicken-head" artifact. |
| **`minFootSpanPx`** | Horizontal stride separation between front and back feet on Contact frames. | Must show clear separation on `walk`/`run`; tiny spans mean the sprite is shuffling in place instead of striding. |
| **`hatTipWobblePx` / `headWidthJitterPx`** | Unintended head or hat scaling and horizontal lurching between frames. | Inspect the outlier cell and mask-edit against neighboring locked frames. |
| **`torsoCxWobblePx` / `bobSpanPx`** | Horizontal core torso drift and vertical bounce amplitude. | Keep `torsoCxWobblePx` minimal via core-band alignment; verify `bobSpanPx` matches `1px..2px` (chibi) or `2px..4px` (tall). |
| **`clipFrames` / `emptyFrames`** | Frames touching cell borders (clipped sword/hat) or blank cells. | Must both be `0`. Expand canvas framing or regenerate clipped cells before packing. |

### Core-band alignment (`35%..72%`)

Standard bounding-box centering breaks animations: whenever a hero swings a sword forward or kicks a leg out, the bounding box shifts and causes the character's torso to lurch backward. Enabling `stabilize: true` in `sprite_normalize` locks integer alignment strictly to the `35%..72%` vertical band (face and upper torso), ignoring oversized hats, flowing capes, extended weapons, and swinging feet.

### When to use vs. avoid `lock_head`

Head stabilization (`lock_head` in `sprite_normalize`, optionally paired with `head_ratio`) pins the head template across frames using automatic chin/neck width-pinch detection, and defaults to **`false`**.

- **Keep `lock_head: false` (default)** on `run`, `jump`, `attack`, `hit`, `death`, and healthy `walk`/`idle` cycles so natural head tilt, nod, turn, and breathing stay expressive.
- **Enable `lock_head: true` only as a targeted rescue** on subtle `idle` or `walk` cycles where AI face pixels boil noticeably despite clean body motion. Immediately check `neckShearSpanPx` afterward; if the head visibly shears off the shoulders, revert `lock_head` to `false` and mask-edit the boiling frame on Layer 2 instead.
