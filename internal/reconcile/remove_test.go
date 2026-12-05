package reconcile

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yantonov/skill-model-deactivator/internal/config"
)

// removeConfig names directories under the fixture home, so a pass never reaches a real path.
func removeConfig(dirs ...string) config.Config {
	remove := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		remove = append(remove, "~/"+filepath.ToSlash(dir))
	}
	return config.Config{Remove: remove}
}

// skillDir writes a directory holding a SKILL.md, which is the one shape a removal deletes.
func skillDir(t *testing.T, home, name string) string {
	t.Helper()
	dir := filepath.Join(home, filepath.FromSlash(name))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, GuardFileName), []byte("---\nname: x\n---\n"), 0o644); err != nil {
		t.Fatalf("write the SKILL.md in %s: %v", name, err)
	}
	return dir
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	return err == nil
}

func removalLine(t *testing.T, logger *recorder, result string) entry {
	t.Helper()
	for _, line := range logger.lines {
		if value, ok := line.field("result"); ok && value == result {
			return line
		}
	}
	t.Fatalf("no line with result=%q: %v", result, logger.lines)
	return entry{}
}

// A directory holding a SKILL.md is deleted with everything inside it, and the summary counts
// it. The file pass is not involved: the directory holds no frontmatter to plan.
func TestRemoveDeletesASkillDirectory(t *testing.T) {
	home := newHome(t)
	dir := skillDir(t, home, "skills/gone")
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write a second file: %v", err)
	}

	summary, plans, logger := runPass(t, removeConfig("skills/gone"), Options{})

	if exists(t, dir) {
		t.Error("the directory is still there, want it deleted with its contents")
	}
	if summary.Removed != 1 {
		t.Errorf("Summary.Removed = %d, want 1", summary.Removed)
	}
	if len(plans) != 0 {
		t.Errorf("plans = %v, want none: a removal plans nothing", plans)
	}
	line := removalLine(t, logger, "ok")
	if level := line.level; level != levelWarn {
		t.Errorf("removal level = %q, want %q: a deletion is reported above debug", level, levelWarn)
	}
	if got, want := line.msg, ""; got != want {
		t.Errorf("message = %q, want the fields to carry the fact", got)
	}
	if got, ok := line.field("path"); !ok || got != "~/skills/gone" {
		t.Errorf("path = %q, want ~/skills/gone", got)
	}
	if got, ok := logger.summaryLine(t).field("removed"); !ok || got != "1" {
		t.Errorf("removed = %q, want 1", got)
	}
}

// A directory without a SKILL.md is left alone: the guard is what stops a mistyped parent path
// from taking a whole tree with it.
func TestRemoveSkipsADirectoryWithoutASkillFile(t *testing.T) {
	home := newHome(t)
	dir := filepath.Join(home, "skills", "not-a-skill")
	if err := os.MkdirAll(filepath.Join(dir, "inner"), 0o755); err != nil {
		t.Fatalf("create the fixture: %v", err)
	}

	summary, _, logger := runPass(t, removeConfig("skills/not-a-skill"), Options{})

	if !exists(t, dir) {
		t.Fatal("the directory is gone, want it left in place")
	}
	if summary.Removed != 0 || summary.RemoveSkipped != 1 {
		t.Errorf("Summary = removed %d, skipped %d, want 0 and 1",
			summary.Removed, summary.RemoveSkipped)
	}
	line := removalLine(t, logger, "skipped")
	if !strings.Contains(line.msg, GuardFileName) {
		t.Errorf("message = %q, want it to name %s", line.msg, GuardFileName)
	}
	if level := line.level; level != levelWarn {
		t.Errorf("level = %q, want %q", level, levelWarn)
	}
}

