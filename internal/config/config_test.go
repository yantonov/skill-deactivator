package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newHome points os.UserHomeDir at a temp directory, so a test needs no hook in the package.
func newHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func writeFile(t *testing.T, home, content string) string {
	t.Helper()
	path := filepath.Join(home, FileName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write the config fixture: %v", err)
	}
	return path
}

func loadFile(t *testing.T, content string) Loaded {
	t.Helper()
	writeFile(t, newHome(t), content)
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	return loaded
}

func levelCount(findings []Finding, level Level) int {
	count := 0
	for _, finding := range findings {
		if finding.Level == level {
			count++
		}
	}
	return count
}

func firstMessage(findings []Finding, level Level) string {
	for _, finding := range findings {
		if finding.Level == level {
			return finding.Message
		}
	}
	return ""
}

func TestLoadReadsEveryFieldFromTheFile(t *testing.T) {
	loaded := loadFile(t, `{
		"deactivate": {"patterns": ["~/one/SKILL.md", "~/two/*/SKILL.md"]},
		"remove": {"patterns": ["~/old-one", "~/old-two/"]},
		"debounce": "1s",
		"rescan_interval": "5m"
	}`)

	if !loaded.Exists {
		t.Error("Exists = false, want true")
	}
	if loaded.Bytes == 0 {
		t.Error("Bytes = 0, want the file size")
	}
	if len(loaded.Findings) != 0 {
		t.Errorf("findings = %v, want none", loaded.Findings)
	}
	want := Config{
		Deactivate:     []string{"~/one/SKILL.md", "~/two/*/SKILL.md"},
		Remove:         []string{"~/old-one", "~/old-two/"},
		Debounce:       time.Second,
		RescanInterval: 5 * time.Minute,
	}
	if !equalPatterns(loaded.Config.Deactivate, want.Deactivate) {
		t.Errorf("Deactivate = %v, want %v", loaded.Config.Deactivate, want.Deactivate)
	}
	if !equalPatterns(loaded.Config.Remove, want.Remove) {
		t.Errorf("Remove = %v, want %v", loaded.Config.Remove, want.Remove)
	}
	if loaded.Config.Debounce != want.Debounce {
		t.Errorf("Debounce = %v, want %v", loaded.Config.Debounce, want.Debounce)
	}
	if loaded.Config.RescanInterval != want.RescanInterval {
		t.Errorf("RescanInterval = %v, want %v", loaded.Config.RescanInterval, want.RescanInterval)
	}
	for _, field := range knownKeys {
		if got := loaded.Source(field); got != SourceFile {
			t.Errorf("Source(%q) = %q, want %q", field, got, SourceFile)
		}
	}
}

func TestLoadMissingFileGivesDefaultsAndOneWarning(t *testing.T) {
	home := newHome(t)
	path := filepath.Join(home, FileName)

	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	if loaded.Exists {
		t.Error("Exists = true, want false")
	}
	if loaded.Bytes != 0 {
		t.Errorf("Bytes = %d, want 0", loaded.Bytes)
	}
	if len(loaded.Findings) != 1 {
		t.Fatalf("findings = %v, want exactly one", loaded.Findings)
	}
	if got := loaded.Findings[0].Level; got != LevelWarn {
		t.Errorf("finding level = %v, want %v", got, LevelWarn)
	}
	if levelCount(loaded.Findings, LevelFail) != 0 {
		t.Errorf("findings = %v, want no failure", loaded.Findings)
	}

	want := Config{
		Debounce:       250 * time.Millisecond,
		RescanInterval: 30 * time.Minute,
	}
	// An installed pattern would make the daemon act on files the user never named.
	if len(loaded.Config.Deactivate) != 0 || len(loaded.Config.Remove) != 0 {
		t.Errorf("patterns = %v and %v, want two empty lists", loaded.Config.Deactivate, loaded.Config.Remove)
	}
	if loaded.Config.Debounce != want.Debounce {
		t.Errorf("Debounce = %v, want %v", loaded.Config.Debounce, want.Debounce)
	}
	if loaded.Config.RescanInterval != want.RescanInterval {
		t.Errorf("RescanInterval = %v, want %v", loaded.Config.RescanInterval, want.RescanInterval)
	}
	for _, field := range knownKeys {
		if got := loaded.Source(field); got != SourceDefault {
			t.Errorf("Source(%q) = %q, want %q", field, got, SourceDefault)
		}
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("Load created the config file, want a missing file untouched")
	}
}

