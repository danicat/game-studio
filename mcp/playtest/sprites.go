// Copyright 2026 Daniela Petruzalek
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package playtest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/mcp-app-kit/pathguard"
	_ "golang.org/x/image/webp"
)

// SpriteFrameSpec describes one frame rectangle and duration in milliseconds.
type SpriteFrameSpec struct {
	Index      int `json:"index"`
	X          int `json:"x"`
	Y          int `json:"y"`
	W          int `json:"w"`
	H          int `json:"h"`
	DurationMs int `json:"durationMs"`
}

// SpriteTagSpec describes an Aseprite-compatible animation tag.
type SpriteTagSpec struct {
	Name      string `json:"name"`
	From      int    `json:"from"`
	To        int    `json:"to"`
	Direction string `json:"direction"`
}

// SpriteSheetData contains full sprite sheet geometry, animation tags, and loopback image URL.
type SpriteSheetData struct {
	Name        string            `json:"name"`
	PngPath     string            `json:"pngPath"`
	JsonPath    string            `json:"jsonPath"`
	HasJson     bool              `json:"hasJson"`
	ImageURL    string            `json:"imageUrl"`
	SheetWidth  int               `json:"sheetWidth"`
	SheetHeight int               `json:"sheetHeight"`
	FrameWidth  int               `json:"frameWidth"`
	FrameHeight int               `json:"frameHeight"`
	Cols        int               `json:"cols"`
	Rows        int               `json:"rows"`
	Frames      []SpriteFrameSpec `json:"frames"`
	Tags        []SpriteTagSpec   `json:"tags"`
}

type asepriteRect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

type asepriteSize struct {
	W int `json:"w"`
	H int `json:"h"`
}

type asepriteFrameEntry struct {
	Frame            asepriteRect `json:"frame"`
	Rotated          bool         `json:"rotated"`
	Trimmed          bool         `json:"trimmed"`
	SpriteSourceSize asepriteRect `json:"spriteSourceSize"`
	SourceSize       asepriteSize `json:"sourceSize"`
	Duration         int          `json:"duration"`
}

type asepriteFrameTag struct {
	Name      string `json:"name"`
	From      int    `json:"from"`
	To        int    `json:"to"`
	Direction string `json:"direction"`
}

type asepriteMeta struct {
	App       string             `json:"app"`
	Version   string             `json:"version"`
	Image     string             `json:"image"`
	Format    string             `json:"format"`
	Size      asepriteSize       `json:"size"`
	Scale     string             `json:"scale"`
	FrameTags []asepriteFrameTag `json:"frameTags"`
}

type asepriteManifest struct {
	Frames json.RawMessage `json:"frames"`
	Meta   asepriteMeta    `json:"meta"`
}

// SpriteImageURL returns the token-free loopback HTTP GET URL for loading a sprite image or video via Authorization/X-Playtest-Token.
func (s *Service) SpriteImageURL(workspace, assetPath string) string {
	ws := strings.TrimSpace(workspace)
	ap := strings.TrimSpace(assetPath)
	if s.origin == "" || ws == "" || ap == "" {
		return ""
	}
	return fmt.Sprintf("%s/playtest/sprite-image?workspace=%s&path=%s", s.origin, url.QueryEscape(ws), url.QueryEscape(ap))
}

// SpriteScratchImageURL returns the token-free loopback HTTP GET URL for loading an isolated unbound scratch asset.
func (s *Service) SpriteScratchImageURL(scratchSessionID, assetPath string) string {
	sid := strings.TrimSpace(scratchSessionID)
	ap := strings.TrimSpace(assetPath)
	if s.origin == "" || sid == "" || ap == "" {
		return ""
	}
	return fmt.Sprintf("%s/playtest/sprite-image?scratchSessionId=%s&path=%s", s.origin, url.QueryEscape(sid), url.QueryEscape(ap))
}

// RefTemplateURL returns the loopback HTTP GET URL for the built-in 1920x1080 Character Reference Template PNG.
func (s *Service) RefTemplateURL() string {
	if s.origin == "" {
		return ""
	}
	return fmt.Sprintf("%s/playtest/ref-template", s.origin)
}

