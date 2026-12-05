package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeDir creates a directory and every file named inside it.
func writeDir(t *testing.T, home, dir string, files ...string) string {
	t.Helper()
	path := filepath.Join(home, filepath.FromSlash(dir))
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("create %s: %v", dir, err)
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(path, file), []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s in %s: %v", file, dir, err)
		}
	}
	return path
}

func existsIn(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	return err == nil
}

// TestServeOnceRemovesADeclaredSkillDirectory: the whole path, from the config file through the
// pass to the filesystem, deletes a directory that holds a SKILL.md and leaves one that does not.
func TestServeOnceRemovesADeclaredSkillDirectory(t *testing.T) {
	home := newHome(t)
	writeConfig(t, home, "remove:\n  patterns:\n    - \"~/skills/gone\"\n    - \"~/skills/kept\"\n")
	gone := writeDir(t, home, "skills/gone", "SKILL.md", "notes.md")
	kept := writeDir(t, home, "skills/kept", "notes.md")

	stdout, stderr, code := runCLI(t, "serve", "--once")

	if code != 0 {
		t.Fatalf("exit code = %d, want 0: %s", code, stderr)
	}
	if existsIn(t, gone) {
		t.Error("the declared directory is still there, want it deleted")
	}
	if !existsIn(t, filepath.Join(kept, "notes.md")) {
		t.Error("the directory without a SKILL.md was deleted, want it left in place")
	}
	if !strings.Contains(stdout, "action=removed result=ok") {
		t.Errorf("stdout does not report the removal:\n%s", stdout)
	}
	if !strings.Contains(stdout, "action=removed result=skipped") {
		t.Errorf("stdout does not report the skipped directory:\n%s", stdout)
	}
	if got := summaryOf(t, stdout); !strings.Contains(got, "removed=1") {
		t.Errorf("summary = %q, want removed=1", got)
	}
}

// TestServeOnceDryRunKeepsADeclaredDirectory: --dry-run promises to write nothing, and a
// deletion is a write.
func TestServeOnceDryRunKeepsADeclaredDirectory(t *testing.T) {
	home := newHome(t)
	writeConfig(t, home, "remove:\n  patterns:\n    - \"~/skills/gone\"\n")
	gone := writeDir(t, home, "skills/gone", "SKILL.md")

	stdout, stderr, code := runCLI(t, "serve", "--once", "--dry-run")

	if code != 0 {
		t.Fatalf("exit code = %d, want 0: %s", code, stderr)
	}
	if !existsIn(t, gone) {
		t.Error("the directory is gone after a dry run")
	}
	if !strings.Contains(stdout, "action=removed result=would-remove") {
		t.Errorf("stdout does not report the planned removal:\n%s", stdout)
	}
	if got := summaryOf(t, stdout); !strings.Contains(got, "removed=0") {
		t.Errorf("summary = %q, want removed=0", got)
	}
}

// TestConfigShowReportsBothLists: show prints the two blocks, and each carries its own source.
func TestConfigShowReportsBothLists(t *testing.T) {
	home := newHome(t)
	writeConfig(t, home, "deactivate:\n  patterns:\n    - \"~/skills/*/SKILL.md\"\n"+
		"remove:\n  patterns:\n    - \"~/skills/gone\"\n")

	stdout, stderr, code := runCLI(t, "config", "show")

	if code != 0 {
		t.Fatalf("exit code = %d, want 0: %s", code, stderr)
	}
	for _, want := range []string{
		"deactivate        ~/skills/*/SKILL.md",
		"remove            ~/skills/gone",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("config show does not print %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "deactivate        ~/skills/*/SKILL.md (default)") {
		t.Error("config show marked a value from the file as a default")
	}
}

// TestConfigValidateReportsARemovalDirectory: validate counts the removal list and never deletes.
func TestConfigValidateReportsARemovalDirectory(t *testing.T) {
	home := newHome(t)
	writeConfig(t, home, "remove:\n  patterns:\n    - \"~/skills/gone\"\n    - \"~/skills/absent\"\n")
	// "absent" is the state the entry asks for, so a missing directory is not a finding.
	gone := writeDir(t, home, "skills/gone", "SKILL.md")

	_, stderr, code := runCLI(t, "config", "validate")

	if code != 0 {
		t.Fatalf("exit code = %d, want 0: %s", code, stderr)
	}
	if !existsIn(t, gone) {
		t.Error("validate deleted a directory, want it to read only")
	}
	for _, want := range []string{
		"remove       2 patterns, 1 directory",
		"ok           remove patterns yield directories",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("validate output does not contain %q:\n%s", want, stderr)
		}
	}
}

// TestConfigValidateWarnsOnARemovalFile: a removal entry that names a file is a warning, so the
// user moves it to the other block instead of losing the entry silently.
func TestConfigValidateWarnsOnARemovalFile(t *testing.T) {
	home := newHome(t)
	writeConfig(t, home, "remove:\n  patterns:\n    - \"~/skills/one/SKILL.md\"\n")
	writeDir(t, home, "skills/one", "SKILL.md")

	_, stderr, code := runCLI(t, "config", "validate")

	if code != 0 {
		t.Fatalf("exit code = %d, want 0: %s", code, stderr)
	}
	if !strings.Contains(stderr, "is not a directory") {
		t.Errorf("validate does not warn about the file entry:\n%s", stderr)
	}
}

// TestServeRefusesAWildcardRemoval: the check is at load time, so a daemon never starts on a
// removal list that could delete more than the user read.
func TestServeRefusesAWildcardRemoval(t *testing.T) {
	home := newHome(t)
	writeConfig(t, home, "remove:\n  patterns:\n    - \"~/skills/*\"\n")
	writeDir(t, home, "skills/one", "SKILL.md")

	stdout, stderr, code := runCLI(t, "serve", "--once")

	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty: the refusal belongs on stderr", stdout)
	}
	if !strings.Contains(stderr, "wildcard") {
		t.Errorf("stderr = %q, want it to name the wildcard", stderr)
	}
	if !existsIn(t, filepath.Join(home, "skills", "one", "SKILL.md")) {
		t.Error("a directory was deleted by a refused run")
	}
}