func TestLoadRejectsBadContent(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		wantMessage string
		wantSuggest string
	}{
		{
			name: "YAML content",
			content: "deactivate:\n  - ~/.claude/skills/*/SKILL.md\n" +
				"debounce: 250ms\nrescan_interval: 30m\n",
			wantMessage: "JSON",
		},
		{
			name:        "the old top-level patterns key",
			content:     `{"patterns": ["~/a/SKILL.md"]}`,
			wantMessage: "unknown key",
		},
		{
			name:        "unknown key deactivat",
			content:     `{"deactivat": {"patterns": ["~/a/SKILL.md"]}}`,
			wantMessage: "closest known key",
		},
		{
			name:        "unknown key inside a block",
			content:     `{"deactivate": {"paterns": ["~/a/SKILL.md"]}}`,
			wantMessage: "unknown key",
		},
		{
			name:        "both blocks empty",
			content:     `{"debounce": "250ms", "rescan_interval": "30m"}`,
			wantMessage: "name no pattern",
		},
		{
			name:        "both blocks hold an empty list",
			content:     `{"deactivate": {"patterns": []}, "remove": {"patterns": []}}`,
			wantMessage: "name no pattern",
		},
		{
			name:        "a block with no patterns key",
			content:     `{"deactivate": {}}`,
			wantMessage: `no "patterns" key`,
		},
		{
			name:        "a pattern of the wrong type",
			content:     `{"deactivate": {"patterns": "~/a/SKILL.md"}}`,
			wantMessage: "array of strings",
		},
		{
			name:        "a wildcard in remove",
			content:     `{"remove": {"patterns": ["~/skills/*"]}}`,
			wantMessage: "wildcard",
		},
		{
			name:        "a backslash in remove",
			content:     `{"remove": {"patterns": ["~/skills\\old"]}}`,
			wantMessage: "backslash",
		},
		{
			name: "one path in both blocks",
			content: `{"deactivate": {"patterns": ["~/skills/old/SKILL.md"]},
				"remove": {"patterns": ["~/skills/old"]}}`,
			wantMessage: "holds",
		},
		{
			name:        "debounce without a unit",
			content:     `{"deactivate": {"patterns": ["~/a/SKILL.md"]}, "debounce": "300"}`,
			wantMessage: "300ms",
			wantSuggest: "300ms",
		},
		{
			name:        "debounce as a number",
			content:     `{"deactivate": {"patterns": ["~/a/SKILL.md"]}, "debounce": 300}`,
			wantMessage: "debounce",
		},
		{
			name:        "debounce negative",
			content:     `{"deactivate": {"patterns": ["~/a/SKILL.md"]}, "debounce": "-1s"}`,
			wantMessage: "greater than zero",
		},
		{
			name:        "rescan_interval without a unit",
			content:     `{"deactivate": {"patterns": ["~/a/SKILL.md"]}, "rescan_interval": "30"}`,
			wantMessage: "30ms",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			loaded := loadFile(t, test.content)

			if levelCount(loaded.Findings, LevelFail) == 0 {
				t.Fatalf("findings = %v, want at least one failure", loaded.Findings)
			}
			if message := firstMessage(loaded.Findings, LevelFail); !strings.Contains(message, test.wantMessage) {
				t.Errorf("failure message = %q, want it to contain %q", message, test.wantMessage)
			}
			if test.wantSuggest != "" {
				got := suggestFor(loaded.Findings, test.wantSuggest)
				if got == "" {
					t.Errorf("no suggestion contains %q, findings = %v", test.wantSuggest, loaded.Findings)
				}
			}
		})
	}
}

// suggestFor returns "" when no suggestion contains want.
func suggestFor(findings []Finding, want string) string {
	for _, finding := range findings {
		if strings.Contains(finding.Suggest, want) {
			return finding.Suggest
		}
	}
	return ""
}

func TestLoadAcceptsValidDurations(t *testing.T) {
	tests := []struct {
		name         string
		debounce     string
		rescan       string
		wantDebounce time.Duration
		wantRescan   time.Duration
	}{
		{
			name:         "both with a unit",
			debounce:     `"250ms"`,
			rescan:       `"30m"`,
			wantDebounce: 250 * time.Millisecond,
			wantRescan:   30 * time.Minute,
		},
		{
			name:         "rescan off",
			debounce:     `"1s"`,
			rescan:       `"0"`,
			wantDebounce: time.Second,
			wantRescan:   0,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			loaded := loadFile(t, `{"deactivate": {"patterns": ["~/a/SKILL.md"]}, "debounce": `+
				test.debounce+`, "rescan_interval": `+test.rescan+`}`)

			if len(loaded.Findings) != 0 {
				t.Fatalf("findings = %v, want none", loaded.Findings)
			}
			if loaded.Config.Debounce != test.wantDebounce {
				t.Errorf("Debounce = %v, want %v", loaded.Config.Debounce, test.wantDebounce)
			}
			if loaded.Config.RescanInterval != test.wantRescan {
				t.Errorf("RescanInterval = %v, want %v", loaded.Config.RescanInterval, test.wantRescan)
			}
		})
	}
}

