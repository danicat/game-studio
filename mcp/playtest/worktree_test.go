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
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func runGitForTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestInspectGitWorkspaceDetectsMainAndLinkedWorktrees(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}

	base := t.TempDir()
	mainRepo := filepath.Join(base, "chibiten")
	subGame := filepath.Join(mainRepo, "examples", "chibitenshi")
	if err := os.MkdirAll(subGame, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainRepo, "go.mod"), []byte("module example.com/chibiten\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainRepo, "lib.go"), []byte("package chibiten\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subGame, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runGitForTest(t, mainRepo, "init", "-b", "main")
	runGitForTest(t, mainRepo, "add", ".")
	runGitForTest(t, mainRepo, "commit", "-m", "initial")

	wtDir := filepath.Join(base, ".worktrees", "feature-sega-cd")
	runGitForTest(t, mainRepo, "worktree", "add", "-b", "feature/sega-cd", wtDir)

	ctx := context.Background()

	// 1. Inspect sub-project inside main checkout.
	mainMeta := InspectGitWorkspace(ctx, subGame)
	if !mainMeta.InGitRepo || mainMeta.IsWorktree {
		t.Fatalf("expected main checkout (InGitRepo=true, IsWorktree=false), got %+v", mainMeta)
	}
	if mainMeta.Branch != "main" || mainMeta.RepoName != "chibiten" || mainMeta.RelativePath != "examples/chibitenshi" {
		t.Fatalf("unexpected main checkout metadata: %+v", mainMeta)
	}
	if len(mainMeta.Worktrees) != 2 {
		t.Fatalf("expected 2 worktrees, got %+v", mainMeta.Worktrees)
	}

	// 2. Inspect sub-project inside linked worktree.
	wtSubGame := filepath.Join(wtDir, "examples", "chibitenshi")
	wtMeta := InspectGitWorkspace(ctx, wtSubGame)
	if !wtMeta.InGitRepo || !wtMeta.IsWorktree {
		t.Fatalf("expected linked worktree (InGitRepo=true, IsWorktree=true), got %+v", wtMeta)
	}
	if wtMeta.Branch != "feature/sega-cd" || wtMeta.RepoName != "chibiten" || wtMeta.RelativePath != "examples/chibitenshi" {
		t.Fatalf("unexpected worktree metadata: %+v", wtMeta)
	}
	if wtMeta.CommonDir != mainMeta.CommonDir {
		t.Fatalf("expected shared git common dir, got main=%q wt=%q", mainMeta.CommonDir, wtMeta.CommonDir)
	}

	// Verify sibling worktree TargetPath preserves relative sub-project path.
	wantMainTarget := canonicalPath(subGame)
	foundMain := false
	for _, entry := range wtMeta.Worktrees {
		if entry.IsMain {
			foundMain = true
			if entry.TargetPath != wantMainTarget {
				t.Fatalf("expected main worktree TargetPath %q, got %q", wantMainTarget, entry.TargetPath)
			}
		}
	}
	if !foundMain {
		t.Fatalf("expected main worktree entry in %+v", wtMeta.Worktrees)
	}

	// 3. Verify package main discovery skips library root (package chibiten) and discovers ./examples/chibitenshi!
	pkgs := DiscoverRunnableGoPackages(wtDir)
	if len(pkgs) != 1 || pkgs[0] != "./examples/chibitenshi" {
		t.Fatalf("expected runnable main package [./examples/chibitenshi], got %v", pkgs)
	}
	discovered, err := DiscoverMainPackage(wtDir, "")
	if err != nil || discovered != "./examples/chibitenshi" {
		t.Fatalf("expected DiscoverMainPackage to pick ./examples/chibitenshi over library root, got %q err=%v", discovered, err)
	}
}
