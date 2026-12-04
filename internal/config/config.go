package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// FileName sits in the home directory, at the same path on all three operating systems.
const FileName = ".skill-deactivator.json"

const (
	FieldDeactivate     = "deactivate"
	FieldRemove         = "remove"
	FieldPatterns       = "patterns"
	FieldDebounce       = "debounce"
	FieldRescanInterval = "rescan_interval"
)

// Both blocks name the same field, so a finding says which block it came from.
var (
	FieldDeactivatePatterns = FieldDeactivate + "." + FieldPatterns
	FieldRemovePatterns     = FieldRemove + "." + FieldPatterns
)

// The two values Loaded.Source returns.
const (
	SourceFile    = "file"
	SourceDefault = "default"
)

// Level is the severity of a Finding. The zero value is LevelOK.
type Level int

const (
	LevelOK Level = iota
	LevelWarn
	LevelFail
)

func (l Level) String() string {
	switch l {
	case LevelWarn:
		return "warn"
	case LevelFail:
		return "fail"
	default:
		return "ok"
	}
}

// Config is the effective config: the file contents merged over the defaults.
type Config struct {
	// Deactivate names the files to keep disabled. Remove names the directories to delete.
	// The two lists never overlap: one adds a line, the other deletes the tree.
	Deactivate     []string
	Remove         []string
	Debounce       time.Duration
	RescanInterval time.Duration
}

// Empty reports the state `serve` refuses to start in: no block names a pattern.
func (c Config) Empty() bool {
	return len(c.Deactivate) == 0 && len(c.Remove) == 0
}

type Finding struct {
	Level   Level
	Subject string
	Message string
	Suggest string
}

type Loaded struct {
	Path     string
	Exists   bool
	Bytes    int64
	Config   Config
	Findings []Finding

	// fromFile holds the keys the file named, so Source can mark a default.
	fromFile map[string]bool
}

func (l Loaded) Source(field string) string {
	if l.fromFile[field] {
		return SourceFile
	}
	return SourceDefault
}

var (
	// ReadFile is a var so a test can count opens and assert that the config is read once.
	ReadFile = os.ReadFile

	// knownKeys is sorted, so a tie in the closest-key search breaks by sorted order.
	knownKeys = []string{FieldDebounce, FieldDeactivate, FieldRemove, FieldRescanInterval}

	// blockKeys holds the keys of one {patterns: [...]} block.
	blockKeys = []string{FieldPatterns}
)

const (
	defaultDebounce       = 250 * time.Millisecond
	defaultRescanInterval = 30 * time.Minute
)

// defaults leaves both pattern lists empty: an installed pattern would act on files the user
// never named, so a run needs at least one pattern and refuses to start without one.
func defaults() Config {
	return Config{
		Debounce:       defaultDebounce,
		RescanInterval: defaultRescanInterval,
	}
}

// DefaultConfig is the one config text the tool emits: `smd config create` writes it and
// `smd config validate` prints it when the file is missing. It names two skills rather than a
// glob, so it never reads as "disable everything", and it holds no duration, so the defaults
// apply until the user writes a value. The remove path is a placeholder that holds no
// SKILL.md, so a created file deletes nothing.
const DefaultConfig = `{
  "deactivate": {
    "patterns": [
      "~/.claude/skills/foo-bar/SKILL.md",
      "~/.agents/skills/foo-bar/SKILL.md"
    ]
  },
  "remove": {
    "patterns": [
      "~/.claude/skills/foo-bar-old"
    ]
  }
}
`

// ErrExists is returned rather than overwriting a file the user may have written.
var ErrExists = errors.New("the config file already exists")

// Create writes DefaultConfig exclusively, so a file that appeared meanwhile fails here and is
// left as it is.
func Create() (string, error) {
	path, err := Path()
	if err != nil {
		return "", err
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return path, ErrExists
		}
		return path, fmt.Errorf("cannot create the config file %s: %w", path, err)
	}

	_, writeErr := io.WriteString(file, DefaultConfig)
	closeErr := file.Close()
	if writeErr != nil {
		// A partial file is worse than none: the next create must be able to succeed.
		_ = os.Remove(path)
		return path, fmt.Errorf("cannot write the config file %s: %w", path, writeErr)
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return path, fmt.Errorf("cannot write the config file %s: %w", path, closeErr)
	}
	return path, nil
}