// A dry run reports the removal and leaves the tree byte-identical.
func TestRemoveDryRunWritesNothing(t *testing.T) {
	home := newHome(t)
	dir := skillDir(t, home, "skills/gone")

	summary, _, logger := runPass(t, removeConfig("skills/gone"), Options{DryRun: true})

	if !exists(t, dir) {
		t.Error("the directory is gone after a dry run")
	}
	if summary.Removed != 0 {
		t.Errorf("Summary.Removed = %d, want 0 for a dry run", summary.Removed)
	}
	if got := removalLine(t, logger, "would-remove"); got.level != levelWarn {
		t.Errorf("would-remove level = %q, want %q", got.level, levelWarn)
	}
}

// A symlink to a skill directory is unlinked, and the tree it names stays: the config names the
// link, so the link is what goes.
func TestRemoveUnlinksASymlinkAndKeepsItsTarget(t *testing.T) {
	home := newHome(t)
	target := skillDir(t, home, "real/gone")
	link := filepath.Join(home, "skills", "gone")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatalf("create the link's directory: %v", err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("this platform cannot create the symlink the case needs: %v", err)
	}

	summary, _, _ := runPass(t, removeConfig("skills/gone"), Options{})

	if exists(t, link) {
		t.Error("the link is still there, want it unlinked")
	}
	if !exists(t, target) {
		t.Error("the link target is gone, want it kept: only the entry the config names goes")
	}
	if summary.Removed != 1 {
		t.Errorf("Summary.Removed = %d, want 1", summary.Removed)
	}
}

// A link that does not resolve to a SKILL.md is left alone, so a symlink into an unrelated tree
// is never taken for a skill directory.
func TestRemoveLeavesASymlinkWithoutASkillFile(t *testing.T) {
	home := newHome(t)
	target := filepath.Join(home, "real", "data")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatalf("create the target: %v", err)
	}
	link := filepath.Join(home, "skills", "data")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatalf("create the link's directory: %v", err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("this platform cannot create the symlink the case needs: %v", err)
	}

	summary, _, logger := runPass(t, removeConfig("skills/data"), Options{})

	if !exists(t, link) {
		t.Error("the link is gone, want it left in place")
	}
	if summary.RemoveSkipped != 1 {
		t.Errorf("Summary.RemoveSkipped = %d, want 1", summary.RemoveSkipped)
	}
	if line := removalLine(t, logger, "skipped"); !strings.Contains(line.msg, GuardFileName) {
		t.Errorf("message = %q, want it to name %s", line.msg, GuardFileName)
	}
}

// The guard refuses a directory that holds the config or the log. The paths are real ones, which
// is what a caller passes: displayPath abbreviates, and only the display does.
func TestRemoveRefusesAPathThatHoldsTheConfigOrTheLog(t *testing.T) {
	tests := []struct {
		name  string
		guard func(dir string) Options
	}{
		{"the config file", func(dir string) Options {
			return Options{ConfigPath: filepath.Join(dir, "settings.yaml")}
		}},
		{"the log file", func(dir string) Options {
			return Options{LogPath: filepath.Join(dir, "smd.log")}
		}},
		{"the state directory", func(dir string) Options {
			return Options{StateDir: filepath.Join(dir, "state")}
		}},
		{"a directory above the log", func(dir string) Options {
			return Options{LogPath: filepath.Join(dir, "deeper", "smd.log")}
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			home := newHome(t)
			dir := skillDir(t, home, "skills/gone")
			summary, _, logger := runPass(t, removeConfig("skills/gone"), test.guard(dir))

			if !exists(t, dir) {
				t.Fatal("the directory is gone, want the removal refused")
			}
			if summary.RemoveFailed != 1 {
				t.Errorf("Summary.RemoveFailed = %d, want 1", summary.RemoveFailed)
			}
			if got := logger.summaryLine(t); got.level == levelWarn {
				t.Errorf("the summary read as a clean pass: %v", got)
			}
			line := removalLine(t, logger, "refused")
			if level := line.level; level != levelError {
				t.Errorf("refused level = %q, want %q", level, levelError)
			}
			if !strings.Contains(line.msg, "refusing") {
				t.Errorf("message = %q, want it to start with the refusal", line.msg)
			}
		})
	}
}

