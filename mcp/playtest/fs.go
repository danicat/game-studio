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

	"github.com/danicat/agy-game-studio/mcp/pathjail"
)

// WorkspaceInfo summarizes a resolved Go workspace, runnable packages, and git worktree context.
type WorkspaceInfo struct {
	Workspace string            `json:"workspace"`
	Pkg       string            `json:"pkg"`
	Packages  []string          `json:"packages"`
	HasGoMod  bool              `json:"hasGoMod"`
	Git       *GitWorkspaceMeta `json:"git,omitempty"`
}

// FsInfo exposes default quick-navigation directories for the MCP App UI.
type FsInfo struct {
	DefaultDir   string `json:"defaultDir"`
	WorkspaceDir string `json:"workspaceDir"`
	DownloadsDir string `json:"downloadsDir"`
	DesktopDir   string `json:"desktopDir"`
	HomeDir      string `json:"homeDir"`
}

// FsListDirectoryEntry describes one subdirectory inside FsList.
type FsListDirectoryEntry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Type     string `json:"type"`
	HasGoMod bool   `json:"hasGoMod"`
}

// FsList holds directory browsing entries and discovered Go packages.
type FsList struct {
	Dir         string                 `json:"dir"`
	ParentDir   *string                `json:"parentDir"`
	Directories []FsListDirectoryEntry `json:"directories"`
	HasGoMod    bool                   `json:"hasGoMod"`
	Packages    []string               `json:"packages"`
	DefaultPkg  string                 `json:"defaultPkg"`
}

// NormalizeWorkspacePath converts a local path or file:// URI into a cleaned absolute filesystem path.
func NormalizeWorkspacePath(input string) (string, error) {
	if strings.TrimSpace(input) == "" {
		return "", fmt.Errorf("missing or empty \"workspace\" directory path for Go WASM compilation")
	}
	return pathjail.NormalizePath(input, "")
}

