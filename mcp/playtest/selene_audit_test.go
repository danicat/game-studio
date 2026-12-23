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
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/danicat/game-studio/mcp/pathjail"
)

func TestMimeForFilenameAndCaptureSecurityBoundaries(t *testing.T) {
	for fn, want := range map[string]string{
		"shot.png":    "image/png",
		"clip.MP4":    "video/mp4",
		"anim.gif":    "image/gif",
		"a.jpg":       "image/jpeg",
		"b.jpeg":      "image/jpeg",
		"c.webp":      "image/webp",
		"unknown.bin": "application/octet-stream",
	} {
		if got := mimeForFilename(fn); got != want {
			t.Fatalf("mimeForFilename(%q) = %q, want %q", fn, got, want)
		}
	}

	svc, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// Invalid filenames and empty payloads fail fast.
	for _, badName := range []string{"", "../evil.png", "sub/a.png", "script.sh", "bad name.png"} {
		if _, err := svc.SaveCaptureBytes(badName, "", []byte("data")); err == nil {
			t.Fatalf("expected SaveCaptureBytes(%q) to fail", badName)
		}
	}
	if _, err := svc.SaveCaptureBytes("shot.png", "", nil); err == nil {
		t.Fatal("expected empty capture payload to fail")
	}

	// Explicit MIME overrides filename inference; empty MIME infers from filename.
	out, err := svc.SaveCaptureBytes(" clip_01.mp4 ", "", []byte("mp4-bytes"))
	if err != nil {
		t.Fatalf("SaveCaptureBytes failed: %v", err)
	}
	if out.Filename != "clip_01.mp4" || out.MimeType != "video/mp4" || out.BytesWritten != 9 || !strings.HasPrefix(out.ResourceURI, "playtest://captures/"+out.CaptureID+"/clip_01.mp4") {
		t.Fatalf("unexpected SaveCaptureOutput: %+v", out)
	}
	outCustom, err := svc.SaveCaptureBytes("frame.png", "image/x-custom", []byte("png"))
	if err != nil || outCustom.MimeType != "image/x-custom" {
		t.Fatalf("expected custom mime preserved, got %+v err=%v", outCustom, err)
	}

	// ReadCapture succeeds for valid ID/filename and returns os.ErrNotExist for malformed/traversal inputs.
	raw, mime, err := svc.ReadCapture(out.CaptureID, out.Filename)
	if err != nil || !bytes.Equal(raw, []byte("mp4-bytes")) || mime != "video/mp4" {
		t.Fatalf("ReadCapture mismatch: data=%q mime=%q err=%v", string(raw), mime, err)
	}
	for _, tc := range [][2]string{
		{"not-hex", "clip_01.mp4"},
		{"../" + out.CaptureID, "clip_01.mp4"},
		{out.CaptureID, "../secret.png"},
		{strings.Repeat("a", 32), "missing.png"},
	} {
		if _, _, err := svc.ReadCapture(tc[0], tc[1]); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ReadCapture(%q, %q) expected os.ErrNotExist, got %v", tc[0], tc[1], err)
		}
	}
}

func TestPruneCaptureDirsKeepsNewestAndIgnoresNonCaptureEntries(t *testing.T) {
	root := t.TempDir()
	// Create 4 valid 32-hex capture dirs with distinct mtimes plus 1 stray file and 1 non-hex dir.
	ids := []string{
		"00000000000000000000000000000001",
		"00000000000000000000000000000002",
		"00000000000000000000000000000003",
		"00000000000000000000000000000004",
	}
	base := time.Now().Add(-10 * time.Minute)
	for i, id := range ids {
		p := filepath.Join(root, id)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		ts := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	strayDir := filepath.Join(root, "keep_me_not_hex")
	if err := os.MkdirAll(strayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	strayFile := filepath.Join(root, "readme.txt")
	if err := os.WriteFile(strayFile, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}

	pruneCaptureDirs(root, 2)

	// Oldest two capture dirs removed; newest two + non-capture entries preserved.
	for _, gone := range ids[:2] {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected old capture dir %s to be pruned", gone)
		}
	}
	for _, kept := range append(ids[2:], "keep_me_not_hex", "readme.txt") {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Fatalf("expected %s to remain after prune: %v", kept, err)
		}
	}
	// Calling prune with exact capture-dir count (while stray entries make len(entries) > keep) keeps both dirs.
	pruneCaptureDirs(root, 2)
	for _, kept := range ids[2:] {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Fatalf("expected %s to remain when len(dirs)==keep: %v", kept, err)
		}
	}
	// Calling prune with keep=0 removes remaining capture dirs while still leaving stray non-capture entries.
	pruneCaptureDirs(root, 0)
	for _, gone := range ids[2:] {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be pruned when keep=0", gone)
		}
	}
	for _, stray := range []string{"keep_me_not_hex", "readme.txt"} {
		if _, err := os.Stat(filepath.Join(root, stray)); err != nil {
			t.Fatalf("expected non-capture %s to survive keep=0 prune: %v", stray, err)
		}
	}
}

