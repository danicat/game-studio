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

// Package pathjail is a thin workspace-confinement facade backed by
// github.com/danicat/mcp-app-kit/pathguard with opt-in root confinement via
// AGY_GAME_STUDIO_ALLOWED_ROOTS.
package pathjail

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/danicat/mcp-app-kit/pathguard"
)

var (
	defaultGuardOnce sync.Once
	cachedGuard      *pathguard.Guard
	cachedGuardErr   error
)

func defaultGuard() (*pathguard.Guard, error) {
	defaultGuardOnce.Do(func() {
		cachedGuard, cachedGuardErr = pathguard.New(pathguard.Config{})
	})
	return cachedGuard, cachedGuardErr
}

// EnvAllowedRoots is an optional path-list environment variable (colon-separated on Unix,
// semicolon-separated on Windows) that enables opt-in root directory confinement.
const EnvAllowedRoots = "AGY_GAME_STUDIO_ALLOWED_ROOTS"

// NormalizePath converts a local path, ~/path, or file:// URI into a cleaned absolute filesystem path.
// Relative paths are resolved against baseDir when non-empty, otherwise against the current working directory.
func NormalizePath(input, baseDir string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", fmt.Errorf("missing or empty path")
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", fmt.Errorf("invalid path: null byte detected")
	}

	if strings.HasPrefix(trimmed, "file://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Scheme != "file" {
			return "", fmt.Errorf("invalid file:// URI %q", trimmed)
		}
		if parsed.Host != "" && parsed.Host != "localhost" {
			return "", fmt.Errorf("invalid file:// URI %q: unsupported host %q", trimmed, parsed.Host)
		}
		p, err := url.PathUnescape(parsed.Path)
		if err != nil {
			return "", fmt.Errorf("invalid file:// URI %q: %w", trimmed, err)
		}
		if p == "" {
			return "", fmt.Errorf("invalid file:// URI %q: empty path", trimmed)
		}
		if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' &&
			((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
			p = p[1:]
		}
		return filepath.Clean(filepath.FromSlash(p)), nil
	}

	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, "~\\") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		if trimmed == "~" {
			return filepath.Clean(home), nil
		}
		trimmed = filepath.Join(home, trimmed[2:])
	}

	if !filepath.IsAbs(trimmed) && strings.TrimSpace(baseDir) != "" {
		baseAbs, err := filepath.Abs(strings.TrimSpace(baseDir))
		if err != nil {
			return "", fmt.Errorf("resolve base directory %q: %w", baseDir, err)
		}
		return filepath.Clean(filepath.Join(baseAbs, trimmed)), nil
	}

	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve absolute path %q: %w", trimmed, err)
	}
	return filepath.Clean(abs), nil
}

func isBlockedRootOrHome(candidate string) bool {
	cleaned := filepath.Clean(strings.TrimSpace(candidate))
	if cleaned == "" || filepath.Dir(cleaned) == cleaned {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		cleanHome := filepath.Clean(home)
		if cleaned == cleanHome {
			return true
		}
		if realHome, err := filepath.EvalSymlinks(cleanHome); err == nil && cleaned == filepath.Clean(realHome) {
			return true
		}
	}
	return false
}

// AllowedRoots returns the opt-in filesystem root allowlist when AGY_GAME_STUDIO_ALLOWED_ROOTS
// is set (automatically including ~/.gemini/antigravity/worktrees plus trusted extraRoots such
// as plugin dataDir). When AGY_GAME_STUDIO_ALLOWED_ROOTS is unset, nil is returned.
func AllowedRoots(extraRoots ...string) []string {
	envVal := strings.TrimSpace(os.Getenv(EnvAllowedRoots))
	if envVal == "" {
		return nil
	}

	var roots []string
	seen := make(map[string]struct{})
	addRoot := func(raw string) {
		norm, err := NormalizePath(raw, "")
		if err != nil || isBlockedRootOrHome(norm) {
			return
		}
		if _, exists := seen[norm]; !exists {
			seen[norm] = struct{}{}
			roots = append(roots, norm)
		}
	}

	for _, entry := range filepath.SplitList(envVal) {
		addRoot(entry)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		addRoot(filepath.Join(home, ".gemini", "antigravity", "worktrees"))
	}
	for _, extra := range extraRoots {
		addRoot(extra)
	}
	return roots
}