func readImageDimensions(imgPath string) (int, int, error) {
	f, err := os.Open(imgPath)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = f.Close() }()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0, err
	}
	return cfg.Width, cfg.Height, nil
}

func parseAsepriteManifest(raw []byte) ([]SpriteFrameSpec, []SpriteTagSpec, string, error) {
	var doc asepriteManifest
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, "", err
	}

	var frames []SpriteFrameSpec
	trimmed := strings.TrimSpace(string(doc.Frames))
	if strings.HasPrefix(trimmed, "[") {
		var arr []asepriteFrameEntry
		if err := json.Unmarshal(doc.Frames, &arr); err != nil {
			return nil, nil, "", err
		}
		for i, f := range arr {
			dur := f.Duration
			if dur <= 0 {
				dur = 100
			}
			frames = append(frames, SpriteFrameSpec{
				Index:      i,
				X:          f.Frame.X,
				Y:          f.Frame.Y,
				W:          f.Frame.W,
				H:          f.Frame.H,
				DurationMs: dur,
			})
		}
	} else if strings.HasPrefix(trimmed, "{") {
		var obj map[string]asepriteFrameEntry
		if err := json.Unmarshal(doc.Frames, &obj); err != nil {
			return nil, nil, "", err
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			ni, okI := trailingInt(keys[i])
			nj, okJ := trailingInt(keys[j])
			if okI && okJ && ni != nj {
				return ni < nj
			}
			return keys[i] < keys[j]
		})
		for i, k := range keys {
			f := obj[k]
			dur := f.Duration
			if dur <= 0 {
				dur = 100
			}
			frames = append(frames, SpriteFrameSpec{
				Index:      i,
				X:          f.Frame.X,
				Y:          f.Frame.Y,
				W:          f.Frame.W,
				H:          f.Frame.H,
				DurationMs: dur,
			})
		}
	}

	tags := make([]SpriteTagSpec, 0, len(doc.Meta.FrameTags))
	for _, t := range doc.Meta.FrameTags {
		dir := normalizeTagDirection(t.Direction)
		tags = append(tags, SpriteTagSpec{
			Name:      strings.TrimSpace(t.Name),
			From:      t.From,
			To:        t.To,
			Direction: dir,
		})
	}
	return frames, tags, strings.TrimSpace(doc.Meta.Image), nil
}

func trailingInt(s string) (int, bool) {
	base := strings.TrimSuffix(s, filepath.Ext(s))
	end := len(base)
	start := end
	for start > 0 && base[start-1] >= '0' && base[start-1] <= '9' {
		start--
	}
	if start == end {
		return 0, false
	}
	n, err := strconv.Atoi(base[start:end])
	return n, err == nil
}

func normalizeTagDirection(dir string) string {
	switch strings.ToLower(strings.TrimSpace(dir)) {
	case "reverse":
		return "reverse"
	case "pingpong":
		return "pingpong"
	default:
		return "forward"
	}
}