func TestValidateKeepsTheOrder(t *testing.T) {
	loaded := Loaded{Findings: []Finding{{Level: LevelWarn, Subject: "load"}}}
	extra := []Finding{{Level: LevelFail, Subject: "pattern"}}

	got := Validate(loaded, extra)
	if len(got) != 2 {
		t.Fatalf("Validate() returned %d findings, want 2", len(got))
	}
	if got[0].Subject != "load" || got[1].Subject != "pattern" {
		t.Errorf("Validate() order = %q, %q, want the load finding first", got[0].Subject, got[1].Subject)
	}
}

func TestClosestKeyBreaksATieBySortedOrder(t *testing.T) {
	// zzzzzzzz shares no character with any key, so the distances tie on length. The sorted
	// order puts debounce first among the tied keys.
	if got, want := closestKey("zzzzzzzz"), FieldDebounce; got != want {
		t.Errorf("closestKey(zzzzzzzz) = %q, want %q", got, want)
	}
	if got, want := closestKey("deactivat"), FieldDeactivate; got != want {
		t.Errorf("closestKey(deactivat) = %q, want %q", got, want)
	}
	if got, want := closestKey("remov"), FieldRemove; got != want {
		t.Errorf("closestKey(remov) = %q, want %q", got, want)
	}
}

func TestPathIsInTheHomeDirectory(t *testing.T) {
	home := newHome(t)

	path, err := Path()
	if err != nil {
		t.Fatalf("Path() error = %v, want nil", err)
	}
	if want := filepath.Join(home, FileName); path != want {
		t.Errorf("Path() = %q, want %q", path, want)
	}
}

func equalPatterns(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestLoadReadsTheFileThroughTheSeam: Load goes through the one open function the package
// exposes, so a caller can count the opens.
func TestLoadReadsTheFileThroughTheSeam(t *testing.T) {
	home := newHome(t)
	writeFile(t, home, `{"deactivate": {"patterns": ["~/skills/*/SKILL.md"]}}`)

	opens := 0
	previous := ReadFile
	ReadFile = func(name string) ([]byte, error) {
		opens++
		return previous(name)
	}
	t.Cleanup(func() { ReadFile = previous })

	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	if opens != 1 {
		t.Errorf("opens = %d, want 1", opens)
	}
	// The parsed value is what the caller holds: no second load is needed.
	if got := loaded.Config.Deactivate; len(got) != 1 || got[0] != "~/skills/*/SKILL.md" {
		t.Errorf("patterns = %v, want the fixture pattern", got)
	}
	if opens != 1 {
		t.Errorf("opens after reading the value = %d, want 1", opens)
	}
}

// TestCreateWritesTheDefaultFile: the created file names two skills and holds no duration, so
// the defaults apply until the user writes a value.
func TestCreateWritesTheDefaultFile(t *testing.T) {
	home := newHome(t)

	path, err := Create()
	if err != nil {
		t.Fatalf("Create() error = %v, want nil", err)
	}
	if want := filepath.Join(home, FileName); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the created file: %v", err)
	}
	if string(data) != DefaultConfig {
		t.Errorf("file = %q, want %q", data, DefaultConfig)
	}

	// The created file is runnable: it loads with no finding, and both durations are defaults.
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	if !loaded.Exists {
		t.Error("Load() reports the created file as missing")
	}
	if got := loaded.Source(FieldDebounce); got != SourceDefault {
		t.Errorf("Source(debounce) = %q, want %q: create writes no duration", got, SourceDefault)
	}
	if got := loaded.Source(FieldRescanInterval); got != SourceDefault {
		t.Errorf("Source(rescan_interval) = %q, want %q: create writes no duration", got, SourceDefault)
	}
	if len(loaded.Findings) != 0 {
		t.Errorf("findings = %v, want none: the default config is valid", loaded.Findings)
	}
	wantPatterns := []string{
		"~/.claude/skills/foo-bar/SKILL.md",
		"~/.agents/skills/foo-bar/SKILL.md",
	}
	if got := loaded.Config.Deactivate; !equalPatterns(got, wantPatterns) {
		t.Errorf("Deactivate = %v, want %v", got, wantPatterns)
	}
	if got, want := loaded.Config.Remove, []string{"~/.claude/skills/foo-bar-old"}; !equalPatterns(got, want) {
		t.Errorf("Remove = %v, want %v", got, want)
	}
}