func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot resolve the config path: %w", err)
	}
	if home == "" {
		return "", errors.New("cannot resolve the config path: the home directory is empty")
	}
	return filepath.Join(home, FileName), nil
}

// Load returns an error only when the path cannot be resolved or the file exists but cannot
// be read: a missing file yields the defaults plus one warn finding.
//
// Load is the only function in the tree that opens the config file. Call it once per process
// and pass the Config by value.
func Load() (Loaded, error) {
	path, err := Path()
	if err != nil {
		return Loaded{}, err
	}
	loaded := Loaded{
		Path:     path,
		Config:   defaults(),
		fromFile: make(map[string]bool, len(knownKeys)),
	}

	data, err := ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			loaded.Findings = []Finding{{
				Level:   LevelWarn,
				Subject: path,
				Message: "config file not found: both lists are empty, so nothing can be matched",
				Suggest: "create " + path + " with the keys deactivate, remove, debounce, and rescan_interval",
			}}
			return loaded, nil
		}
		return Loaded{Path: path}, fmt.Errorf("cannot read the config file %s: %w", path, err)
	}

	loaded.Exists = true
	loaded.Bytes = int64(len(data))
	loaded.Findings = decode(data, path, &loaded)
	return loaded, nil
}

// Validate reads no file: the load findings come first, then the checks the caller computed.
func Validate(l Loaded, extra []Finding) []Finding {
	findings := make([]Finding, 0, len(l.Findings)+len(extra))
	findings = append(findings, l.Findings...)
	findings = append(findings, extra...)
	return findings
}

// decode unmarshals into raw messages first, so an unknown key is reported before any known
// key is decoded.
func decode(data []byte, path string, loaded *Loaded) []Finding {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return []Finding{{
			Level:   LevelFail,
			Subject: path,
			Message: fmt.Sprintf("config is not valid JSON: %v", err),
			Suggest: "write the config as a JSON object with the keys deactivate, remove, debounce, and rescan_interval",
		}}
	}

	var findings []Finding

	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if isKnownKey(key) {
			continue
		}
		closest := closestKey(key)
		findings = append(findings, Finding{
			Level:   LevelFail,
			Subject: key,
			Message: fmt.Sprintf("unknown key %q: the closest known key is %q", key, closest),
			Suggest: "remove it, or use one of the known keys: " + strings.Join(knownKeys, ", "),
		})
	}

	findings = append(findings, decodeBlocks(raw, loaded)...)

	if rawDebounce, ok := raw[FieldDebounce]; ok {
		if debounce, finding := decodeDuration(FieldDebounce, rawDebounce); finding != nil {
			findings = append(findings, *finding)
		} else {
			loaded.Config.Debounce = debounce
			loaded.fromFile[FieldDebounce] = true
			if debounce <= 0 {
				findings = append(findings, Finding{
					Level:   LevelFail,
					Subject: FieldDebounce,
					Message: fmt.Sprintf("%s must be greater than zero: got %s", FieldDebounce, debounce),
					Suggest: fmt.Sprintf(`set %q to a positive duration, for example "250ms"`, FieldDebounce),
				})
			}
		}
	}

	if rawInterval, ok := raw[FieldRescanInterval]; ok {
		if interval, finding := decodeDuration(FieldRescanInterval, rawInterval); finding != nil {
			findings = append(findings, *finding)
		} else {
			loaded.Config.RescanInterval = interval
			loaded.fromFile[FieldRescanInterval] = true
		}
	}

	return findings
}

// decodeBlocks reads the deactivate and remove blocks. Either may be absent, but the two
// together must name at least one pattern, so a file that names neither is a fail and not a
// pass that quietly does nothing.
func decodeBlocks(raw map[string]json.RawMessage, loaded *Loaded) []Finding {
	var findings []Finding

	deactivate, deactivateFindings := decodeBlock(raw, FieldDeactivate, loaded)
	findings = append(findings, deactivateFindings...)
	remove, removeFindings, removeValid := decodeRemoveBlock(raw, loaded)
	findings = append(findings, removeFindings...)

	if len(deactivate) == 0 && len(remove) == 0 && !hasFail(findings) {
		findings = append(findings, Finding{
			Level:   LevelFail,
			Subject: FieldDeactivate,
			Message: FieldDeactivate + " and " + FieldRemove + " name no pattern: nothing would be matched",
			Suggest: fmt.Sprintf(`add at least one path to %q or to %q`, FieldDeactivate, FieldRemove),
		})
	}

	if removeValid {
		for _, dir := range remove {
			for _, file := range deactivate {
				if overlaps(dir, file) {
					findings = append(findings, Finding{
						Level:   LevelFail,
						Subject: dir,
						Message: fmt.Sprintf("%q in %s holds %q from %s: one deletes what the other disables", dir, FieldRemove, file, FieldDeactivate),
						Suggest: "keep the directory in one block, usually " + FieldRemove,
					})
				}
			}
		}
	}

	return findings
}

