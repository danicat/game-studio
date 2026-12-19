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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const spriteProjectFormatVersion = 1

// SpriteProjectActionSpec is the serialized per-action state stored inside a .spriteproj.json file.
type SpriteProjectActionSpec struct {
	Name           string `json:"name"`
	Prompt         string `json:"prompt,omitempty"`
	FramesCount    int    `json:"framesCount"`
	FPS            int    `json:"fps"`
	VideoPath      string `json:"videoPath,omitempty"`
	VideoFilename  string `json:"videoFilename,omitempty"`
	ChromaPngPath  string `json:"chromaPngPath,omitempty"`
	ChromaKey      string `json:"chromaKey,omitempty"`
	ChromaCols     int    `json:"chromaCols,omitempty"`
	ChromaRows     int    `json:"chromaRows,omitempty"`
	SpritePngPath  string `json:"spritePngPath,omitempty"`
	ExcludedFrames []int  `json:"excludedFrames,omitempty"`
}

// SpriteProjectFile is the portable on-disk schema for *.spriteproj.json files.
type SpriteProjectFile struct {
	Version        int                       `json:"version"`
	SavedAt        string                    `json:"savedAt,omitempty"`
	WorkspaceRoot  string                    `json:"workspaceRoot,omitempty"`
	CharacterName  string                    `json:"characterName"`
	Style          string                    `json:"style"`
	RefPrompt      string                    `json:"refPrompt,omitempty"`
	SourceRefPath  string                    `json:"sourceRefPath,omitempty"`
	RefPath        string                    `json:"refPath,omitempty"`
	AnchorPosePath string                    `json:"anchorPosePath,omitempty"`
	AtlasPngPath   string                    `json:"atlasPngPath,omitempty"`
	AtlasJsonPath  string                    `json:"atlasJsonPath,omitempty"`
	ActiveAction   string                    `json:"activeAction,omitempty"`
	Actions        []SpriteProjectActionSpec `json:"actions"`
}

// PlaytestSpriteProjectSaveInput saves the current Sprite Studio session into a workspace .spriteproj.json file.
type PlaytestSpriteProjectSaveInput struct {
	Workspace      string                    `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	ProjectPath    string                    `json:"projectPath,omitempty" jsonschema:"Optional explicit .spriteproj.json output path (defaults to assets/raw/<char>/<char>.spriteproj.json)"`
	CharacterName  string                    `json:"characterName" jsonschema:"Character slug (e.g. hero)"`
	Style          string                    `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd or pixel-art"`
	RefPrompt      string                    `json:"refPrompt,omitempty" jsonschema:"Character description or normalization prompt"`
	SourceRefPath  string                    `json:"sourceRefPath,omitempty" jsonschema:"Optional original imported source image path before NB3 normalization"`
	RefPath        string                    `json:"refPath,omitempty" jsonschema:"Path to the active Layer 1 character reference image"`
	AnchorPosePath string                    `json:"anchorPosePath,omitempty" jsonschema:"Path to the cached 1280x720 flat-chroma anchor pose"`
	AtlasPngPath   string                    `json:"atlasPngPath,omitempty" jsonschema:"Path to the packed Master Sprite Sheet PNG"`
	AtlasJsonPath  string                    `json:"atlasJsonPath,omitempty" jsonschema:"Path to the packed Master Sprite Sheet JSON manifest"`
	ActiveAction   string                    `json:"activeAction,omitempty" jsonschema:"Currently selected action tab name"`
	Actions        []SpriteProjectActionSpec `json:"actions" jsonschema:"Ordered list of character actions and their references"`
}

// PlaytestSpriteProjectSaveOutput confirms the saved .spriteproj.json path on disk.
type PlaytestSpriteProjectSaveOutput struct {
	ProjectPath string `json:"projectPath"`
	Dir         string `json:"dir"`
	Filename    string `json:"filename"`
	SavedAt     string `json:"savedAt"`
}

// PlaytestSpriteProjectLoadInput opens a saved .spriteproj.json either from disk path or raw JSON content
// chosen via a native OS Open File Dialog.
type PlaytestSpriteProjectLoadInput struct {
	Workspace   string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	ProjectPath string `json:"projectPath,omitempty" jsonschema:"Path to an existing .spriteproj.json file on disk"`
	ProjectJson string `json:"projectJson,omitempty" jsonschema:"Raw JSON text read from an imported .spriteproj.json file"`
	Filename    string `json:"filename,omitempty" jsonschema:"Optional original filename when loading from raw JSON"`
}

