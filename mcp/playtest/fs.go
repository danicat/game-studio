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
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/mcp-app-kit/mcpui"
	"github.com/danicat/mcp-app-kit/pathguard"
	"github.com/danicat/mcp-app-kit/worktree"
)

// GitWorkspaceMeta describes git repository and worktree context for an active workspace directory.
type GitWorkspaceMeta struct {
	InGitRepo    bool   `json:"inGitRepo"`
	RepoRoot     string `json:"repoRoot,omitempty"`
	RepoName     string `json:"repoName,omitempty"`
	Branch       string `json:"branch,omitempty"`
	IsWorktree   bool   `json:"isWorktree"`
	RelativePath string `json:"relativePath,omitempty"`
}

// InspectGitWorkspace inspects git repository, branch, and worktree topology for workspaceDir
// using github.com/danicat/mcp-app-kit/worktree.Detect.
func InspectGitWorkspace(ctx context.Context, workspaceDir string) GitWorkspaceMeta {
	gitCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	info, err := worktree.Detect(gitCtx, workspaceDir)
	if err != nil {
		return GitWorkspaceMeta{}
	}
	inGitRepo := info.Kind == worktree.KindPrimary || info.Kind == worktree.KindLinked
	if !inGitRepo {
		return GitWorkspaceMeta{}
	}

	canonicalDir := filepath.Clean(strings.TrimSpace(workspaceDir))
	if resolved, evalErr := filepath.EvalSymlinks(canonicalDir); evalErr == nil {
		canonicalDir = filepath.Clean(resolved)
	}
	relPath := ""
	if info.Root != "" {
		if rel, relErr := filepath.Rel(info.Root, canonicalDir); relErr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			relPath = filepath.ToSlash(rel)
		}
	}

	return GitWorkspaceMeta{
		InGitRepo:    true,
		RepoRoot:     info.Root,
		RepoName:     info.RepoName,
		Branch:       info.Branch,
		IsWorktree:   info.Kind == worktree.KindLinked,
		RelativePath: relPath,
	}
}

// WorkspaceInfo summarizes a resolved Go workspace, runnable packages, and git worktree context.
type WorkspaceInfo struct {
	Workspace string            `json:"workspace"`
	Pkg       string            `json:"pkg"`
	Packages  []string          `json:"packages"`
	HasGoMod  bool              `json:"hasGoMod"`
	Git       *GitWorkspaceMeta `json:"git,omitempty"`
}

// NormalizeWorkspacePath converts a local path or file:// URI into a cleaned absolute filesystem path.
func NormalizeWorkspacePath(input string) (string, error) {
	if strings.TrimSpace(input) == "" {
		return "", fmt.Errorf("missing or empty \"workspace\" directory path for Go WASM compilation")
	}
	return pathjail.NormalizePath(input, "")
}

func hasNonTestGoFile(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			return true
		}
	}
	return false
}

func goFileDeclaresPackageMain(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	inBlockComment := false
	sc := bufio.NewScanner(f)
	for lines := 0; lines < 120 && sc.Scan(); lines++ {
		line := strings.TrimSpace(sc.Text())
		if inBlockComment {
			if idx := strings.Index(line, "*/"); idx >= 0 {
				line = strings.TrimSpace(line[idx+2:])
				inBlockComment = false
			} else {
				continue
			}
		}
		for strings.HasPrefix(line, "/*") {
			if idx := strings.Index(line, "*/"); idx >= 0 {
				line = strings.TrimSpace(line[idx+2:])
			} else {
				inBlockComment = true
				line = ""
				break
			}
		}
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "package ") {
			fields := strings.Fields(line)
			return len(fields) >= 2 && fields[1] == "main"
		}
		return false
	}
	return false
}

// hasMainPackage reports whether dir contains at least one non-test Go file declaring `package main`.
func hasMainPackage(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if goFileDeclaresPackageMain(filepath.Join(dir, name)) {
			return true
		}
	}
	return false
}