// LoadSpriteSheet reads a PNG sprite sheet and its Aseprite JSON manifest (or infers a default grid).
// When workspace is non-empty, asset paths are strictly confined inside workspace or Service.DataDir().
func (s *Service) LoadSpriteSheet(workspace, rawPath string) (SpriteSheetData, error) {
	ws := strings.TrimSpace(workspace)
	validateAsset := func(p, base string) (string, error) {
		trimmed := strings.TrimSpace(p)
		if ws != "" {
			target := trimmed
			if !filepath.IsAbs(target) &&
				!strings.HasPrefix(target, "file://") &&
				target != "~" &&
				!strings.HasPrefix(target, "~/") &&
				!strings.HasPrefix(target, "~\\") {
				if base != "" {
					target = filepath.Join(base, filepath.FromSlash(target))
				} else {
					target = filepath.Join(ws, filepath.FromSlash(target))
				}
			}
			return pathjail.ValidateSubpathAny(target, ws, s.dataDir)
		}
		return pathjail.ValidatePath(trimmed, base, s.dataDir)
	}

	safePath, err := validateAsset(rawPath, "")
	if err != nil {
		return SpriteSheetData{}, err
	}

	pngPath := safePath
	jsonPath := ""
	if strings.EqualFold(filepath.Ext(safePath), ".json") {
		jsonPath = safePath
		raw, err := os.ReadFile(jsonPath)
		if err != nil {
			return SpriteSheetData{}, fmt.Errorf("read sprite manifest %q: %w", jsonPath, err)
		}
		_, _, imgRef, err := parseAsepriteManifest(raw)
		if err != nil {
			return SpriteSheetData{}, fmt.Errorf("parse sprite manifest %q: %w", jsonPath, err)
		}
		if imgRef != "" {
			pngPath = filepath.Join(filepath.Dir(jsonPath), imgRef)
		} else {
			pngPath = strings.TrimSuffix(jsonPath, filepath.Ext(jsonPath)) + ".png"
		}
		pngPath, err = validateAsset(pngPath, filepath.Dir(jsonPath))
		if err != nil {
			return SpriteSheetData{}, err
		}
	} else {
		jsonPath = strings.TrimSuffix(pngPath, filepath.Ext(pngPath)) + ".json"
	}

	w, h, err := readImageDimensions(pngPath)
	if err != nil {
		return SpriteSheetData{}, fmt.Errorf("read sprite image %q: %w", pngPath, err)
	}

	var frames []SpriteFrameSpec
	var tags []SpriteTagSpec
	hasJson := false
	if raw, readErr := os.ReadFile(jsonPath); readErr == nil {
		if parsedFrames, parsedTags, _, parseErr := parseAsepriteManifest(raw); parseErr == nil && len(parsedFrames) > 0 {
			frames = parsedFrames
			tags = parsedTags
			hasJson = true
		}
	}

	frameW, frameH := w, h
	cols, rows := 1, 1
	if len(frames) > 0 && frames[0].W > 0 && frames[0].H > 0 {
		frameW = frames[0].W
		frameH = frames[0].H
		cols = max(1, w/frameW)
		rows = max(1, h/frameH)
	} else {
		// Heuristic for raw horizontal strips (e.g. 1024x256 -> 4x1 of 256x256)
		if w > h && w%h == 0 && w/h <= 16 {
			cols = w / h
			rows = 1
			frameW = h
			frameH = h
		}
		frames = make([]SpriteFrameSpec, 0, cols*rows)
		idx := 0
		for r := 0; r < rows; r++ {
			for c := 0; c < cols; c++ {
				frames = append(frames, SpriteFrameSpec{
					Index:      idx,
					X:          c * frameW,
					Y:          r * frameH,
					W:          frameW,
					H:          frameH,
					DurationMs: 100,
				})
				idx++
			}
		}
	}

	if len(tags) == 0 && len(frames) > 0 {
		tags = []SpriteTagSpec{
			{
				Name:      "idle",
				From:      0,
				To:        len(frames) - 1,
				Direction: "forward",
			},
		}
	}

	name := strings.TrimSuffix(filepath.Base(pngPath), filepath.Ext(pngPath))
	return SpriteSheetData{
		Name:        name,
		PngPath:     pngPath,
		JsonPath:    jsonPath,
		HasJson:     hasJson,
		ImageURL:    s.SpriteImageURL(ws, pngPath),
		SheetWidth:  w,
		SheetHeight: h,
		FrameWidth:  frameW,
		FrameHeight: frameH,
		Cols:        cols,
		Rows:        rows,
		Frames:      frames,
		Tags:        tags,
	}, nil
}

// SanitizeCharacterSlug normalizes a character or action name into a safe filesystem identifier.
func SanitizeCharacterSlug(raw, fallback string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for _, r := range lower {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('_')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return fallback
	}
	return out
}