func TestRemoveRefusesTheHomeDirectory(t *testing.T) {
	home := newHome(t)
	if _, ok := safeToRemove(home, Options{}); ok {
		t.Error("safeToRemove(home) = ok, want a refusal")
	}
	if _, ok := safeToRemove(filepath.VolumeName(home)+string(filepath.Separator), Options{}); ok {
		t.Error("safeToRemove(root) = ok, want a refusal")
	}
	if _, ok := safeToRemove(filepath.Join(home, "skills"), Options{}); !ok {
		t.Error("safeToRemove(~/skills) = refused, want it allowed")
	}
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if _, ok := safeToRemove(outside, Options{}); ok {
		t.Error("safeToRemove(a path outside home) = ok, want a refusal")
	}
}

// A directory that is already gone is not a failure: the config names it and the pass confirms
// nothing is there.
func TestRemoveOnAMissingDirectoryIsNotAFailure(t *testing.T) {
	newHome(t)

	summary, _, logger := runPass(t, removeConfig("skills/absent"), Options{})

	if summary.RemoveFailed != 0 || summary.Removed != 0 {
		t.Errorf("Summary = removed %d, failed %d, want 0 and 0",
			summary.Removed, summary.RemoveFailed)
	}
	// Nothing warns: a directory the entry already asks to be gone is the desired state.
	for _, line := range logger.lines {
		if line.level == levelWarn || line.level == levelError {
			t.Errorf("line %v reports a missing directory as a problem", line)
		}
	}
	if got := logger.summaryLine(t); got.level != levelInfo {
		t.Errorf("summary level = %q, want %q", got.level, levelInfo)
	}
}

// Removals run before the file pass, so a directory this pass deletes is never patched first.
func TestRemoveRunsBeforeTheFilePass(t *testing.T) {
	home := newHome(t)
	writeSkill(t, home, "skills/gone/SKILL.md", "---\nname: gone\n---\n")
	writeSkill(t, home, "skills/kept/SKILL.md", "---\nname: kept\n---\n")

	cfg := skillsConfig()
	cfg.Remove = []string{"~/skills/gone"}
	summary, plans, _ := runPass(t, cfg, Options{Write: Write})

	if summary.Removed != 1 {
		t.Errorf("Summary.Removed = %d, want 1", summary.Removed)
	}
	// The kept file is still patched, and the plan list names one file rather than two.
	if len(plans) != 1 || !strings.HasSuffix(plans[0].Path, filepath.Join("skills", "kept", GuardFileName)) {
		t.Errorf("plans = %v, want the kept file alone", plans)
	}
	if summary.Wrote != 1 {
		t.Errorf("Summary.Wrote = %d, want 1", summary.Wrote)
	}
}

// The removal pass reports a directory the config names that is a file instead.
func TestRemoveWarnsOnAFileEntry(t *testing.T) {
	home := newHome(t)
	writeSkill(t, home, "skills/one/SKILL.md", "---\nname: one\n---\n")

	summary, _, logger := runPass(t, removeConfig("skills/one/SKILL.md"), Options{})

	if summary.Removed != 0 {
		t.Errorf("Summary.Removed = %d, want 0", summary.Removed)
	}
	found := false
	for _, line := range logger.lines {
		if line.level == levelWarn && strings.Contains(line.msg, "not a directory") {
			found = true
		}
	}
	if !found {
		t.Errorf("no warning names the file entry: %v", logger.lines)
	}
}

// A trailing separator is how a reader writes "this is a directory", and it changes nothing.
func TestRemoveAcceptsATrailingSeparator(t *testing.T) {
	home := newHome(t)
	dir := skillDir(t, home, "skills/gone")

	cfg := config.Config{Remove: []string{"~/skills/gone/" + separatorForTest()}}
	summary, _, _ := runPass(t, cfg, Options{})

	if exists(t, dir) {
		t.Error("the directory is still there, want the trailing separator ignored")
	}
	if summary.Removed != 1 {
		t.Errorf("Summary.Removed = %d, want 1", summary.Removed)
	}
}

func separatorForTest() string {
	if runtime.GOOS == "windows" {
		return `\`
	}
	return "/"
}
