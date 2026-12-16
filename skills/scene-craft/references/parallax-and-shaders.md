---
title: Parallax Seam Healing, Ebitengine Scroll Loops, and Kage 2D Shaders
---

# Parallax Seam Healing, Ebitengine Scroll Loops, and Kage 2D Shaders

Use this implementation guide alongside [`../SKILL.md`](../SKILL.md) to run half-width seam healing and wire seamless scrolling, normal-map lighting, hit-flash, and retro dither dissolves in Ebitengine v2.

---

## 1. Half-width offset seam healing recipe

Follow this four-step sequence whenever preparing scrolling planes for a new biome:

1. **Check wrap continuity**: Run `pixel_process` (`extract: false`, `checkSeamlessWrap: true`) on each horizontal plane to inspect `qa.wrapErrorX` (and `qa.wrapErrorY` for vertical loops).
2. **Offset by `W/2` and build a center-band mask**: Roll any failing plane horizontally by `W/2` so the broken wrap seam sits in the center, and generate a matching-resolution lossless `.png` binary mask with a pure white (`#FFFFFF`) vertical center strip (`64` to `128` px wide on `2K`, or `32` to `64` px on `640px` pixel art) and pure black (`#000000`) everywhere else.
3. **Heal seam with Nano Banana 3**: Call `image_generate` with:
   - `baseImage`: shifted offset PNG
   - `maskImage`: center-band binary mask PNG
   - `background`: `"opaque"` (for `z-far`) or `"transparent"` (for `z-mid`/`z-near`)
   - `thinkingLevel`: `"high"`
   - `prompt`: `"Edit ONLY the vertical white masked band in the center. Seamlessly blend the left and right sides across the center strip, matching the exact horizon height, lighting direction, palette, and brush texture of the locked black regions with zero visible seam."`
4. **Unshift and verify**: Shift the healed PNG back by `W/2`, re-check `qa.wrapErrorX` with `pixel_process`, and preview live scrolling inside Game Studio (`open_playtest`).

---

## 2. Zero-allocation seamless parallax loop in Ebitengine

Draw each wrapped horizontal plane twice with a pre-allocated `ebiten.DrawImageOptions` struct so `Draw()` produces zero heap allocations per frame:

```go
package render

import (
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

type ParallaxPlane struct {
	Img    *ebiten.Image
	SpeedX float64 // e.g. 0.10 (z-far), 0.30 (z-mid), 0.60 (z-play back), 1.00 (z-play)
	OffsetY float64
}

type ParallaxRenderer struct {
	Planes   []ParallaxPlane
	PixelArt bool // true snaps camera offset to integer virtual pixels
	op       ebiten.DrawImageOptions
}

func (r *ParallaxRenderer) Draw(screen *ebiten.Image, camX float64, viewW int) {
	for i := range r.Planes {
		p := &r.Planes[i]
		w := p.Img.Bounds().Dx()
		if w <= 0 {
			continue
		}
		wf := float64(w)
		scroll := math.Mod(camX*p.SpeedX, wf)
		if scroll < 0 {
			scroll += wf
		}
		startX := -scroll
		if r.PixelArt {
			startX = math.Round(startX)
		}

		for x := startX; x < float64(viewW); x += wf {
			r.op.GeoM.Reset()
			r.op.GeoM.Translate(x, p.OffsetY)
			if r.PixelArt {
				r.op.Filter = ebiten.FilterNearest
			} else {
				r.op.Filter = ebiten.FilterLinear
			}
			screen.DrawImage(p.Img, &r.op)
		}
	}
}
```

---

## 3. Premultiplied-alpha Kage shaders

Ebitengine's Kage shader language operates in **premultiplied alpha** (`R <= A`, `G <= A`, `B <= A`). Always multiply RGB outputs by `alpha` before returning from `Fragment` to avoid bright halos or dark fringes.

### A. 2D normal-map dynamic point light (`lighting.kage`)

Pass the diffuse sprite/tile image as `imageSrc0` and its pixel-aligned normal map (generated via `image_generate` with the diffuse sheet in `inputImages`) as `imageSrc1`:

```go
//kage:unit pixels
package main

var LightPos vec3   // (x, y, z height in pixels)
var LightColor vec3 // RGB tint (0..1)
var Ambient vec3    // Ambient fill RGB (e.g. 0.28, 0.30, 0.42)
var Radius float    // Falloff radius in pixels

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	albedo := imageSrc0At(srcPos)
	if albedo.a <= 0.001 {
		return vec4(0)
	}

	// Un-premultiply albedo before lighting math.
	rgb := albedo.rgb / albedo.a

	// Decode tangent/camera-space normal from [0..1] to [-1..1].
	nSample := imageSrc1At(srcPos).rgb
	normal := normalize(nSample*2.0 - 1.0)

	delta := LightPos - vec3(dstPos.xy, 0.0)
	dist := length(delta)
	atten := clamp(1.0 - dist/max(Radius, 1.0), 0.0, 1.0)
	atten = atten * atten

	lightDir := normalize(delta)
	ndotl := max(dot(normal, lightDir), 0.0)

	lit := rgb * (Ambient + LightColor*ndotl*atten)
	lit = clamp(lit, 0.0, 1.0)

	// Re-premultiply before returning.
	return vec4(lit*albedo.a, albedo.a) * color
}
```

### B. Clean hit-flash and status tint (`hitflash.kage`)

Flash a character crisp white (`FlashAmount = 1.0`) for `2` to `4` ticks on impact without allocating duplicate white sprite sheets:

```go
//kage:unit pixels
package main

var FlashColor vec3  // e.g. vec3(1.0, 0.98, 0.92)
var FlashAmount float // 0.0 = normal, 1.0 = solid flash silhouette

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	c := imageSrc0At(srcPos)
	if c.a <= 0.001 {
		return vec4(0)
	}
	rgb := c.rgb / c.a
	mixed := mix(rgb, FlashColor, clamp(FlashAmount, 0.0, 1.0))
	return vec4(mixed*c.a, c.a) * color
}
```

### C. Ordered Bayer `4x4` retro dither dissolve (`dither_fade.kage`)

Fade pixel-art ghosts, respawning enemies, or stealth cloaks using a crisp `4x4` ordered Bayer matrix instead of blurry alpha translucency:

```go
//kage:unit pixels
package main

var Opacity float // 0.0 = fully dissolved, 1.0 = fully solid

func bayer4(x, y int) float {
	row := y & 3
	col := x & 3
	idx := row*4 + col
	// Standard normalized Bayer 4x4 threshold matrix (1/17..16/17).
	if idx == 0 { return 1.0 / 17.0 }
	if idx == 1 { return 9.0 / 17.0 }
	if idx == 2 { return 3.0 / 17.0 }
	if idx == 3 { return 11.0 / 17.0 }
	if idx == 4 { return 13.0 / 17.0 }
	if idx == 5 { return 5.0 / 17.0 }
	if idx == 6 { return 15.0 / 17.0 }
	if idx == 7 { return 7.0 / 17.0 }
	if idx == 8 { return 4.0 / 17.0 }
	if idx == 9 { return 12.0 / 17.0 }
	if idx == 10 { return 2.0 / 17.0 }
	if idx == 11 { return 10.0 / 17.0 }
	if idx == 12 { return 16.0 / 17.0 }
	if idx == 13 { return 8.0 / 17.0 }
	if idx == 14 { return 14.0 / 17.0 }
	return 6.0 / 17.0
}

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	c := imageSrc0At(srcPos)
	if c.a <= 0.001 {
		return vec4(0)
	}
	threshold := bayer4(int(dstPos.x), int(dstPos.y))
	if Opacity < threshold {
		return vec4(0)
	}
	return c * color
}
```

---

## 4. Ebitengine v2 blend modes quick reference

Configure `op.Blend` on `ebiten.DrawImageOptions` for clean premultiplied compositing:

| Visual Goal | Ebitengine `op.Blend` Setting | Notes |
| :--- | :--- | :--- |
| **Standard sprite / tile draw** | `ebiten.BlendSourceOver` (default) | Requires premultiplied RGBA PNGs (standard output of `sprite_normalize` and `pixel_process`). |
| **Fire glow, laser core, spell burst** | `ebiten.BlendLighter` | Additive blend (`src + dst`). Keep dark edge pixels pure `#000000` with `0` alpha so glow fades smoothly. |
| **Ambient shadow / day-night multiply** | Custom `ebiten.Blend{BlendFactorSourceRGB: ebiten.BlendFactorDestinationColor, BlendFactorDestinationRGB: ebiten.BlendFactorOneMinusSourceAlpha, ...}` | Darkens destination proportionally while preserving transparent regions. |