// PickSafeChromaKeyForFile inspects an image file (e.g. a Character Reference) and returns
// either "#FF00FF" (magenta) or "#00FF00" (green), choosing whichever clashes less with the character's palette.
func PickSafeChromaKeyForFile(imgPath string) string {
	safePath, err := pathjail.ValidatePath(imgPath, "")
	if err != nil {
		return "#FF00FF"
	}
	f, err := os.Open(safePath)
	if err != nil {
		return "#FF00FF"
	}
	defer func() { _ = f.Close() }()
	src, _, err := image.Decode(f)
	if err != nil {
		return "#FF00FF"
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return "#FF00FF"
	}
	// Sample up to ~20k interior pixels to compare magenta vs green presence.
	stepX := max(1, w/140)
	stepY := max(1, h/140)
	magentaHits := 0
	greenHits := 0
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			r16, g16, b16, a16 := src.At(x, y).RGBA()
			if a16 < 0x4000 {
				continue
			}
			r, g, bl := int(r16>>8), int(g16>>8), int(b16>>8)
			if r > 150 && bl > 120 && r-g > 45 && bl-g > 35 {
				magentaHits++
			}
			if g > 140 && g-r > 45 && g-bl > 45 {
				greenHits++
			}
		}
	}
	if magentaHits > greenHits*2 && magentaHits > 20 {
		return "#00FF00"
	}
	return "#FF00FF"
}

// DetectChromaKeyFromImage samples the outer corners of an in-memory image and returns
// its detected hex chroma key (e.g. "#00FF00" or "#FF00FF"), or "" if transparent.
func DetectChromaKeyFromImage(src image.Image) string {
	if src == nil {
		return ""
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return ""
	}
	corners := []image.Point{
		{b.Min.X + 4, b.Min.Y + 4},
		{b.Max.X - 5, b.Min.Y + 4},
		{b.Min.X + 4, b.Max.Y - 5},
		{b.Max.X - 5, b.Max.Y - 5},
	}
	var sumR, sumG, sumB, opaqueCnt int
	for _, pt := range corners {
		px := max(b.Min.X, min(b.Max.X-1, pt.X))
		py := max(b.Min.Y, min(b.Max.Y-1, pt.Y))
		r16, g16, b16, a16 := src.At(px, py).RGBA()
		if a16 < 0xF000 {
			return ""
		}
		sumR += int(r16 >> 8)
		sumG += int(g16 >> 8)
		sumB += int(b16 >> 8)
		opaqueCnt++
	}
	if opaqueCnt == 0 {
		return ""
	}
	avgR, avgG, avgB := sumR/opaqueCnt, sumG/opaqueCnt, sumB/opaqueCnt
	// Snap near-pure chroma green / magenta / blue to canonical key hex for cleaner edge unmixing.
	if avgG > 160 && avgG-max(avgR, avgB) > 80 {
		return "#00FF00"
	}
	if avgR > 160 && avgB > 160 && min(avgR, avgB)-avgG > 80 {
		return "#FF00FF"
	}
	if avgB > 160 && avgB-max(avgR, avgG) > 80 {
		return "#0000FF"
	}
	return fmt.Sprintf("#%02X%02X%02X", avgR, avgG, avgB)
}

// DetectChromaKeyForFile samples the outer corners/borders of an existing opaque chroma sheet
// and returns its detected hex chroma key (e.g. "#FF00FF" or "#00FF00"), or "" if transparent.
func DetectChromaKeyForFile(imgPath string) string {
	safePath, err := pathjail.ValidatePath(imgPath, "")
	if err != nil {
		return ""
	}
	f, err := os.Open(safePath)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	src, _, err := image.Decode(f)
	if err != nil {
		return ""
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return ""
	}
	corners := []image.Point{
		{b.Min.X + 2, b.Min.Y + 2},
		{b.Max.X - 3, b.Min.Y + 2},
		{b.Min.X + 2, b.Max.Y - 3},
		{b.Max.X - 3, b.Max.Y - 3},
	}
	var sumR, sumG, sumB, opaqueCnt int
	for _, pt := range corners {
		px := max(b.Min.X, min(b.Max.X-1, pt.X))
		py := max(b.Min.Y, min(b.Max.Y-1, pt.Y))
		r16, g16, b16, a16 := src.At(px, py).RGBA()
		if a16 < 0xF000 {
			return ""
		}
		sumR += int(r16 >> 8)
		sumG += int(g16 >> 8)
		sumB += int(b16 >> 8)
		opaqueCnt++
	}
	if opaqueCnt == 0 {
		return ""
	}
	avgR, avgG, avgB := sumR/opaqueCnt, sumG/opaqueCnt, sumB/opaqueCnt
	return fmt.Sprintf("#%02X%02X%02X", avgR, avgG, avgB)
}