// decodeBlock reads one {patterns: [...]} block. A block that names no pattern is not a
// finding here: decodeBlocks reports it only when the other block is empty too.
func decodeBlock(raw map[string]json.RawMessage, field string, loaded *Loaded) ([]string, []Finding) {
	rawBlock, ok := raw[field]
	if !ok {
		return nil, nil
	}

	patterns, findings := decodePatterns(field, rawBlock)
	if hasFail(findings) {
		return nil, findings
	}
	loaded.fromFile[field] = true
	loaded.Config.Deactivate, loaded.Config.Remove = assignBlock(field, patterns, loaded.Config)
	return patterns, findings
}

// assignBlock puts one decoded list in its field and leaves the other as it was.
func assignBlock(field string, patterns []string, cfg Config) (deactivate, remove []string) {
	if field == FieldDeactivate {
		return patterns, cfg.Remove
	}
	return cfg.Deactivate, patterns
}

// decodeRemoveBlock reads the remove block and reports whether its patterns can be acted on.
// A removal is a plain directory path: a wildcard or a backslash is refused here, before any
// pass runs, because a mistyped glob would delete directories the user never read.
func decodeRemoveBlock(raw map[string]json.RawMessage, loaded *Loaded) ([]string, []Finding, bool) {
	found := make(map[string]bool)
	patterns, findings := decodeBlock(raw, FieldRemove, loaded)
	removeValid := !hasFail(findings)
	if patterns == nil {
		return nil, findings, removeValid
	}

	valid := removeValid
	for _, path := range patterns {
		if strings.Contains(path, `\`) {
			valid = false
			findings = append(findings, Finding{
				Level:   LevelFail,
				Subject: path,
				Message: fmt.Sprintf("%s entry %q contains a backslash: write it with forward slashes", FieldRemovePatterns, path),
				Suggest: `write it with forward slashes: ` + strings.ReplaceAll(path, `\`, "/"),
			})
		}
		if strings.ContainsAny(path, "*?[{") {
			valid = false
			findings = append(findings, Finding{
				Level:   LevelFail,
				Subject: path,
				Message: fmt.Sprintf("%s entry %q has a wildcard: a removal names one directory", FieldRemovePatterns, path),
				Suggest: "write each directory as a plain path, one entry per directory",
			})
		}
		if found[path] {
			findings = append(findings, Finding{
				Level:   LevelWarn,
				Subject: path,
				Message: fmt.Sprintf("%s names %q twice", FieldRemovePatterns, path),
				Suggest: "remove the duplicate entry",
			})
		}
		found[path] = true
	}
	if len(patterns) == 0 {
		findings = append(findings, Finding{
			Level:   LevelWarn,
			Subject: FieldRemovePatterns,
			Message: FieldRemovePatterns + " is empty: nothing is removed",
			Suggest: fmt.Sprintf(`remove the block, or name a directory in %q`, FieldRemovePatterns),
		})
	}

	loaded.Config.Remove = patterns
	return patterns, findings, valid
}

// decodePatterns reads one patterns array and reports findings under the block that holds it.
func decodePatterns(field string, rawBlock json.RawMessage) ([]string, []Finding) {
	var block map[string]json.RawMessage
	if err := json.Unmarshal(rawBlock, &block); err != nil {
		return nil, []Finding{{
			Level:   LevelFail,
			Subject: field,
			Message: fmt.Sprintf("%s must be an object holding %q: %v", field, FieldPatterns, err),
			Suggest: fmt.Sprintf(`write it as {"patterns": ["~/..."]}`),
		}}
	}

	var findings []Finding
	keys := make([]string, 0, len(block))
	for key := range block {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == FieldPatterns {
			continue
		}
		findings = append(findings, Finding{
			Level:   LevelFail,
			Subject: field + "." + key,
			Message: fmt.Sprintf("unknown key %q in %s: the only key is %q", key, field, FieldPatterns),
			Suggest: "remove it, or use " + FieldPatterns,
		})
	}

	rawPatterns, ok := block[FieldPatterns]
	if !ok {
		return nil, append(findings, Finding{
			Level:   LevelFail,
			Subject: field,
			Message: fmt.Sprintf("%s has no %q key", field, FieldPatterns),
			Suggest: fmt.Sprintf(`add "%s" with at least one path`, FieldPatterns),
		})
	}

	var patterns []string
	if err := json.Unmarshal(rawPatterns, &patterns); err != nil {
		return nil, append(findings, Finding{
			Level:   LevelFail,
			Subject: field + "." + FieldPatterns,
			Message: fmt.Sprintf("%s.%s must be an array of strings: %v", field, FieldPatterns, err),
			Suggest: `write the patterns as a JSON array of strings, for example ["~/.agents/skills/foo-bar/SKILL.md"]`,
		})
	}
	return patterns, findings
}

// overlaps reports whether a removal directory holds a file the deactivate block names. A glob
// is not compared, because the two blocks would have to be resolved to answer it, and a glob in
// remove is refused anyway.
func overlaps(dir, file string) bool {
	if strings.ContainsAny(file, "*?[{") {
		return false
	}
	cleanDir := strings.TrimSuffix(filepath.ToSlash(dir), "/")
	cleanFile := strings.TrimSuffix(filepath.ToSlash(file), "/")
	return cleanFile == cleanDir || strings.HasPrefix(cleanFile, cleanDir+"/")
}

func hasFail(findings []Finding) bool {
	for _, finding := range findings {
		if finding.Level == LevelFail {
			return true
		}
	}
	return false
}

// decodeDuration reports a value that is not a JSON string, so a bare number is a finding and
// not a panic.
func decodeDuration(field string, raw json.RawMessage) (time.Duration, *Finding) {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return 0, &Finding{
			Level:   LevelFail,
			Subject: field,
			Message: fmt.Sprintf("%s must be a string holding a Go duration: %v", field, err),
			Suggest: fmt.Sprintf(`write %q as a string, for example "250ms"`, field),
		}
	}

	duration, err := time.ParseDuration(text)
	if err != nil {
		finding := &Finding{
			Level:   LevelFail,
			Subject: field,
			Message: fmt.Sprintf("%s: %v", field, err),
			Suggest: fmt.Sprintf("write %q with a unit, for example \"250ms\"", field),
		}
		if unit, ok := unitForm(text); ok {
			finding.Message = fmt.Sprintf("%s: %q is not a duration: did you mean %q?", field, text, unit)
			finding.Suggest = fmt.Sprintf("did you mean %q?", unit)
		}
		return 0, finding
	}
	return duration, nil
}

// unitForm adds the ms unit to a bare number: a duration always writes its unit, so "300" is a
// value the user meant as "300ms".
func unitForm(text string) (string, bool) {
	if text == "" {
		return "", false
	}
	if _, err := strconv.ParseFloat(text, 64); err != nil {
		return "", false
	}
	return text + "ms", true
}

func isKnownKey(key string) bool {
	for _, known := range knownKeys {
		if known == key {
			return true
		}
	}
	return false
}

func closestKey(key string) string {
	closest := knownKeys[0]
	best := levenshtein(key, closest)
	for _, known := range knownKeys[1:] {
		if distance := levenshtein(key, known); distance < best {
			closest, best = known, distance
		}
	}
	return closest
}

func levenshtein(a, b string) int {
	left, right := []rune(a), []rune(b)
	previous := make([]int, len(right)+1)
	current := make([]int, len(right)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(left); i++ {
		current[0] = i
		for j := 1; j <= len(right); j++ {
			cost := 1
			if left[i-1] == right[j-1] {
				cost = 0
			}
			current[j] = previous[j] + 1
			if candidate := current[j-1] + 1; candidate < current[j] {
				current[j] = candidate
			}
			if candidate := previous[j-1] + cost; candidate < current[j] {
				current[j] = candidate
			}
		}
		previous, current = current, previous
	}
	return previous[len(right)]
}
