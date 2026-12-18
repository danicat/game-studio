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

// PlaytestSpriteProjectSaveOutput confirms the saved .spriteproj.json path and loopback download URL.
type PlaytestSpriteProjectSaveOutput struct {
	ProjectPath string `json:"projectPath"`
	Dir         string `json:"dir"`
	Filename    string `json:"filename"`
	DownloadURL string `json:"downloadUrl"`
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

func resolveProjectAssetPath(ws, projectDir, savedWorkspaceRoot, storedPath string) string {
	trimmed := strings.TrimSpace(storedPath)
	if trimmed == "" {
		return ""
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	rel := filepath.FromSlash(trimmed)

	// 1. Resolve relative to the opened project's own directory and its ancestor workspace roots first.
	//    This guarantees opening a project stored inside workspace B (e.g. <wsB>/assets/raw/hero/hero.spriteproj.json)
	//    always resolves assets from workspace B even when workspace A is currently active in Playtest.
	if pd := strings.TrimSpace(projectDir); pd != "" {
		cur := filepath.Clean(pd)
		for depth := 0; depth < 6; depth++ {
			cand := filepath.Join(cur, rel)
			if existingFilePath(cand) {
				return cand
			}
			parent := filepath.Dir(cur)
			if parent == cur || filepath.Dir(parent) == parent {
				break
			}
			cur = parent
		}
		// Fallback: sibling file placed right next to the .spriteproj.json (for moved/copied folders).
		if base := filepath.Base(rel); base != "" && base != "." && base != string(filepath.Separator) {
			sib := filepath.Join(pd, base)
			if existingFilePath(sib) {
				return sib
			}
		}
	}

	// 2. Resolve against the workspace root recorded inside the project file (covers projects saved outside the workspace).
	if sw := strings.TrimSpace(savedWorkspaceRoot); sw != "" {
		cand := filepath.Join(sw, rel)
		if existingFilePath(cand) {
			return cand
		}
	}

	// 3. Only resolve against activeWS when the project had neither a disk projectDir nor a savedWorkspaceRoot
	//    (for example, raw imported JSON text without workspace metadata). Never silently cross-contaminate workspaces.
	if strings.TrimSpace(projectDir) == "" && strings.TrimSpace(savedWorkspaceRoot) == "" {
		if activeWS := strings.TrimSpace(ws); activeWS != "" {
			cand := filepath.Join(activeWS, rel)
			if existingFilePath(cand) {
				return cand
			}
		}
	}
	return trimmed
}

func inferProjectWorkspace(projectDir, savedWorkspaceRoot, activeWS string, sampleStoredPaths []string) string {
	if pd := strings.TrimSpace(projectDir); pd != "" {
		// Walk up from projectDir looking for an ancestor that resolves any relative asset path in the project.
		cur := filepath.Clean(pd)
		for depth := 0; depth < 6; depth++ {
			for _, sp := range sampleStoredPaths {
				trimmed := strings.TrimSpace(sp)
				if trimmed == "" || filepath.IsAbs(trimmed) {
					continue
				}
				if existingFilePath(filepath.Join(cur, filepath.FromSlash(trimmed))) {
					return cur
				}
			}
			parent := filepath.Dir(cur)
			if parent == cur || filepath.Dir(parent) == parent {
				break
			}
			cur = parent
		}

		// Conventional layout fallback: <workspace>/assets/raw/<char> -> <workspace>.
		slashed := filepath.ToSlash(filepath.Clean(pd))
		if idx := strings.LastIndex(strings.ToLower(slashed), "/assets/raw/"); idx > 0 {
			cand := filepath.FromSlash(slashed[:idx])
			if info, err := os.Stat(cand); err == nil && info.IsDir() {
				return cand
			}
		}

		// Go module root fallback.
		cur = filepath.Clean(pd)
		for depth := 0; depth < 6; depth++ {
			if existingFilePath(filepath.Join(cur, "go.mod")) {
				return cur
			}
			parent := filepath.Dir(cur)
			if parent == cur || filepath.Dir(parent) == parent {
				break
			}
			cur = parent
		}
	}
	if sw := strings.TrimSpace(savedWorkspaceRoot); sw != "" {
		if info, err := os.Stat(sw); err == nil && info.IsDir() {
			return sw
		}
	}
	return strings.TrimSpace(activeWS)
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
		safeTarget, err := pathjail.ValidatePath(targetPath, ws)
		if err != nil {
			return nil, PlaytestSpriteProjectSaveOutput{}, fmt.Errorf("projectPath %q: %w", targetPath, err)
		}
		if !strings.HasSuffix(strings.ToLower(safeTarget), ".json") {
			safeTarget += ".spriteproj.json"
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

		_ = svc.SetWorkspaceSpriteProject(ws, safeTarget)

		return nil, PlaytestSpriteProjectSaveOutput{
			ProjectPath: safeTarget,
			Dir:         filepath.Dir(safeTarget),
			Filename:    filepath.Base(safeTarget),
			DownloadURL: svc.SpriteImageURL(safeTarget),
			SavedAt:     savedAt,
		}, nil
	}
}

func makePlaytestSpriteProjectLoadHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteProjectLoadInput, PlaytestSpriteProjectLoadOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSpriteProjectLoadInput) (*mcp.CallToolResult, PlaytestSpriteProjectLoadOutput, error) {
		ws, _ := resolveActiveWorkspaceDir(svc, in.Workspace)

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
			if reqPath == "" && ws != "" {
				reqPath = strings.TrimSpace(svc.GetWorkspaceSpriteProject(ws))
			}
			if reqPath == "" {
				return nil, PlaytestSpriteProjectLoadOutput{}, fmt.Errorf("projectPath or projectJson is required to open a sprite project")
			}
			safePath, err := pathjail.ValidatePath(reqPath, "")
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

		samplePaths := []string{doc.RefPath, doc.SourceRefPath, doc.AnchorPosePath, doc.AtlasPngPath}
		for _, a := range doc.Actions {
			samplePaths = append(samplePaths, a.VideoPath, a.ChromaPngPath, a.SpritePngPath)
		}
		projectWS := inferProjectWorkspace(projectDir, doc.WorkspaceRoot, ws, samplePaths)

		charSlug := playtest.SanitizeCharacterSlug(doc.CharacterName, "hero")
		if projectPath == "" && projectWS != "" {
			// When opened via browser file dialog from disk, default future saves to workspace project path.
			projectPath = filepath.Join(projectWS, "assets", "raw", charSlug, charSlug+".spriteproj.json")
		}

		style := "2d-hd"
		if strings.EqualFold(strings.TrimSpace(doc.Style), "pixel-art") {
			style = "pixel-art"
		}

		var missing []string
		out := PlaytestSpriteProjectLoadOutput{
			ProjectPath:      projectPath,
			ProjectWorkspace: projectWS,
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
			resolved := resolveProjectAssetPath(projectWS, projectDir, doc.WorkspaceRoot, doc.SourceRefPath)
			if existingFilePath(resolved) {
				out.SourceRefPath = resolved
			}
		}
		if doc.RefPath != "" {
			resolved := resolveProjectAssetPath(projectWS, projectDir, doc.WorkspaceRoot, doc.RefPath)
			if existingFilePath(resolved) {
				out.RefPath = resolved
				out.RefImageURL = svc.SpriteImageURL(resolved)
			} else {
				missing = append(missing, "reference: "+doc.RefPath)
			}
		}
		if doc.AnchorPosePath != "" {
			resolved := resolveProjectAssetPath(projectWS, projectDir, doc.WorkspaceRoot, doc.AnchorPosePath)
			if existingFilePath(resolved) {
				out.AnchorPosePath = resolved
			}
		}
		if doc.AtlasPngPath != "" {
			resolved := resolveProjectAssetPath(projectWS, projectDir, doc.WorkspaceRoot, doc.AtlasPngPath)
			if existingFilePath(resolved) {
				if loaded, err := svc.LoadSpriteSheet(resolved); err == nil {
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
				resolved := resolveProjectAssetPath(projectWS, projectDir, doc.WorkspaceRoot, a.VideoPath)
				if existingFilePath(resolved) {
					hyd.VideoPath = resolved
					hyd.VideoURL = svc.SpriteImageURL(resolved)
					if hyd.VideoFilename == "" {
						hyd.VideoFilename = filepath.Base(resolved)
					}
				} else {
					missing = append(missing, fmt.Sprintf("%s video: %s", name, a.VideoPath))
				}
			}
			if a.ChromaPngPath != "" {
				resolved := resolveProjectAssetPath(projectWS, projectDir, doc.WorkspaceRoot, a.ChromaPngPath)
				if existingFilePath(resolved) {
					hyd.ChromaPngPath = resolved
					hyd.ChromaImageURL = svc.SpriteImageURL(resolved)
				} else {
					missing = append(missing, fmt.Sprintf("%s chroma: %s", name, a.ChromaPngPath))
				}
			}
			if a.SpritePngPath != "" {
				resolved := resolveProjectAssetPath(projectWS, projectDir, doc.WorkspaceRoot, a.SpritePngPath)
				if existingFilePath(resolved) {
					if loaded, err := svc.LoadSpriteSheet(resolved); err == nil {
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

		if projectPath != "" && existingFilePath(projectPath) {
			_ = svc.SetWorkspaceSpriteProject(projectWS, projectPath)
		}
		if out.Dir == "" && projectPath != "" {
			out.Dir = filepath.Dir(projectPath)
		}

		return nil, out, nil
	}
}

var (
	pickOpenFileFn = playtest.PickOpenFile
	pickSaveFileFn = playtest.PickSaveFile
)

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
					resolved := resolveProjectAssetPath(cleanWS, charDir, doc.WorkspaceRoot, cand)
					if existingFilePath(resolved) {
						thumbURL = svc.SpriteImageURL(resolved)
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

// PlaytestResolveWorkspaceInput inspects a single explicit workspace directory (or linked git worktree) statelessly.
type PlaytestResolveWorkspaceInput struct {
	Workspace string `json:"workspace" jsonschema:"Directory path or file:// URI of the Go project or git worktree"`
	Pkg       string `json:"pkg,omitempty" jsonschema:"Optional relative Go main package path"`
}

// PlaytestResolveWorkspaceOutput returns resolved packages, git metadata, and checkout-scoped sprite projects.
type PlaytestResolveWorkspaceOutput struct {
	Info           playtest.WorkspaceInfo  `json:"info"`
	SpriteProjects []SpriteProjectListItem `json:"spriteProjects,omitempty"`
}

func makePlaytestResolveWorkspaceHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestResolveWorkspaceInput, PlaytestResolveWorkspaceOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestResolveWorkspaceInput) (*mcp.CallToolResult, PlaytestResolveWorkspaceOutput, error) {
		info, err := svc.ResolveWorkspace(in.Workspace, in.Pkg)
		if err != nil {
			return nil, PlaytestResolveWorkspaceOutput{}, err
		}
		return nil, PlaytestResolveWorkspaceOutput{
			Info:           info,
			SpriteProjects: DiscoverWorkspaceSpriteProjects(svc, info.Workspace),
		}, nil
	}
}

// PlaytestFsPickFileInput opens a native OS Open File dialog rooted at a deterministic folder.
type PlaytestFsPickFileInput struct {
	Kind          string `json:"kind" jsonschema:"File picker kind: project, image, or video"`
	Workspace     string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	CharacterName string `json:"characterName,omitempty" jsonschema:"Character slug used for default workspace folder and asset staging"`
	Action        string `json:"action,omitempty" jsonschema:"Action slug used when importing a video reference"`
	DefaultDir    string `json:"defaultDir,omitempty" jsonschema:"Optional preferred starting folder for the native Open File dialog"`
	Title         string `json:"title,omitempty" jsonschema:"Optional dialog window prompt"`
}

// PlaytestFsPickFileOutput returns the chosen file path (and staged workspace URL for image/video) or cancelled=true.
type PlaytestFsPickFileOutput struct {
	Cancelled  bool   `json:"cancelled"`
	Path       string `json:"path,omitempty"`
	SourcePath string `json:"sourcePath,omitempty"`
	Dir        string `json:"dir,omitempty"`
	Filename   string `json:"filename,omitempty"`
	URL        string `json:"url,omitempty"`
	StartDir   string `json:"startDir,omitempty"`
}

// PlaytestFsSaveFileInput opens a native OS Save File dialog rooted at the shared project or export folder.
type PlaytestFsSaveFileInput struct {
	Kind          string `json:"kind" jsonschema:"Save dialog kind: project, aseprite, gif, or png"`
	Workspace     string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	CharacterName string `json:"characterName,omitempty" jsonschema:"Character slug used for default folder and filename"`
	DefaultDir    string `json:"defaultDir,omitempty" jsonschema:"Optional preferred starting folder for the native Save File dialog"`
	DefaultName   string `json:"defaultName,omitempty" jsonschema:"Optional default file name"`
	Title         string `json:"title,omitempty" jsonschema:"Optional dialog window prompt"`
}

// PlaytestFsSaveFileOutput returns the target save path chosen in the native Save File dialog or cancelled=true.
type PlaytestFsSaveFileOutput struct {
	Cancelled bool   `json:"cancelled"`
	Path      string `json:"path,omitempty"`
	Dir       string `json:"dir,omitempty"`
	Filename  string `json:"filename,omitempty"`
	StartDir  string `json:"startDir,omitempty"`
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

func makePlaytestFsPickFileHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestFsPickFileInput, PlaytestFsPickFileOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestFsPickFileInput) (*mcp.CallToolResult, PlaytestFsPickFileOutput, error) {
		kind := strings.ToLower(strings.TrimSpace(in.Kind))
		if kind == "" {
			kind = "project"
		}
		ws, _ := resolveActiveWorkspaceDir(svc, in.Workspace)
		charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
		wsLastProj := svc.GetWorkspaceSpriteProject(ws)
		startDir := playtest.ResolveDialogStartDir(in.DefaultDir, wsLastProj, ws, charSlug, false)

		opts := playtest.OpenDialogOptions{
			Title:      strings.TrimSpace(in.Title),
			DefaultDir: startDir,
		}
		switch kind {
		case "project":
			if opts.Title == "" {
				opts.Title = "Open Sprite Project (.spriteproj.json)"
			}
			opts.Extensions = []string{"spriteproj.json"}
		case "image":
			if opts.Title == "" {
				opts.Title = "Import Character Reference Image"
			}
			opts.Extensions = []string{"png", "jpg", "jpeg", "webp"}
		case "video":
			if opts.Title == "" {
				opts.Title = "Open Action Video Reference"
			}
			opts.Extensions = []string{"mp4", "mov", "m4v", "webm"}
		default:
			return nil, PlaytestFsPickFileOutput{}, fmt.Errorf("unsupported file picker kind %q (supported: project, image, video)", in.Kind)
		}

		res, err := pickOpenFileFn(ctx, opts)
		if err != nil {
			return nil, PlaytestFsPickFileOutput{}, err
		}
		if res.Cancelled || strings.TrimSpace(res.Path) == "" {
			return nil, PlaytestFsPickFileOutput{
				Cancelled: true,
				StartDir:  startDir,
			}, nil
		}

		safePath, err := pathjail.ValidatePath(res.Path, "")
		if err != nil {
			return nil, PlaytestFsPickFileOutput{}, fmt.Errorf("selected path %q: %w", res.Path, err)
		}
		if !existingFilePath(safePath) {
			return nil, PlaytestFsPickFileOutput{}, fmt.Errorf("selected file does not exist: %s", safePath)
		}

		out := PlaytestFsPickFileOutput{
			Cancelled:  false,
			Path:       safePath,
			SourcePath: safePath,
			Dir:        filepath.Dir(safePath),
			Filename:   filepath.Base(safePath),
			StartDir:   startDir,
		}

		if kind == "image" || kind == "video" {
			if ws == "" {
				return nil, PlaytestFsPickFileOutput{}, fmt.Errorf("select a Go project workspace before importing %s files", kind)
			}
			ext := strings.ToLower(filepath.Ext(safePath))
			var destPath string
			if kind == "image" {
				switch ext {
				case ".png", ".jpg", ".jpeg", ".webp":
				default:
					return nil, PlaytestFsPickFileOutput{}, fmt.Errorf("unsupported image extension %q (supported: .png, .jpg, .jpeg, .webp)", ext)
				}
				destPath = filepath.Join(ws, "assets", "raw", charSlug, "source_reference"+ext)
			} else {
				switch ext {
				case ".mp4", ".mov", ".m4v", ".webm":
				default:
					return nil, PlaytestFsPickFileOutput{}, fmt.Errorf("unsupported video extension %q (supported: .mp4, .mov, .m4v, .webm)", ext)
				}
				actionSlug := playtest.SanitizeCharacterSlug(in.Action, "idle")
				destPath = filepath.Join(ws, "assets", "raw", charSlug, actionSlug+"_video"+ext)
			}
			safeDest, err := pathjail.ValidatePath(destPath, ws)
			if err != nil {
				return nil, PlaytestFsPickFileOutput{}, err
			}
			if err := copyFileAtomic(safePath, safeDest); err != nil {
				return nil, PlaytestFsPickFileOutput{}, err
			}
			out.Path = safeDest
			out.URL = svc.SpriteImageURL(safeDest)
		}

		return nil, out, nil
	}
}

func makePlaytestFsSaveFileHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestFsSaveFileInput, PlaytestFsSaveFileOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestFsSaveFileInput) (*mcp.CallToolResult, PlaytestFsSaveFileOutput, error) {
		kind := strings.ToLower(strings.TrimSpace(in.Kind))
		if kind == "" {
			kind = "project"
		}
		ws, _ := resolveActiveWorkspaceDir(svc, in.Workspace)
		charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
		wsLastProj := svc.GetWorkspaceSpriteProject(ws)

		var startDir string
		opts := playtest.SaveDialogOptions{
			Title:       strings.TrimSpace(in.Title),
			DefaultName: strings.TrimSpace(in.DefaultName),
		}

		switch kind {
		case "project":
			startDir = playtest.ResolveDialogStartDir(in.DefaultDir, wsLastProj, ws, charSlug, true)
			if opts.Title == "" {
				opts.Title = "Save Sprite Project"
			}
			if opts.DefaultName == "" {
				opts.DefaultName = charSlug + ".spriteproj.json"
			}
			opts.Extensions = []string{"spriteproj.json"}
		case "aseprite":
			startDir = playtest.ResolveExportStartDir(in.DefaultDir, ws, true)
			if opts.Title == "" {
				opts.Title = "Export Aseprite Sprite"
			}
			if opts.DefaultName == "" {
				opts.DefaultName = charSlug + ".aseprite"
			}
			opts.Extensions = []string{"aseprite"}
		case "gif":
			startDir = playtest.ResolveExportStartDir(in.DefaultDir, ws, true)
			if opts.Title == "" {
				opts.Title = "Export Animated GIF"
			}
			if opts.DefaultName == "" {
				opts.DefaultName = charSlug + ".gif"
			}
			opts.Extensions = []string{"gif"}
		case "png":
			startDir = playtest.ResolveExportStartDir(in.DefaultDir, ws, true)
			if opts.Title == "" {
				opts.Title = "Export Sprite Sheet PNG + JSON"
			}
			if opts.DefaultName == "" {
				opts.DefaultName = charSlug + ".png"
			}
			opts.Extensions = []string{"png"}
		default:
			return nil, PlaytestFsSaveFileOutput{}, fmt.Errorf("unsupported save dialog kind %q (supported: project, aseprite, gif, png)", in.Kind)
		}
		opts.DefaultDir = startDir

		res, err := pickSaveFileFn(ctx, opts)
		if err != nil {
			return nil, PlaytestFsSaveFileOutput{}, err
		}
		if res.Cancelled || strings.TrimSpace(res.Path) == "" {
			return nil, PlaytestFsSaveFileOutput{
				Cancelled: true,
				StartDir:  startDir,
			}, nil
		}

		chosen := strings.TrimSpace(res.Path)
		lower := strings.ToLower(chosen)
		switch kind {
		case "project":
			if !strings.HasSuffix(lower, ".json") {
				chosen += ".spriteproj.json"
			}
		case "aseprite":
			if !strings.HasSuffix(lower, ".aseprite") {
				chosen += ".aseprite"
			}
		case "gif":
			if !strings.HasSuffix(lower, ".gif") {
				chosen += ".gif"
			}
		case "png":
			if !strings.HasSuffix(lower, ".png") {
				chosen += ".png"
			}
		}

		safePath, err := pathjail.ValidatePath(chosen, "")
		if err != nil {
			return nil, PlaytestFsSaveFileOutput{}, fmt.Errorf("save path %q: %w", chosen, err)
		}

		return nil, PlaytestFsSaveFileOutput{
			Cancelled: false,
			Path:      safePath,
			Dir:       filepath.Dir(safePath),
			Filename:  filepath.Base(safePath),
			StartDir:  startDir,
		}, nil
	}
}