// BuildFullSheetBinaryMask builds a full-sheet lossless binary mask PNG matching chromaPngPath's
// exact pixel dimensions, painting white strictly inside the cell for frameIndex and black everywhere else.
// If chromaPngPath is smaller than 512x512 total area or has transparent pixels, it also writes a
// prepared opaque copy at preparedBasePath; otherwise preparedBasePath equals chromaPngPath.
func (s *Service) BuildFullSheetBinaryMask(chromaPngPath string, cols, rows, frameIndex int, cellMaskBase64 string, workDir string) (preparedBasePath string, maskPath string, cellRect image.Rectangle, sheetSize image.Point, err error) {
	safeChroma, err := pathjail.ValidatePath(chromaPngPath, "")
	if err != nil {
		return "", "", image.Rectangle{}, image.Point{}, err
	}
	srcFile, err := os.Open(safeChroma)
	if err != nil {
		return "", "", image.Rectangle{}, image.Point{}, fmt.Errorf("open chroma sheet: %w", err)
	}
	srcImg, _, err := image.Decode(srcFile)
	_ = srcFile.Close()
	if err != nil {
		return "", "", image.Rectangle{}, image.Point{}, fmt.Errorf("decode chroma sheet: %w", err)
	}

	cols = max(1, cols)
	rows = max(1, rows)
	totalCells := cols * rows
	if frameIndex < 0 || frameIndex >= totalCells {
		return "", "", image.Rectangle{}, image.Point{}, fmt.Errorf("frameIndex %d out of range (0..%d)", frameIndex, totalCells-1)
	}

	b := srcImg.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return "", "", image.Rectangle{}, image.Point{}, fmt.Errorf("invalid chroma sheet dimensions %dx%d", sw, sh)
	}

	// Ensure opaque sheet within Nano Banana 3 binary mask bounds (250k..4.2M px).
	editW, editH := sw, sh
	for editW*editH < 262144 {
		editW *= 2
		editH *= 2
	}
	for editW*editH > 4000000 || editW > 2048 || editH > 2048 {
		editW = max(256, editW/2)
		editH = max(256, editH/2)
	}

	hasAlpha := false
	for y := b.Min.Y; y < b.Max.Y && !hasAlpha; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := srcImg.At(x, y).RGBA()
			if a < 0xFFFF {
				hasAlpha = true
				break
			}
		}
	}

	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return "", "", image.Rectangle{}, image.Point{}, err
	}

	if !hasAlpha && editW == sw && editH == sh {
		preparedBasePath = safeChroma
	} else {
		// Prepare a clean 100%-opaque copy within bounds (filling any stray alpha with magenta).
		bg := color.RGBA{R: 255, G: 0, B: 255, A: 255}
		if detected := DetectChromaKeyForFile(safeChroma); len(detected) == 7 {
			if r, e1 := strconv.ParseUint(detected[1:3], 16, 8); e1 == nil {
				if g, e2 := strconv.ParseUint(detected[3:5], 16, 8); e2 == nil {
					if bl, e3 := strconv.ParseUint(detected[5:7], 16, 8); e3 == nil {
						bg = color.RGBA{R: uint8(r), G: uint8(g), B: uint8(bl), A: 255}
					}
				}
			}
		}
		prep := image.NewRGBA(image.Rect(0, 0, editW, editH))
		for y := 0; y < editH; y++ {
			sy := b.Min.Y + (y*sh)/max(1, editH)
			for x := 0; x < editW; x++ {
				sx := b.Min.X + (x*sw)/max(1, editW)
				r16, g16, b16, a16 := srcImg.At(sx, sy).RGBA()
				a := int(a16 >> 8)
				if a == 255 {
					prep.SetRGBA(x, y, color.RGBA{R: uint8(r16 >> 8), G: uint8(g16 >> 8), B: uint8(b16 >> 8), A: 255})
				} else if a == 0 {
					prep.SetRGBA(x, y, bg)
				} else {
					invA := 255 - a
					prep.SetRGBA(x, y, color.RGBA{
						R: uint8(min(255, int(r16>>8)+(int(bg.R)*invA)/255)),
						G: uint8(min(255, int(g16>>8)+(int(bg.G)*invA)/255)),
						B: uint8(min(255, int(b16>>8)+(int(bg.B)*invA)/255)),
						A: 255,
					})
				}
			}
		}
		preparedBasePath = filepath.Join(workDir, "sheet_base.png")
		var baseBuf bytes.Buffer
		if err := png.Encode(&baseBuf, prep); err != nil {
			return "", "", image.Rectangle{}, image.Point{}, err
		}
		if err := os.WriteFile(preparedBasePath, baseBuf.Bytes(), 0o644); err != nil {
			return "", "", image.Rectangle{}, image.Point{}, err
		}
	}

	// Decode base64 cell mask (strip optional data URL prefix)
	cleanB64 := strings.TrimSpace(cellMaskBase64)
	if idx := strings.Index(cleanB64, ","); idx >= 0 && strings.HasPrefix(cleanB64[:idx], "data:") {
		cleanB64 = cleanB64[idx+1:]
	}
	maskRaw, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil {
		return "", "", image.Rectangle{}, image.Point{}, fmt.Errorf("decode mask PNG: %w", err)
	}
	maskDecoded, _, err := image.Decode(bytes.NewReader(maskRaw))
	if err != nil {
		return "", "", image.Rectangle{}, image.Point{}, fmt.Errorf("parse mask image: %w", err)
	}

	// Compute target cell rectangle inside the full chroma sheet.
	colIdx := frameIndex % cols
	rowIdx := frameIndex / cols
	x0 := (colIdx * editW) / cols
	x1 := ((colIdx + 1) * editW) / cols
	y0 := (rowIdx * editH) / rows
	y1 := ((rowIdx + 1) * editH) / rows
	editCellRect := image.Rect(x0, y0, x1, y1)

	// Original-resolution cell rectangle for lossless splice-back into chromaPngPath.
	origX0 := (colIdx * sw) / cols
	origX1 := ((colIdx + 1) * sw) / cols
	origY0 := (rowIdx * sh) / rows
	origY1 := ((rowIdx + 1) * sh) / rows
	cellRect = image.Rect(origX0, origY0, origX1, origY1)

	// Build full-sheet binary mask: pure black everywhere, white ONLY inside painted strokes in editCellRect.
	fullMask := image.NewRGBA(image.Rect(0, 0, editW, editH))
	draw.Draw(fullMask, fullMask.Bounds(), &image.Uniform{color.RGBA{R: 0, G: 0, B: 0, A: 255}}, image.Point{}, draw.Src)

	mb := maskDecoded.Bounds()
	whiteCount := 0
	cw, ch := max(1, editCellRect.Dx()), max(1, editCellRect.Dy())
	for y := 0; y < ch; y++ {
		sy := mb.Min.Y + (y*mb.Dy())/ch
		for x := 0; x < cw; x++ {
			sx := mb.Min.X + (x*mb.Dx())/cw
			r, g, bl, a := maskDecoded.At(sx, sy).RGBA()
			if a > 0x4000 && (r+g+bl)/3 > 0x6000 {
				fullMask.SetRGBA(editCellRect.Min.X+x, editCellRect.Min.Y+y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
				whiteCount++
			}
		}
	}
	if whiteCount == 0 {
		return "", "", image.Rectangle{}, image.Point{}, fmt.Errorf("mask has no painted pixels; paint over the area you want AI to fix first")
	}

	maskPath = filepath.Join(workDir, "sheet_mask.png")
	var maskBuf bytes.Buffer
	if err := png.Encode(&maskBuf, fullMask); err != nil {
		return "", "", image.Rectangle{}, image.Point{}, err
	}
	if err := os.WriteFile(maskPath, maskBuf.Bytes(), 0o644); err != nil {
		return "", "", image.Rectangle{}, image.Point{}, err
	}

	return preparedBasePath, maskPath, cellRect, image.Point{X: sw, Y: sh}, nil
}