func deepestExistingDir(absPath string) string {
	cur := filepath.Clean(absPath)
	for {
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}

// ValidatePath normalizes rawPath (relative to baseDir when non-empty) and enforces
// pathguard denylists, symlink resolution, root/bare-$HOME blocking, and optional
// AGY_GAME_STUDIO_ALLOWED_ROOTS confinement.
func ValidatePath(rawPath, baseDir string, extraRoots ...string) (string, error) {
	norm, err := NormalizePath(rawPath, baseDir)
	if err != nil {
		return "", err
	}
	if isBlockedRootOrHome(norm) {
		return "", fmt.Errorf("access denied: path %q is a blocked system or credential path", norm)
	}

	roots := AllowedRoots(extraRoots...)
	if len(roots) > 0 {
		if err := pathguard.EnsureConfined(roots, norm); err != nil {
			return "", fmt.Errorf("access denied: path %q is outside allowed workspace directories: %w", norm, err)
		}
	}

	guard, err := defaultGuard()
	if err != nil {
		return "", fmt.Errorf("initialize pathguard: %w", err)
	}

	anc := deepestExistingDir(norm)
	var resolved string
	if anc == norm {
		resolved, err = guard.ResolveRoot(norm)
	} else {
		rel, relErr := filepath.Rel(anc, norm)
		if relErr != nil {
			return "", fmt.Errorf("resolve relative path %q: %w", norm, relErr)
		}
		resolved, err = guard.ResolveRead(anc, filepath.ToSlash(rel))
	}
	if err != nil {
		return "", fmt.Errorf("access denied: %w", err)
	}
	if isBlockedRootOrHome(resolved) {
		return "", fmt.Errorf("access denied: resolved path %q is a blocked system or credential path", resolved)
	}
	return norm, nil
}

// ValidateSubpath validates rawPath relative to baseDir and additionally enforces
// that the resolved path (including symlinks) does not escape baseDir.
func ValidateSubpath(baseDir, rawPath string, extraRoots ...string) (string, error) {
	normBase, err := ValidatePath(baseDir, "", extraRoots...)
	if err != nil {
		return "", err
	}
	normTarget, err := ValidatePath(rawPath, normBase, extraRoots...)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(normBase, normTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("access denied: path %q escapes base directory %q", rawPath, normBase)
	}
	if err := pathguard.EnsureConfined([]string{normBase}, normTarget); err != nil {
		return "", fmt.Errorf("access denied: path %q escapes base directory %q: %w", rawPath, normBase, err)
	}
	if info, statErr := os.Stat(normBase); statErr == nil && info.IsDir() && rel != "." {
		guard, gErr := defaultGuard()
		if gErr != nil {
			return "", fmt.Errorf("initialize pathguard: %w", gErr)
		}
		if _, rErr := guard.ResolveRead(normBase, filepath.ToSlash(rel)); rErr != nil {
			return "", fmt.Errorf("access denied: path %q escapes base directory %q: %w", rawPath, normBase, rErr)
		}
	}
	return normTarget, nil
}

// ValidateSubpathAny validates rawPath is strictly confined under at least one non-empty root in roots.
func ValidateSubpathAny(rawPath string, roots ...string) (string, error) {
	checkedAny := false
	for _, root := range roots {
		trimmedRoot := strings.TrimSpace(root)
		if trimmedRoot == "" {
			continue
		}
		checkedAny = true
		if safePath, err := ValidateSubpath(trimmedRoot, rawPath); err == nil {
			return safePath, nil
		}
	}
	if !checkedAny {
		return "", fmt.Errorf("at least one workspace or data root is required")
	}
	return "", fmt.Errorf("path %q is outside the active workspace", rawPath)
}

// SafeFilenamePrefix validates a filename prefix such as gifPrefix so it cannot
// perform directory traversal or write outside its target directory.
func SafeFilenamePrefix(prefix string) (string, error) {
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", fmt.Errorf("invalid filename prefix: null byte detected")
	}
	if strings.ContainsAny(trimmed, `/\`) || trimmed == "." || trimmed == ".." || strings.Contains(trimmed, "..") {
		return "", fmt.Errorf("access denied: invalid filename prefix %q (path separators and '..' are not allowed)", prefix)
	}
	return trimmed, nil
}