// DiscoverMainPackage validates requestedPkg (relative inside workspaceDir) or auto-discovers a buildable Go main package.
func DiscoverMainPackage(workspaceDir, requestedPkg string) (string, error) {
	resolvedWorkspace, err := NormalizeWorkspacePath(workspaceDir)
	if err != nil {
		return "", err
	}
	stat, err := os.Stat(resolvedWorkspace)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("workspace directory does not exist: %q", resolvedWorkspace)
		}
		return "", fmt.Errorf("stat workspace directory %q: %w", resolvedWorkspace, err)
	}
	if !stat.IsDir() {
		return "", fmt.Errorf("workspace path is not a directory: %q", resolvedWorkspace)
	}

	rawPkg := strings.TrimSpace(requestedPkg)
	if rawPkg != "" {
		if filepath.IsAbs(rawPkg) || strings.HasPrefix(rawPkg, "/") || strings.HasPrefix(rawPkg, "\\") {
			return "", fmt.Errorf("access denied: package path %q must be relative to workspace %q", rawPkg, resolvedWorkspace)
		}
		normalized := strings.ReplaceAll(rawPkg, "\\", "/")
		candidateDir, err := pathjail.ValidateSubpath(resolvedWorkspace, filepath.FromSlash(normalized))
		if err != nil {
			return "", err
		}
		cStat, err := os.Stat(candidateDir)
		if err != nil || !cStat.IsDir() {
			return "", fmt.Errorf("requested Go package directory %q not found inside workspace %q", rawPkg, resolvedWorkspace)
		}
		rel, err := filepath.Rel(resolvedWorkspace, candidateDir)
		if err != nil {
			return "", fmt.Errorf("resolve relative package path %q: %w", rawPkg, err)
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == "." {
			return ".", nil
		}
		return "./" + relSlash, nil
	}

	if hasMainPackage(resolvedWorkspace) {
		return ".", nil
	}

	discovered := DiscoverRunnableGoPackages(resolvedWorkspace)
	if len(discovered) > 0 {
		return discovered[0], nil
	}

	if hasNonTestGoFile(resolvedWorkspace) {
		return ".", nil
	}

	return "", fmt.Errorf("no buildable Go package found in workspace %q; expected a package main in workspace root (\".\") or under \"./cmd/<name>\" or \"./examples/<name>\"", resolvedWorkspace)
}

// DiscoverRunnableGoPackages returns relative runnable Go `package main` paths found under dirPath.
// Scans root (.), cmd/*, examples/*, and nested examples/*/cmd/* while skipping library roots.
func DiscoverRunnableGoPackages(dirPath string) []string {
	stat, err := os.Stat(dirPath)
	if err != nil || !stat.IsDir() {
		return nil
	}

	var packages []string
	seen := make(map[string]struct{})
	addPkg := func(rel string) {
		if _, ok := seen[rel]; ok {
			return
		}
		seen[rel] = struct{}{}
		packages = append(packages, rel)
	}

	if hasMainPackage(dirPath) {
		addPkg(".")
	}

	for _, parentFolder := range []string{"cmd", "examples"} {
		searchDir := filepath.Join(dirPath, parentFolder)
		sStat, err := os.Stat(searchDir)
		if err != nil || !sStat.IsDir() {
			continue
		}
		subEntries, err := os.ReadDir(searchDir)
		if err != nil {
			continue
		}
		var subNames []string
		for _, e := range subEntries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != "node_modules" && e.Name() != "vendor" {
				subNames = append(subNames, e.Name())
			}
		}
		sort.Strings(subNames)
		for _, subName := range subNames {
			subDir := filepath.Join(searchDir, subName)
			if hasMainPackage(subDir) {
				addPkg("./" + parentFolder + "/" + subName)
				continue
			}
			// Check nested cmd/* inside examples/<game>/cmd/*
			if parentFolder == "examples" {
				nestedCmd := filepath.Join(subDir, "cmd")
				if nestedEntries, nErr := os.ReadDir(nestedCmd); nErr == nil {
					var nestedNames []string
					for _, ne := range nestedEntries {
						if ne.IsDir() && !strings.HasPrefix(ne.Name(), ".") {
							nestedNames = append(nestedNames, ne.Name())
						}
					}
					sort.Strings(nestedNames)
					for _, nn := range nestedNames {
						if hasMainPackage(filepath.Join(nestedCmd, nn)) {
							addPkg("./examples/" + subName + "/cmd/" + nn)
						}
					}
				}
			}
		}
	}

	// Fallback if no explicit `package main` was found anywhere: include root if it has .go files.
	if len(packages) == 0 && hasNonTestGoFile(dirPath) {
		addPkg(".")
	}

	return packages
}

