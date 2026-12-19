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
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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

func canonicalPath(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" {
		return ""
	}
	if realP, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(realP)
	}
	return clean
}

func resolveGitDirPath(baseDir, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !filepath.IsAbs(trimmed) {
		trimmed = filepath.Join(baseDir, trimmed)
	}
	return canonicalPath(trimmed)
}

// InspectGitWorkspace inspects git repository, branch, and worktree topology for workspaceDir.
// Returns InGitRepo=false when workspaceDir is outside a git repository or git is unavailable.
func InspectGitWorkspace(ctx context.Context, workspaceDir string) GitWorkspaceMeta {
	ws := canonicalPath(workspaceDir)
	if ws == "" || !isExistingDir(ws) {
		return GitWorkspaceMeta{}
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return GitWorkspaceMeta{}
	}

	gitCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	revCmd := exec.CommandContext(gitCtx, gitBin, "-C", ws, "rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir", "--abbrev-ref", "HEAD")
	var revOut bytes.Buffer
	revCmd.Stdout = &revOut
	if err := revCmd.Run(); err != nil {
		return GitWorkspaceMeta{}
	}

	lines := strings.Split(strings.TrimSpace(revOut.String()), "\n")
	if len(lines) < 4 {
		return GitWorkspaceMeta{}
	}

	repoRoot := canonicalPath(lines[0])
	gitDir := resolveGitDirPath(ws, lines[1])
	commonDir := resolveGitDirPath(ws, lines[2])
	branch := strings.TrimSpace(lines[3])
	if branch == "HEAD" {
		// Detached HEAD: fetch short commit SHA for clear display.
		shaCmd := exec.CommandContext(gitCtx, gitBin, "-C", ws, "rev-parse", "--short", "HEAD")
		if out, shaErr := shaCmd.Output(); shaErr == nil && strings.TrimSpace(string(out)) != "" {
			branch = strings.TrimSpace(string(out))
		}
	}

	isWorktree := gitDir != "" && commonDir != "" && gitDir != commonDir

	relPath := ""
	if repoRoot != "" {
		if rel, relErr := filepath.Rel(repoRoot, ws); relErr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			relPath = filepath.ToSlash(rel)
		}
	}

	// Derive canonical repository name from the main checkout's common .git parent (falls back to repoRoot basename).
	repoName := filepath.Base(repoRoot)
	if commonDir != "" && filepath.Base(commonDir) == ".git" {
		if mainName := filepath.Base(filepath.Dir(commonDir)); mainName != "" && mainName != "." && mainName != string(filepath.Separator) {
			repoName = mainName
		}
	}

	return GitWorkspaceMeta{
		InGitRepo:    true,
		RepoRoot:     repoRoot,
		RepoName:     repoName,
		Branch:       branch,
		IsWorktree:   isWorktree,
		RelativePath: relPath,
	}
}