func isWithinDir(candidate, root string) bool {
	return pathjail.IsWithinDir(candidate, root)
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
	realWorkspace, err := filepath.EvalSymlinks(resolvedWorkspace)
	if err != nil {
		return "", fmt.Errorf("resolve real workspace path %q: %w", resolvedWorkspace, err)
	}

	rawPkg := strings.TrimSpace(requestedPkg)
	if rawPkg != "" {
		if strings.ContainsRune(rawPkg, 0) {
			return "", fmt.Errorf("invalid package path: null byte detected")
		}
		if filepath.IsAbs(rawPkg) || strings.HasPrefix(rawPkg, "/") || strings.HasPrefix(rawPkg, "\\") {
			return "", fmt.Errorf("access denied: package path %q must be relative to workspace %q", rawPkg, resolvedWorkspace)
		}
		normalized := strings.ReplaceAll(rawPkg, "\\", "/")
		for _, seg := range strings.Split(normalized, "/") {
			if seg == ".." {
				return "", fmt.Errorf("access denied: path traversal \"..\" is not allowed in package path %q", rawPkg)
			}
		}

		candidateDir := filepath.Clean(filepath.Join(resolvedWorkspace, filepath.FromSlash(normalized)))
		if !isWithinDir(candidateDir, resolvedWorkspace) {
			return "", fmt.Errorf("access denied: package path %q resolves outside workspace %q", rawPkg, resolvedWorkspace)
		}
		cStat, err := os.Stat(candidateDir)
		if err != nil || !cStat.IsDir() {
			return "", fmt.Errorf("requested Go package directory %q not found inside workspace %q", rawPkg, resolvedWorkspace)
		}
		realCandidate, err := filepath.EvalSymlinks(candidateDir)
		if err != nil {
			return "", fmt.Errorf("resolve real package path %q: %w", rawPkg, err)
		}
		if !isWithinDir(realCandidate, realWorkspace) {
			return "", fmt.Errorf("access denied: package symlink %q escapes workspace %q", rawPkg, resolvedWorkspace)
		}

		if normalized == "." {
			return ".", nil
		}
		if strings.HasPrefix(normalized, "./") {
			return normalized, nil
		}
		return "./" + normalized, nil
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
// is not a blocked system/credential directory, and does not escape via symlinks.
func (s *Service) ValidateWorkspacePath(workspaceInput string) (string, error) {
	if strings.TrimSpace(workspaceInput) == "" {
		return "", fmt.Errorf("missing or empty \"workspace\" directory path for Go WASM compilation")
	}
	return pathjail.ValidatePath(workspaceInput, "", s.dataDir)
}

// ResolveWorkspace normalizes workspaceInput, enforces workspace path confinement,
// discovers its main package(s), and checks for go.mod.
func (s *Service) ResolveWorkspace(workspaceInput, requestedPkg string) (WorkspaceInfo, error) {
	resolvedPath, err := s.ValidateWorkspacePath(workspaceInput)
	if err != nil {
		return WorkspaceInfo{}, err
	}

	pkg := "."
	if discovered, err := DiscoverMainPackage(resolvedPath, requestedPkg); err == nil {
		pkg = discovered
	} else if strings.TrimSpace(requestedPkg) != "" {
		return WorkspaceInfo{}, err
	}

	packages := DiscoverRunnableGoPackages(resolvedPath)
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

func isBlockedSystemPath(candidate string) bool {
	return pathjail.IsBlockedSystemPath(candidate)
}

func (s *Service) allowedFsRoots() []string {
	return pathjail.AllowedRoots(s.dataDir)
}

func isWithinAnyRoot(candidate string, roots []string) bool {
	return pathjail.IsWithinAnyRoot(candidate, roots)
}

// GetFsInfo returns standard quick-navigation directories and the current workspace directory.
// Bare $HOME is never returned as DefaultDir so the project picker always starts inside an allowed root.
func (s *Service) GetFsInfo(workspace string) FsInfo {
	homeDir, _ := os.UserHomeDir()
	downloadsDir := ""
	desktopDir := ""
	if homeDir != "" {
		if d := filepath.Join(homeDir, "Downloads"); !isBlockedSystemPath(d) {
			downloadsDir = d
		}
		if d := filepath.Join(homeDir, "Desktop"); !isBlockedSystemPath(d) {
			desktopDir = d
		}
	}

	workspaceDir := ""
	if strings.TrimSpace(workspace) != "" {
		if norm, err := NormalizeWorkspacePath(workspace); err == nil && !isBlockedSystemPath(norm) {
			if st, err := os.Stat(norm); err == nil && st.IsDir() {
				workspaceDir = norm
			}
		}
	}

	defaultDir := workspaceDir
	if defaultDir == "" && homeDir != "" {
		for _, sub := range pathjail.SafeHomeSubdirs() {
			candidate := filepath.Join(homeDir, sub)
			if st, err := os.Stat(candidate); err == nil && st.IsDir() && !isBlockedSystemPath(candidate) {
				defaultDir = candidate
				break
			}
		}
	}
	if defaultDir == "" {
		if cwd, err := os.Getwd(); err == nil && !isBlockedSystemPath(cwd) {
			defaultDir = cwd
		} else {
			defaultDir = s.dataDir
		}
	}

	return FsInfo{
		DefaultDir:   defaultDir,
		WorkspaceDir: workspaceDir,
		DownloadsDir: downloadsDir,
		DesktopDir:   desktopDir,
		HomeDir:      "",
	}
}

// ListDir safely lists subdirectories inside allowed roots along with Go packages in dir.
func (s *Service) ListDir(rawDir string) (FsList, error) {
	if strings.TrimSpace(rawDir) == "" {
		rawDir = s.GetFsInfo("").DefaultDir
	}
	if strings.TrimSpace(rawDir) == "" {
		return FsList{}, fmt.Errorf("missing or empty directory path")
	}
	if strings.ContainsRune(rawDir, 0) {
		return FsList{}, fmt.Errorf("invalid directory path: null byte detected")
	}

	targetDir, err := NormalizeWorkspacePath(rawDir)
	if err != nil {
		return FsList{}, err
	}

	if isBlockedSystemPath(targetDir) {
		return FsList{}, fmt.Errorf("access denied: directory %q is a blocked system or credential path", targetDir)
	}

	roots := s.allowedFsRoots()
	if len(roots) > 0 && !isWithinAnyRoot(targetDir, roots) {
		return FsList{}, fmt.Errorf("access denied: directory %q is outside allowed project directories", targetDir)
	}

	if _, err := os.Stat(targetDir); err != nil {
		if os.IsNotExist(err) {
			return FsList{}, fmt.Errorf("directory not found: %q", targetDir)
		}
		return FsList{}, fmt.Errorf("stat directory %q: %w", targetDir, err)
	}

	realDir, err := filepath.EvalSymlinks(targetDir)
	if err != nil {
		return FsList{}, fmt.Errorf("resolve directory %q: %w", targetDir, err)
	}
	if isBlockedSystemPath(realDir) {
		return FsList{}, fmt.Errorf("access denied: resolved directory %q is a blocked system or credential path", realDir)
	}
	if len(roots) > 0 && !isWithinAnyRoot(realDir, roots) {
		return FsList{}, fmt.Errorf("access denied: resolved directory %q is outside allowed project directories", realDir)
	}

	dirStat, err := os.Stat(realDir)
	if err != nil || !dirStat.IsDir() {
		return FsList{}, fmt.Errorf("path is not a directory: %q", targetDir)
	}

	entries, err := os.ReadDir(realDir)
	if err != nil {
		return FsList{}, fmt.Errorf("read directory %q: %w", realDir, err)
	}

	directories := make([]FsListDirectoryEntry, 0)

	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		fullPath := filepath.Join(realDir, name)
		realEntryPath, err := filepath.EvalSymlinks(fullPath)
		if err != nil || isBlockedSystemPath(realEntryPath) || (len(roots) > 0 && !isWithinAnyRoot(realEntryPath, roots)) {
			continue
		}
		st, err := os.Stat(realEntryPath)
		if err != nil {
			continue
		}
		if st.IsDir() {
			_, modErr := os.Stat(filepath.Join(fullPath, "go.mod"))
			directories = append(directories, FsListDirectoryEntry{
				Name:     name,
				Path:     fullPath,
				Type:     "directory",
				HasGoMod: modErr == nil,
			})
		}
	}

	sort.Slice(directories, func(i, j int) bool {
		return directories[i].Name < directories[j].Name
	})

	packages := DiscoverRunnableGoPackages(realDir)
	hasGoMod := false
	if _, err := os.Stat(filepath.Join(realDir, "go.mod")); err == nil {
		hasGoMod = true
	} else if HasEnclosingGoMod(realDir) || len(packages) > 0 {
		hasGoMod = true
	}
	defaultPkg := "."
	if len(packages) > 0 {
		defaultPkg = packages[0]
	} else {
		packages = []string{"."}
	}

	var parentDir *string
	parentCandidate := filepath.Dir(realDir)
	if parentCandidate != realDir && !isBlockedSystemPath(parentCandidate) && (len(roots) == 0 || isWithinAnyRoot(parentCandidate, roots)) {
		parentDir = &parentCandidate
	}

	return FsList{
		Dir:         realDir,
		ParentDir:   parentDir,
		Directories: directories,
		HasGoMod:    hasGoMod,
		Packages:    packages,
		DefaultPkg:  defaultPkg,
	}, nil
}