// SpriteProjectActionHydrated is an action hydrated with live loopback URLs and reloaded sprite manifests.
type SpriteProjectActionHydrated struct {
	Name           string                    `json:"name"`
	Prompt         string                    `json:"prompt"`
	FramesCount    int                       `json:"framesCount"`
	FPS            int                       `json:"fps"`
	VideoPath      string                    `json:"videoPath,omitempty"`
	VideoURL       string                    `json:"videoUrl,omitempty"`
	VideoFilename  string                    `json:"videoFilename,omitempty"`
	ChromaPngPath  string                    `json:"chromaPngPath,omitempty"`
	ChromaImageURL string                    `json:"chromaImageUrl,omitempty"`
	ChromaKey      string                    `json:"chromaKey,omitempty"`
	ChromaCols     int                       `json:"chromaCols,omitempty"`
	ChromaRows     int                       `json:"chromaRows,omitempty"`
	Sprite         *playtest.SpriteSheetData `json:"sprite,omitempty"`
	ExcludedFrames []int                     `json:"excludedFrames,omitempty"`
}

// PlaytestSpriteProjectLoadOutput returns the full hydrated Sprite Studio project ready to restore in UI.
type PlaytestSpriteProjectLoadOutput struct {
	ProjectPath      string                        `json:"projectPath"`
	ProjectWorkspace string                        `json:"projectWorkspace,omitempty"`
	Dir              string                        `json:"dir,omitempty"`
	Filename         string                        `json:"filename"`
	SavedAt        string                        `json:"savedAt,omitempty"`
	CharacterName  string                        `json:"characterName"`
	Style          string                        `json:"style"`
	RefPrompt      string                        `json:"refPrompt,omitempty"`
	SourceRefPath  string                        `json:"sourceRefPath,omitempty"`
	RefPath        string                        `json:"refPath,omitempty"`
	RefImageURL    string                        `json:"refImageUrl,omitempty"`
	AnchorPosePath string                        `json:"anchorPosePath,omitempty"`
	AtlasPngPath   string                        `json:"atlasPngPath,omitempty"`
	AtlasJsonPath  string                        `json:"atlasJsonPath,omitempty"`
	AtlasSprite    *playtest.SpriteSheetData     `json:"atlasSprite,omitempty"`
	ActiveAction   string                        `json:"activeAction"`
	Actions        []SpriteProjectActionHydrated `json:"actions"`
	MissingAssets  []string                      `json:"missingAssets,omitempty"`
}

func relativizeProjectPath(ws, rawPath string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || ws == "" {
		return trimmed
	}
	if !filepath.IsAbs(trimmed) {
		return filepath.ToSlash(filepath.Clean(trimmed))
	}
	rel, err := filepath.Rel(ws, trimmed)
	if err == nil && rel != "" && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
		return filepath.ToSlash(rel)
	}
	return trimmed
}

func confineWorkspacePath(svc *playtest.Service, ws, rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", fmt.Errorf("missing or empty path")
	}
	target := trimmed
	if !filepath.IsAbs(target) &&
		!strings.HasPrefix(target, "file://") &&
		target != "~" &&
		!strings.HasPrefix(target, "~/") &&
		!strings.HasPrefix(target, "~\\") {
		target = filepath.Join(ws, filepath.FromSlash(target))
	}
	if svc != nil && strings.TrimSpace(svc.DataDir()) != "" {
		return pathjail.ValidateSubpathAny(target, ws, svc.DataDir())
	}
	return pathjail.ValidateSubpathAny(target, ws)
}