func TestWorkspaceDiscoveryAndValidationBoundaries(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv(pathjail.EnvAllowedRoots, "")

	if _, err := NormalizeWorkspacePath("   "); err == nil {
		t.Fatal("expected empty workspace path to fail")
	}

	// Block comments + line comments before `package main` vs `package lib`.
	ws := filepath.Join(fakeHome, "game_repo")
	cmdDir := filepath.Join(ws, "cmd", "arcade")
	exNested := filepath.Join(ws, "examples", "demo", "cmd", "runner")
	hiddenDir := filepath.Join(ws, "cmd", ".hidden")
	for _, d := range []string{cmdDir, exNested, hiddenDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/game\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "lib.go"), []byte("// library root\npackage game\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainSrc := "/* header\ncomment */\n/* inline */ package main\nfunc main() {}\n"
	if err := os.WriteFile(filepath.Join(cmdDir, "main.go"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exNested, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hiddenDir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pkgs := DiscoverRunnableGoPackages(ws)
	if len(pkgs) != 2 || pkgs[0] != "./cmd/arcade" || pkgs[1] != "./examples/demo/cmd/runner" {
		t.Fatalf("unexpected discovered packages: %v", pkgs)
	}
	if DiscoverRunnableGoPackages(filepath.Join(fakeHome, "does-not-exist")) != nil {
		t.Fatal("expected nil for missing dir")
	}

	// DiscoverMainPackage auto-discovers first runnable package and validates explicit requestedPkg.
	gotPkg, err := DiscoverMainPackage(ws, "")
	if err != nil || gotPkg != "./cmd/arcade" {
		t.Fatalf("DiscoverMainPackage auto = %q err=%v", gotPkg, err)
	}
	gotExplicit, err := DiscoverMainPackage(ws, "cmd/arcade")
	if err != nil || gotExplicit != "./cmd/arcade" {
		t.Fatalf("DiscoverMainPackage explicit = %q err=%v", gotExplicit, err)
	}
	gotDot, err := DiscoverMainPackage(ws, ".")
	if err != nil || gotDot != "." {
		t.Fatalf("DiscoverMainPackage '.' = %q err=%v", gotDot, err)
	}
	for _, badPkg := range []string{"/etc", "../outside", "cmd/missing"} {
		if _, err := DiscoverMainPackage(ws, badPkg); err == nil {
			t.Fatalf("expected DiscoverMainPackage(%q) to fail", badPkg)
		}
	}
	// File instead of directory fails.
	filePath := filepath.Join(ws, "lib.go")
	if _, err := DiscoverMainPackage(filePath, ""); err == nil {
		t.Fatal("expected file path workspace to fail")
	}
	// Empty directory with no Go files fails.
	emptyDir := filepath.Join(fakeHome, "empty_dir")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := DiscoverMainPackage(emptyDir, ""); err == nil {
		t.Fatal("expected empty dir to fail DiscoverMainPackage")
	}

	// HasEnclosingGoMod finds go.mod up parent chain and returns false outside.
	if !HasEnclosingGoMod(exNested) {
		t.Fatal("expected HasEnclosingGoMod to find enclosing go.mod")
	}
	if HasEnclosingGoMod(emptyDir) {
		t.Fatal("expected HasEnclosingGoMod false for dir without go.mod")
	}

	// Root package main, non-main Go file fallback, and test-only Go dir rejection.
	rootMainDir := filepath.Join(fakeHome, "root_main")
	libOnlyDir := filepath.Join(fakeHome, "lib_only")
	testOnlyDir := filepath.Join(fakeHome, "test_only")
	for _, d := range []string{rootMainDir, libOnlyDir, testOnlyDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(rootMainDir, "main.go"), []byte("package main\nfunc main(){}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(libOnlyDir, "helper.go"), []byte("package helper\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(testOnlyDir, "foo_test.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := DiscoverMainPackage(rootMainDir, ""); err != nil || got != "." {
		t.Fatalf("DiscoverMainPackage(rootMainDir) = %q err=%v, want '.'", got, err)
	}
	if got, err := DiscoverMainPackage(libOnlyDir, ""); err != nil || got != "." {
		t.Fatalf("DiscoverMainPackage(libOnlyDir) = %q err=%v, want '.'", got, err)
	}
	if _, err := DiscoverMainPackage(testOnlyDir, ""); err == nil {
		t.Fatal("expected test-only dir to fail DiscoverMainPackage")
	}
	if _, err := DiscoverMainPackage(filepath.Join(fakeHome, "nonexistent_ws"), ""); err == nil {
		t.Fatal("expected missing workspace to fail DiscoverMainPackage")
	}

	// InspectGitWorkspace returns empty meta for non-git dir and real metadata for an initialized git repo + subdir.
	if meta := InspectGitWorkspace(context.Background(), ws); meta.InGitRepo {
		t.Fatalf("expected InGitRepo=false for temp dir, got %+v", meta)
	}
	if gitBin, gErr := exec.LookPath("git"); gErr == nil && gitBin != "" {
		gitRepo := filepath.Join(fakeHome, "git_game")
		gitSub := filepath.Join(gitRepo, "cmd", "play")
		if err := os.MkdirAll(gitSub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitSub, "main.go"), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"init", "-b", "main"},
			{"config", "user.email", "test@example.com"},
			{"config", "user.name", "Test"},
			{"add", "."},
			{"commit", "-m", "init"},
		} {
			cmd := exec.Command(gitBin, args...)
			cmd.Dir = gitRepo
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
			}
		}
		rootMeta := InspectGitWorkspace(context.Background(), gitRepo)
		if !rootMeta.InGitRepo || rootMeta.IsWorktree || rootMeta.RepoName != "git_game" || rootMeta.RelativePath != "" || rootMeta.Branch == "" {
			t.Fatalf("unexpected root git meta: %+v", rootMeta)
		}
		subMeta := InspectGitWorkspace(context.Background(), gitSub)
		if !subMeta.InGitRepo || subMeta.RelativePath != "cmd/play" {
			t.Fatalf("unexpected subdir git meta: %+v", subMeta)
		}
	}

	// ValidateWorkspacePath & ValidateStandalonePreviewPath & ResolvePreviewWorkspace boundaries.
	svc, err := NewService(Config{DataDir: filepath.Join(fakeHome, "data")})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	if _, err := svc.ValidateWorkspacePath("   "); err == nil {
		t.Fatal("expected empty ValidateWorkspacePath to fail")
	}
	if _, err := svc.ValidateStandalonePreviewPath("   "); err == nil {
		t.Fatal("expected empty ValidateStandalonePreviewPath to fail")
	}
	if _, err := svc.ValidateStandalonePreviewPath(fakeHome); err == nil {
		t.Fatal("expected bare $HOME to be rejected by ValidateStandalonePreviewPath")
	}
	if _, err := svc.ValidateStandalonePreviewPath(filePath); err == nil {
		t.Fatal("expected non-dir file to be rejected by ValidateStandalonePreviewPath")
	}
	if _, err := svc.ValidateStandalonePreviewPath(filepath.Join(fakeHome, "nonexistent")); err == nil {
		t.Fatal("expected missing dir to be rejected by ValidateStandalonePreviewPath")
	}

	info, err := svc.ResolvePreviewWorkspace(ws, "")
	if err != nil || info.Pkg != "./cmd/arcade" || !info.HasGoMod || len(info.Packages) != 2 {
		t.Fatalf("unexpected ResolvePreviewWorkspace result: %+v err=%v", info, err)
	}
	infoExplicit, err := svc.ResolvePreviewWorkspace(ws, "examples/demo/cmd/runner")
	if err != nil || infoExplicit.Pkg != "./examples/demo/cmd/runner" || !infoExplicit.HasGoMod {
		t.Fatalf("unexpected explicit ResolvePreviewWorkspace result: %+v err=%v", infoExplicit, err)
	}
	if _, err := svc.ResolvePreviewWorkspace(ws, "cmd/does-not-exist"); err == nil {
		t.Fatal("expected bad requestedPkg to fail ResolvePreviewWorkspace")
	}
	// ResolveWorkspace with subpackage-only go.mod and no root go.mod.
	subModWS := filepath.Join(fakeHome, "submod_ws")
	subModPkg := filepath.Join(subModWS, "cmd", "game")
	if err := os.MkdirAll(subModPkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subModPkg, "go.mod"), []byte("module example.com/sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subModPkg, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	subInfo, err := svc.ResolveWorkspace(subModWS, "")
	if err != nil || !subInfo.HasGoMod || subInfo.Pkg != "./cmd/game" {
		t.Fatalf("expected subpackage go.mod detection, got %+v err=%v", subInfo, err)
	}
	if runtime.GOOS != "windows" {
		if _, err := svc.ValidateStandalonePreviewPath("file://" + ws); err != nil {
			t.Fatalf("expected file:// URI preview path under $HOME to pass: %v", err)
		}
		if _, err := svc.ValidateStandalonePreviewPath("file://evil.example" + ws); err == nil {
			t.Fatal("expected remote host file:// URI to fail ValidateStandalonePreviewPath")
		}
	}
}