// SpliceChromaSheetCell copies strictly cellRect from editedSheetPath back into chromaPngPath,
// guaranteeing untouched frames in Layer 2 never drift by even a single pixel.
func (s *Service) SpliceChromaSheetCell(chromaPngPath string, cellRect image.Rectangle, editedSheetPath string) error {
	safeChroma, err := pathjail.ValidatePath(chromaPngPath, "")
	if err != nil {
		return err
	}
	origFile, err := os.Open(safeChroma)
	if err != nil {
		return err
	}
	origImg, _, err := image.Decode(origFile)
	_ = origFile.Close()
	if err != nil {
		return err
	}

	editFile, err := os.Open(editedSheetPath)
	if err != nil {
		return err
	}
	editImg, _, err := image.Decode(editFile)
	_ = editFile.Close()
	if err != nil {
		return err
	}

	ob := origImg.Bounds()
	ow, oh := ob.Dx(), ob.Dy()
	eb := editImg.Bounds()
	ew, eh := eb.Dx(), eb.Dy()

	canvas := image.NewRGBA(image.Rect(0, 0, ow, oh))
	draw.Draw(canvas, canvas.Bounds(), origImg, ob.Min, draw.Src)

	// Map cellRect coordinates from editedSheetPath back into origImg (exact 1:1 when dimensions match).
	for y := cellRect.Min.Y; y < cellRect.Max.Y; y++ {
		if y < 0 || y >= oh {
			continue
		}
		sy := eb.Min.Y + (y*eh)/max(1, oh)
		for x := cellRect.Min.X; x < cellRect.Max.X; x++ {
			if x < 0 || x >= ow {
				continue
			}
			sx := eb.Min.X + (x*ew)/max(1, ow)
			r16, g16, b16, _ := editImg.At(sx, sy).RGBA()
			canvas.SetRGBA(x, y, color.RGBA{
				R: uint8(r16 >> 8),
				G: uint8(g16 >> 8),
				B: uint8(b16 >> 8),
				A: 255,
			})
		}
	}

	var outBuf bytes.Buffer
	if err := png.Encode(&outBuf, canvas); err != nil {
		return err
	}
	return pathguard.WriteFileAtomic(safeChroma, outBuf.Bytes(), 0o644)
}