func existingFilePath(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func makePlaytestSpriteProjectSaveHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteProjectSaveInput, PlaytestSpriteProjectSaveOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSpriteProjectSaveInput) (*mcp.CallToolResult, PlaytestSpriteProjectSaveOutput, error) {
		ws, err := resolveActiveWorkspaceDir(svc, in.Workspace)
		if err != nil {
			return nil, PlaytestSpriteProjectSaveOutput{}, err
		}
		charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
		style := "2d-hd"
		if strings.EqualFold(strings.TrimSpace(in.Style), "pixel-art") {
			style = "pixel-art"
		}

		targetPath := strings.TrimSpace(in.ProjectPath)
		if targetPath == "" {
			targetPath = filepath.Join(ws, "assets", "raw", charSlug, charSlug+".spriteproj.json")
		}
		if !strings.HasSuffix(strings.ToLower(targetPath), ".json") {
			targetPath += ".spriteproj.json"
		}
		safeTarget, err := pathjail.ValidateSubpath(ws, targetPath, svc.DataDir())
		if err != nil {
			return nil, PlaytestSpriteProjectSaveOutput{}, fmt.Errorf("projectPath %q: %w", targetPath, err)
		}

		actions := make([]SpriteProjectActionSpec, 0, len(in.Actions))
		for _, a := range in.Actions {
			name := playtest.SanitizeCharacterSlug(a.Name, "")
			if name == "" {
				continue
			}
			frames := a.FramesCount
			if frames <= 0 {
				frames = defaultFramesForAction(name)
			}
			fps := a.FPS
			if fps <= 0 {
				fps = 10
			}
			actions = append(actions, SpriteProjectActionSpec{
				Name:           name,
				Prompt:         strings.TrimSpace(a.Prompt),
				FramesCount:    frames,
				FPS:            fps,
				VideoPath:      relativizeProjectPath(ws, a.VideoPath),
				VideoFilename:  strings.TrimSpace(a.VideoFilename),
				ChromaPngPath:  relativizeProjectPath(ws, a.ChromaPngPath),
				ChromaKey:      strings.ToUpper(strings.TrimSpace(a.ChromaKey)),
				ChromaCols:     a.ChromaCols,
				ChromaRows:     a.ChromaRows,
				SpritePngPath:  relativizeProjectPath(ws, a.SpritePngPath),
				ExcludedFrames: a.ExcludedFrames,
			})
		}
		if len(actions) == 0 {
			actions = append(actions, SpriteProjectActionSpec{
				Name:        "idle",
				FramesCount: 6,
				FPS:         8,
			})
		}

		savedAt := time.Now().UTC().Format(time.RFC3339)
		doc := SpriteProjectFile{
			Version:        spriteProjectFormatVersion,
			SavedAt:        savedAt,
			WorkspaceRoot:  ws,
			CharacterName:  charSlug,
			Style:          style,
			RefPrompt:      strings.TrimSpace(in.RefPrompt),
			SourceRefPath:  relativizeProjectPath(ws, in.SourceRefPath),
			RefPath:        relativizeProjectPath(ws, in.RefPath),
			AnchorPosePath: relativizeProjectPath(ws, in.AnchorPosePath),
			AtlasPngPath:   relativizeProjectPath(ws, in.AtlasPngPath),
			AtlasJsonPath:  relativizeProjectPath(ws, in.AtlasJsonPath),
			ActiveAction:   playtest.SanitizeCharacterSlug(in.ActiveAction, actions[0].Name),
			Actions:        actions,
		}

		raw, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return nil, PlaytestSpriteProjectSaveOutput{}, fmt.Errorf("marshal sprite project: %w", err)
		}
		raw = append(raw, '\n')

		// Co-editing guard: skip writing to disk when existing file bytes are identical.
		skipWrite := false
		if existingRaw, readErr := os.ReadFile(safeTarget); readErr == nil {
			if bytes.Equal(existingRaw, raw) {
				skipWrite = true
			} else {
				var existingDoc SpriteProjectFile
				if json.Unmarshal(existingRaw, &existingDoc) == nil && existingDoc.SavedAt != "" {
					docSameTS := doc
					docSameTS.SavedAt = existingDoc.SavedAt
					if sameRaw, mErr := json.MarshalIndent(docSameTS, "", "  "); mErr == nil {
						sameRaw = append(sameRaw, '\n')
						if bytes.Equal(existingRaw, sameRaw) {
							skipWrite = true
							savedAt = existingDoc.SavedAt
						}
					}
				}
			}
		}

		if !skipWrite {
			if err := os.MkdirAll(filepath.Dir(safeTarget), 0o755); err != nil {
				return nil, PlaytestSpriteProjectSaveOutput{}, fmt.Errorf("create project directory: %w", err)
			}
			tmpFile, err := os.CreateTemp(filepath.Dir(safeTarget), ".spriteproj-*.tmp")
			if err != nil {
				return nil, PlaytestSpriteProjectSaveOutput{}, fmt.Errorf("create temp project file: %w", err)
			}
			tmpPath := tmpFile.Name()
			if _, err := tmpFile.Write(raw); err != nil {
				_ = tmpFile.Close()
				_ = os.Remove(tmpPath)
				return nil, PlaytestSpriteProjectSaveOutput{}, fmt.Errorf("write temp project file: %w", err)
			}
			if err := tmpFile.Close(); err != nil {
				_ = os.Remove(tmpPath)
				return nil, PlaytestSpriteProjectSaveOutput{}, fmt.Errorf("close temp project file: %w", err)
			}
			if err := os.Rename(tmpPath, safeTarget); err != nil {
				_ = os.Remove(tmpPath)
				return nil, PlaytestSpriteProjectSaveOutput{}, fmt.Errorf("save sprite project: %w", err)
			}
		}

		return nil, PlaytestSpriteProjectSaveOutput{
			ProjectPath: safeTarget,
			Dir:         filepath.Dir(safeTarget),
			Filename:    filepath.Base(safeTarget),
			SavedAt:     savedAt,
		}, nil
	}
}

func makePlaytestSpriteProjectLoadHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteProjectLoadInput, PlaytestSpriteProjectLoadOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSpriteProjectLoadInput) (*mcp.CallToolResult, PlaytestSpriteProjectLoadOutput, error) {
		ws, err := resolveActiveWorkspaceDir(svc, in.Workspace)
		if err != nil {
			return nil, PlaytestSpriteProjectLoadOutput{}, err
		}

		var raw []byte
		var projectPath string
		var projectDir string
		filename := strings.TrimSpace(in.Filename)

		if rawText := strings.TrimSpace(in.ProjectJson); rawText != "" {
			raw = []byte(rawText)
			if filename == "" {
				filename = "sprite.spriteproj.json"
			}
		} else {
			reqPath := strings.TrimSpace(in.ProjectPath)
			if reqPath == "" {
				return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("projectPath or projectJson is required to open a sprite project")
			}
			safePath, err := confineWorkspacePath(svc, ws, reqPath)
			if err != nil {
				return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("projectPath %q: %w", reqPath, err)
			}
			data, err := os.ReadFile(safePath)
			if err != nil {
				return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("read sprite project %q: %w", safePath, err)
			}
			raw = data
			projectPath = safePath
			projectDir = filepath.Dir(safePath)
			filename = filepath.Base(safePath)
		}

		var doc SpriteProjectFile
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("invalid sprite project JSON: %w", err)
		}
		if doc.Version <= 0 || strings.TrimSpace(doc.CharacterName) == "" {
			var probe map[string]any
			if json.Unmarshal(raw, &probe) == nil {
				if _, hasMeta := probe["meta"]; hasMeta {
					if _, hasFrames := probe["frames"]; hasFrames {
						return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("%q is an Aseprite sprite manifest, not a Sprite Studio project. Open a .spriteproj.json file instead", filename)
					}
				}
			}
			return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("file is not a valid Game Studio sprite project (.spriteproj.json)")
		}

		charSlug := playtest.SanitizeCharacterSlug(doc.CharacterName, "hero")
		if projectPath == "" {
			// When opened via browser file dialog from disk, default future saves to workspace project path.
			projectPath = filepath.Join(ws, "assets", "raw", charSlug, charSlug+".spriteproj.json")
		}

		style := "2d-hd"
		if strings.EqualFold(strings.TrimSpace(doc.Style), "pixel-art") {
			style = "pixel-art"
		}

		var missing []string
		out := PlaytestSpriteProjectLoadOutput{
			ProjectPath:      projectPath,
			ProjectWorkspace: ws,
			Dir:              projectDir,
			Filename:         filename,
			SavedAt:          doc.SavedAt,
			CharacterName:    charSlug,
			Style:            style,
			RefPrompt:        doc.RefPrompt,
			ActiveAction:     playtest.SanitizeCharacterSlug(doc.ActiveAction, "idle"),
			Actions:          make([]SpriteProjectActionHydrated, 0, len(doc.Actions)),
		}

		if doc.SourceRefPath != "" {
			resolved, cErr := confineWorkspacePath(svc, ws, doc.SourceRefPath)
			if cErr != nil {
				return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("sourceRefPath %q: %w", doc.SourceRefPath, cErr)
			}
			if existingFilePath(resolved) {
				out.SourceRefPath = resolved
			}
		}
		if doc.RefPath != "" {
			resolved, cErr := confineWorkspacePath(svc, ws, doc.RefPath)
			if cErr != nil {
				return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("refPath %q: %w", doc.RefPath, cErr)
			}
			if existingFilePath(resolved) {
				out.RefPath = resolved
				out.RefImageURL = svc.SpriteImageURL(ws, resolved)
			} else {
				missing = append(missing, "reference: "+doc.RefPath)
			}
		}
		if doc.AnchorPosePath != "" {
			resolved, cErr := confineWorkspacePath(svc, ws, doc.AnchorPosePath)
			if cErr != nil {
				return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("anchorPosePath %q: %w", doc.AnchorPosePath, cErr)
			}
			if existingFilePath(resolved) {
				out.AnchorPosePath = resolved
			}
		}
		if doc.AtlasPngPath != "" {
			resolved, cErr := confineWorkspacePath(svc, ws, doc.AtlasPngPath)
			if cErr != nil {
				return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("atlasPngPath %q: %w", doc.AtlasPngPath, cErr)
			}
			if existingFilePath(resolved) {
				if loaded, err := svc.LoadSpriteSheet(ws, resolved); err == nil {
					out.AtlasPngPath = loaded.PngPath
					out.AtlasJsonPath = loaded.JsonPath
					out.AtlasSprite = &loaded
				}
			} else {
				missing = append(missing, "master sheet: "+doc.AtlasPngPath)
			}
		}

		for _, a := range doc.Actions {
			name := playtest.SanitizeCharacterSlug(a.Name, "")
			if name == "" {
				continue
			}
			frames := a.FramesCount
			if frames <= 0 {
				frames = defaultFramesForAction(name)
			}
			fps := a.FPS
			if fps <= 0 {
				fps = 10
			}
			hyd := SpriteProjectActionHydrated{
				Name:           name,
				Prompt:         a.Prompt,
				FramesCount:    frames,
				FPS:            fps,
				VideoFilename:  a.VideoFilename,
				ChromaKey:      a.ChromaKey,
				ChromaCols:     a.ChromaCols,
				ChromaRows:     a.ChromaRows,
				ExcludedFrames: a.ExcludedFrames,
			}
			if a.VideoPath != "" {
				resolved, cErr := confineWorkspacePath(svc, ws, a.VideoPath)
				if cErr != nil {
					return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("action %q videoPath %q: %w", name, a.VideoPath, cErr)
				}
				if existingFilePath(resolved) {
					hyd.VideoPath = resolved
					hyd.VideoURL = svc.SpriteImageURL(ws, resolved)
					if hyd.VideoFilename == "" {
						hyd.VideoFilename = filepath.Base(resolved)
					}
				} else {
					missing = append(missing, fmt.Sprintf("%s video: %s", name, a.VideoPath))
				}
			}
			if a.ChromaPngPath != "" {
				resolved, cErr := confineWorkspacePath(svc, ws, a.ChromaPngPath)
				if cErr != nil {
					return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("action %q chromaPngPath %q: %w", name, a.ChromaPngPath, cErr)
				}
				if existingFilePath(resolved) {
					hyd.ChromaPngPath = resolved
					hyd.ChromaImageURL = svc.SpriteImageURL(ws, resolved)
				} else {
					missing = append(missing, fmt.Sprintf("%s chroma: %s", name, a.ChromaPngPath))
				}
			}
			if a.SpritePngPath != "" {
				resolved, cErr := confineWorkspacePath(svc, ws, a.SpritePngPath)
				if cErr != nil {
					return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("action %q spritePngPath %q: %w", name, a.SpritePngPath, cErr)
				}
				if existingFilePath(resolved) {
					if loaded, err := svc.LoadSpriteSheet(ws, resolved); err == nil {
						hyd.Sprite = &loaded
					}
				} else {
					missing = append(missing, fmt.Sprintf("%s sprite: %s", name, a.SpritePngPath))
				}
			}
			out.Actions = append(out.Actions, hyd)
		}

		if len(out.Actions) == 0 {
			out.Actions = append(out.Actions, SpriteProjectActionHydrated{
				Name:        "idle",
				FramesCount: 6,
				FPS:         8,
			})
		}
		out.MissingAssets = missing

		if out.Dir == "" && projectPath != "" {
			out.Dir = filepath.Dir(projectPath)
		}

		return nil, out, nil
	}
}