// HasEnclosingGoMod walks up to 6 levels checking whether startDir sits inside a Go module.
func HasEnclosingGoMod(startDir string) bool {
	current := filepath.Clean(startDir)
	for depth := 0; depth < 6; depth++ {
		if _, err := os.Stat(filepath.Join(current, "go.mod")); err == nil {
			return true
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return false
}

// ValidateWorkspacePath ensures workspaceInput resolves inside allowed roots,
// is not a blocked system/credential directory or ephemeral scratch directory,
// and does not escape via symlinks.
func (s *Service) ValidateWorkspacePath(workspaceInput string) (string, error) {
	if strings.TrimSpace(workspaceInput) == "" {
		return "", fmt.Errorf("missing or empty \"workspace\" directory path for Go WASM compilation")
	}
	resolved, err := pathjail.ValidatePath(workspaceInput, "", s.dataDir)
	if err != nil {
		return "", err
	}
	if err := mcpui.ValidateWorkspaceBinding(resolved, s.ScratchBaseDir()); err != nil {
		return "", err
	}
	return resolved, nil
}

// ValidateStandalonePreviewPath validates a local Go/Ebitengine game directory under $HOME
// for unbound read-only preview using pathguard.Guard.ResolveStandaloneRead.
func (s *Service) ValidateStandalonePreviewPath(workspaceInput string) (string, error) {
	raw := strings.TrimSpace(workspaceInput)
	if raw == "" {
		return "", fmt.Errorf("missing or empty \"workspace\" directory path for read-only preview")
	}
	if strings.HasPrefix(raw, "file://") {
		norm, err := pathjail.NormalizePath(raw, "")
		if err != nil {
			return "", err
		}
		raw = norm
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(homeDir) == "" {
		return "", fmt.Errorf("resolve user home directory: %w", err)
	}
	guard, err := pathguard.New(pathguard.Config{
		PluginRoot: os.Getenv("PLUGIN_ROOT"),
	})
	if err != nil {
		return "", fmt.Errorf("initialize pathguard: %w", err)
	}
	resolved, err := guard.ResolveStandaloneRead(homeDir, raw)
	if err != nil {
		return "", fmt.Errorf("access denied: %w", err)
	}
	resolvedHome, err := guard.ResolveRoot(homeDir)
	if err == nil && resolved == resolvedHome {
		return "", fmt.Errorf("access denied: bare home directory %q is not a valid game workspace", resolved)
	}
	info, statErr := os.Stat(resolved)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return "", fmt.Errorf("workspace directory does not exist: %q", resolved)
		}
		return "", fmt.Errorf("stat workspace directory %q: %w", resolved, statErr)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace path is not a directory: %q", resolved)
	}
	if roots := pathjail.AllowedRoots(s.dataDir); len(roots) > 0 {
		if err := pathguard.EnsureConfined(roots, resolved); err != nil {
			return "", fmt.Errorf("access denied: path %q is outside allowed workspace directories: %w", resolved, err)
		}
	}
	if err := mcpui.ValidateWorkspaceBinding(resolved, s.ScratchBaseDir()); err != nil {
		return "", err
	}
	return resolved, nil
}

// ResolveWorkspace normalizes workspaceInput, enforces workspace path confinement,
// discovers its main package(s), and checks for go.mod.
func (s *Service) ResolveWorkspace(workspaceInput, requestedPkg string) (WorkspaceInfo, error) {
	resolvedPath, err := s.ValidateWorkspacePath(workspaceInput)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	return s.resolveWorkspaceInfo(resolvedPath, requestedPkg)
}

// ResolvePreviewWorkspace resolves a read-only preview Go workspace under $HOME without mutating it.
func (s *Service) ResolvePreviewWorkspace(workspaceInput, requestedPkg string) (WorkspaceInfo, error) {
	resolvedPath, err := s.ValidateStandalonePreviewPath(workspaceInput)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	return s.resolveWorkspaceInfo(resolvedPath, requestedPkg)
}

func (s *Service) resolveWorkspaceInfo(resolvedPath, requestedPkg string) (WorkspaceInfo, error) {

	packages := DiscoverRunnableGoPackages(resolvedPath)
	pkg := "."
	if strings.TrimSpace(requestedPkg) != "" {
		discovered, err := DiscoverMainPackage(resolvedPath, requestedPkg)
		if err != nil {
			return WorkspaceInfo{}, err
		}
		pkg = discovered
	} else if len(packages) > 0 {
		pkg = packages[0]
	}
	if len(packages) == 0 {
		packages = []string{pkg}
	}

	subPkgPath := resolvedPath
	if pkg != "" && pkg != "." {
		subPkgPath = filepath.Join(resolvedPath, filepath.FromSlash(pkg))
	}
	hasGoMod := false
	if _, err := os.Stat(filepath.Join(resolvedPath, "go.mod")); err == nil {
		hasGoMod = true
	} else if _, err := os.Stat(filepath.Join(subPkgPath, "go.mod")); err == nil {
		hasGoMod = true
	} else if HasEnclosingGoMod(subPkgPath) {
		hasGoMod = true
	}

	gitMeta := InspectGitWorkspace(context.Background(), resolvedPath)
	var gitPtr *GitWorkspaceMeta
	if gitMeta.InGitRepo {
		gitPtr = &gitMeta
	}

	return WorkspaceInfo{
		Workspace: resolvedPath,
		Pkg:       pkg,
		Packages:  packages,
		HasGoMod:  hasGoMod,
		Git:       gitPtr,
	}, nil
}