// CompactStripExcludingFrames copies only non-excluded cells from a grid PNG into outPath and returns the remaining column count.
func CompactStripExcludingFrames(pngPath string, cols, rows int, excluded []int, outPath string) (keptCols int, err error) {
	safePng, err := pathjail.ValidatePath(pngPath, "")
	if err != nil {
		return 0, err
	}
	f, err := os.Open(safePng)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	src, _, err := image.Decode(f)
	if err != nil {
		return 0, err
	}

	exclSet := make(map[int]bool, len(excluded))
	for _, idx := range excluded {
		exclSet[idx] = true
	}

	cols = max(1, cols)
	rows = max(1, rows)
	b := src.Bounds()
	cellW := max(1, b.Dx()/cols)
	cellH := max(1, b.Dy()/rows)

	var kept []image.Rectangle
	idx := 0
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			if !exclSet[idx] {
				kept = append(kept, image.Rect(b.Min.X+c*cellW, b.Min.Y+r*cellH, b.Min.X+(c+1)*cellW, b.Min.Y+(r+1)*cellH))
			}
			idx++
		}
	}
	if len(kept) == 0 {
		return 0, fmt.Errorf("cannot exclude all frames from %q", pngPath)
	}

	outImg := image.NewRGBA(image.Rect(0, 0, len(kept)*cellW, cellH))
	for i, srcRect := range kept {
		dstRect := image.Rect(i*cellW, 0, (i+1)*cellW, cellH)
		draw.Draw(outImg, dstRect, src, srcRect.Min, draw.Src)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, outImg); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return 0, err
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
		return 0, err
	}
	return len(kept), nil
}