// SpriteProjectListItem describes one .spriteproj.json discovered strictly inside the active checkout.
type SpriteProjectListItem struct {
	CharacterName string `json:"characterName"`
	Filename      string `json:"filename"`
	Path          string `json:"path"`
	RelPath       string `json:"relPath"`
	Style         string `json:"style,omitempty"`
	ActionCount   int    `json:"actionCount"`
	UpdatedAt     string `json:"updatedAt,omitempty"`
	ThumbnailURL  string `json:"thumbnailUrl,omitempty"`
}

// DiscoverWorkspaceSpriteProjects lists canonical sprite projects strictly at
// <checkout>/assets/raw/<character>/*.spriteproj.json (zero recursive tree scanning).
func DiscoverWorkspaceSpriteProjects(svc *playtest.Service, workspace string) []SpriteProjectListItem {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return nil
	}
	cleanWS := filepath.Clean(ws)
	rawRoot := filepath.Join(cleanWS, "assets", "raw")
	entries, err := os.ReadDir(rawRoot)
	if err != nil {
		return nil
	}

	var items []SpriteProjectListItem
	seen := make(map[string]struct{})
	for _, dirEntry := range entries {
		if !dirEntry.IsDir() || strings.HasPrefix(dirEntry.Name(), ".") {
			continue
		}
		charDir := filepath.Join(rawRoot, dirEntry.Name())
		subEntries, subErr := os.ReadDir(charDir)
		if subErr != nil {
			continue
		}
		for _, f := range subEntries {
			if f.IsDir() || !strings.HasSuffix(strings.ToLower(f.Name()), ".spriteproj.json") {
				continue
			}
			clean := filepath.Clean(filepath.Join(charDir, f.Name()))
			if _, dup := seen[clean]; dup {
				continue
			}
			seen[clean] = struct{}{}
			raw, readErr := os.ReadFile(clean)
			if readErr != nil {
				continue
			}
			var doc SpriteProjectFile
			if json.Unmarshal(raw, &doc) != nil || doc.Version <= 0 || strings.TrimSpace(doc.CharacterName) == "" {
				continue
			}
			thumbCandidates := []string{doc.RefPath, doc.AtlasPngPath}
			for _, a := range doc.Actions {
				thumbCandidates = append(thumbCandidates, a.SpritePngPath, a.ChromaPngPath)
			}
			thumbURL := ""
			if svc != nil {
				for _, cand := range thumbCandidates {
					if strings.TrimSpace(cand) == "" {
						continue
					}
					if resolved, cErr := confineWorkspacePath(svc, cleanWS, cand); cErr == nil && existingFilePath(resolved) {
						thumbURL = svc.SpriteImageURL(cleanWS, resolved)
						break
					}
				}
			}
			updatedAt := strings.TrimSpace(doc.SavedAt)
			if updatedAt == "" {
				if info, statErr := f.Info(); statErr == nil {
					updatedAt = info.ModTime().UTC().Format(time.RFC3339)
				}
			}
			style := strings.TrimSpace(doc.Style)
			if style != "pixel-art" {
				style = "2d-hd"
			}
			rel := relativizeProjectPath(cleanWS, clean)
			items = append(items, SpriteProjectListItem{
				CharacterName: playtest.SanitizeCharacterSlug(doc.CharacterName, strings.TrimSuffix(f.Name(), ".spriteproj.json")),
				Filename:      f.Name(),
				Path:          clean,
				RelPath:       rel,
				Style:         style,
				ActionCount:   len(doc.Actions),
				UpdatedAt:     updatedAt,
				ThumbnailURL:  thumbURL,
			})
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].UpdatedAt != items[j].UpdatedAt {
			return items[i].UpdatedAt > items[j].UpdatedAt
		}
		return items[i].RelPath < items[j].RelPath
	})
	return items
}

func copyFileAtomic(src, dst string) error {
	cleanSrc := filepath.Clean(src)
	cleanDst := filepath.Clean(dst)
	if cleanSrc == cleanDst {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(cleanDst), 0o755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	in, err := os.Open(cleanSrc)
	if err != nil {
		return fmt.Errorf("open source file %q: %w", cleanSrc, err)
	}
	defer func() { _ = in.Close() }()

	tmpFile, err := os.CreateTemp(filepath.Dir(cleanDst), ".import-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	if _, err := io.Copy(tmpFile, in); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("copy file to %q: %w", cleanDst, err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, cleanDst); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("move copied file to %q: %w", cleanDst, err)
	}
	return nil
}