// TestCreateRefusesAnExistingFile: it never overwrites a config the user may have written.
func TestCreateRefusesAnExistingFile(t *testing.T) {
	home := newHome(t)
	content := `{"deactivate": {"patterns": ["~/skills/*/SKILL.md"]}}`
	path := writeFile(t, home, content)

	if _, err := Create(); !errors.Is(err, ErrExists) {
		t.Fatalf("Create() error = %v, want ErrExists", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the config file: %v", err)
	}
	if string(data) != content {
		t.Errorf("file = %q, want the original %q", data, content)
	}
}

// TestLoadReadsRemoveAlone: a file that names only a removal directory is runnable, so a user
// can delete a skill without also declaring a file to patch.
func TestLoadReadsRemoveAlone(t *testing.T) {
	loaded := loadFile(t, `{"remove": {"patterns": ["~/.claude/skills/old-skill"]}}`)

	if len(loaded.Findings) != 0 {
		t.Fatalf("findings = %v, want none", loaded.Findings)
	}
	if len(loaded.Config.Remove) != 1 || loaded.Config.Remove[0] != "~/.claude/skills/old-skill" {
		t.Errorf("Remove = %v, want the fixture path", loaded.Config.Remove)
	}
	if len(loaded.Config.Deactivate) != 0 {
		t.Errorf("Deactivate = %v, want an empty list", loaded.Config.Deactivate)
	}
	if loaded.Config.Empty() {
		t.Error("Empty() = true, want false: one pattern is enough to run")
	}
	if got := loaded.Source(FieldRemove); got != SourceFile {
		t.Errorf("Source(remove) = %q, want %q", got, SourceFile)
	}
	if got := loaded.Source(FieldDeactivate); got != SourceDefault {
		t.Errorf("Source(deactivate) = %q, want %q: the file names no such block", got, SourceDefault)
	}
}

// TestLoadWarnsOnADuplicateRemoveEntry: the same directory twice is one deletion, so the second
// entry is a warning and not a failure.
func TestLoadWarnsOnADuplicateRemoveEntry(t *testing.T) {
	loaded := loadFile(t, `{"remove": {"patterns": ["~/old", "~/old"]}}`)

	if levelCount(loaded.Findings, LevelFail) != 0 {
		t.Errorf("findings = %v, want no failure", loaded.Findings)
	}
	if message := firstMessage(loaded.Findings, LevelWarn); !strings.Contains(message, "twice") {
		t.Errorf("warning = %q, want it to name the duplicate", message)
	}
}

// TestLoadWarnsOnAnEmptyRemoveBlock: the block with no pattern is a warning, because the other
// block may still name a file to patch.
func TestLoadWarnsOnAnEmptyRemoveBlock(t *testing.T) {
	loaded := loadFile(t, `{"deactivate": {"patterns": ["~/a/SKILL.md"]}, "remove": {"patterns": []}}`)

	if levelCount(loaded.Findings, LevelFail) != 0 {
		t.Errorf("findings = %v, want no failure", loaded.Findings)
	}
	if message := firstMessage(loaded.Findings, LevelWarn); !strings.Contains(message, "nothing is removed") {
		t.Errorf("warning = %q, want it to say nothing is removed", message)
	}
}

// TestRemoveRefusesAWildcardBeforeAnyPass: a glob in the removal list would delete directories
// the user never read, so it is a load failure and not a pass-time warning.
func TestRemoveRefusesAWildcardBeforeAnyPass(t *testing.T) {
	for _, entry := range []string{"~/skills/*", "~/skills/**", "~/skills/[ab]", "~/skills/{a,b}"} {
		t.Run(entry, func(t *testing.T) {
			loaded := loadFile(t, `{"remove": {"patterns": ["`+entry+`"]}}`)

			if levelCount(loaded.Findings, LevelFail) == 0 {
				t.Fatalf("findings = %v, want a failure for %q", loaded.Findings, entry)
			}
			if message := firstMessage(loaded.Findings, LevelFail); !strings.Contains(message, "wildcard") {
				t.Errorf("message = %q, want it to name the wildcard", message)
			}
		})
	}
}
