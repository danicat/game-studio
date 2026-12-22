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

package pathjail

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func isolatePathjailTestEnv(t *testing.T) string {
	t.Helper()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv(EnvAllowedRoots, "")
	return fakeHome
}

func TestValidatePathBlocksSystemAndSecrets(t *testing.T) {
	isolatePathjailTestEnv(t)
	tmp := t.TempDir()
	okFile := filepath.Join(tmp, "assets", "hero.png")
	got, err := ValidatePath(okFile, "")
	if err != nil {
		t.Fatalf("expected temp path to be allowed, got error: %v", err)
	}
	if got != filepath.Clean(okFile) {
		t.Fatalf("expected %q, got %q", okFile, got)
	}

	badPaths := []string{
		filepath.Join(tmp, ".ssh", "id_rsa"),
		filepath.Join(tmp, ".config", "gcloud", "application_default_credentials.json"),
		"foo\x00bar",
	}
	if runtime.GOOS == "windows" {
		badPaths = append(badPaths,
			`C:\Windows\System32\drivers\etc\hosts`,
			filepath.VolumeName(tmp)+`\`,
		)
	} else {
		badPaths = append(badPaths, "/etc/passwd", "/")
		if runtime.GOOS == "darwin" {
			badPaths = append(badPaths, "/private/etc/hosts")
		}
	}
	for _, bad := range badPaths {
		if _, err := ValidatePath(bad, ""); err == nil {
			t.Fatalf("expected blocked path %q to fail", bad)
		}
	}

	// Symlink escape to /etc
	link := filepath.Join(tmp, "escape")
	if err := os.Symlink("/etc", link); err == nil {
		if _, err := ValidatePath(filepath.Join(link, "hosts"), ""); err == nil {
			t.Fatalf("expected symlink escape to /etc to fail")
		}
	}
}

func TestValidateSubpathBlocksEscape(t *testing.T) {
	isolatePathjailTestEnv(t)
	tmp := t.TempDir()
	base := filepath.Join(tmp, "sprites")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateSubpath(base, "hero.png"); err != nil {
		t.Fatalf("expected relative subpath inside base to pass: %v", err)
	}
	if _, err := ValidateSubpath(base, "../secret.png"); err == nil {
		t.Fatalf("expected ../ escape to fail")
	}
}

func TestValidateSubpathAny(t *testing.T) {
	isolatePathjailTestEnv(t)
	tmp := t.TempDir()
	workspace := filepath.Join(tmp, "workspace")
	dataDir := filepath.Join(tmp, "plugin_data")
	sibling := filepath.Join(tmp, "sibling")
	for _, d := range []string{workspace, dataDir, sibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Missing roots returns explicit error.
	if _, err := ValidateSubpathAny("assets/hero.png", "", "   "); err == nil || !strings.Contains(err.Error(), "at least one workspace or data root is required") {
		t.Fatalf("expected missing roots error, got %v", err)
	}

	// 2. Relative and absolute paths inside workspace succeed.
	wsRel, err := ValidateSubpathAny("assets/hero.png", workspace, dataDir)
	if err != nil || wsRel != filepath.Join(workspace, "assets", "hero.png") {
		t.Fatalf("expected relative path inside workspace to pass, got path=%q err=%v", wsRel, err)
	}
	wsAbsTarget := filepath.Join(workspace, "sprites", "walk.png")
	wsAbs, err := ValidateSubpathAny(wsAbsTarget, workspace, dataDir)
	if err != nil || wsAbs != wsAbsTarget {
		t.Fatalf("expected absolute path inside workspace to pass, got path=%q err=%v", wsAbs, err)
	}

	// 3. Path inside dataDir succeeds even when workspace is listed first.
	dataTarget := filepath.Join(dataDir, "captures", "frame.png")
	dataGot, err := ValidateSubpathAny(dataTarget, workspace, dataDir)
	if err != nil || dataGot != dataTarget {
		t.Fatalf("expected path inside dataDir to pass, got path=%q err=%v", dataGot, err)
	}

	// 4. Escaping both roots via .. or sibling directory fails.
	for _, escape := range []string{
		"../sibling/secret.png",
		filepath.Join(sibling, "secret.png"),
	} {
		if _, err := ValidateSubpathAny(escape, workspace, dataDir); err == nil || !strings.Contains(err.Error(), "outside the active workspace") {
			t.Fatalf("expected escape path %q to fail with outside active workspace error, got %v", escape, err)
		}
	}

	// 5. Symlink escape inside workspace pointing to sibling directory fails.
	linkPath := filepath.Join(workspace, "escape_link")
	if err := os.Symlink(sibling, linkPath); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := ValidateSubpathAny(filepath.Join(linkPath, "secret.png"), workspace, dataDir); err == nil || !strings.Contains(err.Error(), "outside the active workspace") {
		t.Fatalf("expected symlink escape to fail, got %v", err)
	}
}

func TestSafeFilenamePrefix(t *testing.T) {
	if got, err := SafeFilenamePrefix("hero_anim"); err != nil || got != "hero_anim" {
		t.Fatalf("expected valid prefix, got %q, %v", got, err)
	}
	for _, bad := range []string{"../evil", "a/b", `a\b`, "..", "foo..bar", "x\x00y"} {
		if _, err := SafeFilenamePrefix(bad); err == nil {
			t.Fatalf("expected invalid prefix %q to fail", bad)
		}
	}
}

func TestEnvAllowedRootsOverride(t *testing.T) {
	allowed := t.TempDir()
	other := t.TempDir()
	t.Setenv(EnvAllowedRoots, allowed)

	if _, err := ValidatePath(filepath.Join(allowed, "sprite.png"), ""); err != nil {
		t.Fatalf("expected path inside %s to pass: %v", EnvAllowedRoots, err)
	}
	if _, err := ValidatePath(filepath.Join(other, "sprite.png"), ""); err == nil {
		t.Fatalf("expected path outside %s to be rejected", EnvAllowedRoots)
	}
}

func TestEnvAllowedRootsAutoIncludesAntigravityWorktrees(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	allowed := filepath.Join(fakeHome, "allowed_projects")
	worktreeDir := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "game-studio", "feat-branch")
	other := filepath.Join(fakeHome, "unrelated_dir")
	for _, d := range []string{allowed, worktreeDir, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(EnvAllowedRoots, allowed)

	if _, err := ValidatePath(filepath.Join(allowed, "hero.png"), ""); err != nil {
		t.Fatalf("expected configured allowed root path to pass: %v", err)
	}
	if _, err := ValidatePath(filepath.Join(worktreeDir, "assets", "hero.png"), ""); err != nil {
		t.Fatalf("expected ~/.gemini/antigravity/worktrees path to pass when %s is set: %v", EnvAllowedRoots, err)
	}
	if _, err := ValidatePath(filepath.Join(other, "hero.png"), ""); err == nil {
		t.Fatalf("expected unrelated path outside %s and worktrees to fail", EnvAllowedRoots)
	}
}

func TestValidatePathAllowsWorktreesAndArbitraryProjectDirs(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv(EnvAllowedRoots, "")

	worktreeDir := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "chibiten", "add_sega_cd_support")
	customDir := filepath.Join(fakeHome, "custom_games", "retro_shooter")
	for _, dir := range []string{worktreeDir, customDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, "assets", "laser.wav")
		got, err := ValidatePath(target, "")
		if err != nil {
			t.Fatalf("expected path %q to be allowed without hardcoded allowlist, got error: %v", target, err)
		}
		if got != filepath.Clean(target) {
			t.Fatalf("expected %q, got %q", target, got)
		}
	}
}

func TestValidatePathNonExistentNestedUnderHome(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv(EnvAllowedRoots, "")

	// (a) Not-yet-existing nested output path directly under $HOME must be allowed
	// even though deepestExistingDir walks up to bare $HOME.
	newOutput := filepath.Join(fakeHome, "brand-new-game", "assets", "hero.png")
	got, err := ValidatePath(newOutput, "")
	if err != nil {
		t.Fatalf("expected not-yet-existing nested path directly under $HOME to be allowed, got error: %v", err)
	}
	if got != filepath.Clean(newOutput) {
		t.Fatalf("expected %q, got %q", newOutput, got)
	}

	// Relative output path resolved against a not-yet-existing project dir under $HOME must also pass.
	relGot, err := ValidateSubpath(filepath.Join(fakeHome, "brand-new-game"), "assets/hero.png")
	if err != nil || relGot != filepath.Clean(newOutput) {
		t.Fatalf("expected ValidateSubpath under not-yet-existing project dir to pass, got path=%q err=%v", relGot, err)
	}

	// Also allowed when AGY_GAME_STUDIO_ALLOWED_ROOTS explicitly confines to the not-yet-existing project dir.
	t.Setenv(EnvAllowedRoots, filepath.Join(fakeHome, "brand-new-game"))
	if _, err := ValidatePath(newOutput, ""); err != nil {
		t.Fatalf("expected nested path under allowed not-yet-existing root to pass: %v", err)
	}
	if _, err := ValidatePath(filepath.Join(fakeHome, "other-new-game", "assets", "hero.png"), ""); err == nil {
		t.Fatalf("expected nested path outside allowed root to be rejected")
	}
	t.Setenv(EnvAllowedRoots, "")

	// (b) Bare $HOME itself and sensitive subdirs under $HOME must remain rejected.
	for _, blocked := range []string{
		fakeHome,
		"~",
		filepath.Join(fakeHome, ".ssh", "id_rsa"),
		filepath.Join(fakeHome, ".aws", "credentials"),
		filepath.Join(fakeHome, ".gnupg", "secring.gpg"),
		filepath.Join(fakeHome, ".config", "gcloud", "credentials.db"),
		filepath.Join(fakeHome, "brand-new-game", "..", ".ssh", "id_rsa"),
	} {
		if _, err := ValidatePath(blocked, ""); err == nil {
			t.Fatalf("expected %q to be rejected, but ValidatePath succeeded", blocked)
		}
	}

	// (c) Symlink escapes directly under $HOME (pointing to bare $HOME or /etc) must remain rejected.
	homeLink := filepath.Join(fakeHome, "self_home")
	if err := os.Symlink(fakeHome, homeLink); err == nil {
		if _, err := ValidatePath(homeLink, ""); err == nil {
			t.Fatalf("expected symlink resolving to bare $HOME to be rejected")
		}
	}
	etcLink := filepath.Join(fakeHome, "etc_escape")
	if err := os.Symlink("/etc", etcLink); err == nil {
		if _, err := ValidatePath(filepath.Join(etcLink, "passwd"), ""); err == nil {
			t.Fatalf("expected symlink escape to /etc under $HOME to be rejected")
		}
	}
	danglingEtc := filepath.Join(fakeHome, "dangling_etc")
	if err := os.Symlink("/etc/nonexistent-subdir", danglingEtc); err == nil {
		if _, err := ValidatePath(filepath.Join(danglingEtc, "hero.png"), ""); err == nil {
			t.Fatalf("expected dangling symlink escape to /etc under $HOME to be rejected")
		}
	}
}
