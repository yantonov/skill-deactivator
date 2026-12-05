package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// FileName sits in the home directory, at the same path on all three operating systems.
const FileName = ".skill-deactivator.yaml"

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

	// knownKeys is sorted, so the valid-key list a finding prints has one stable order.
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
//
// Every path is quoted: YAML reads an unquoted `on`, `yes`, or `no` as a boolean and an
// unquoted `~` as null, and a quoted path cannot be read as either.
const DefaultConfig = `# Skill Model Deactivator.
#
# deactivate names the SKILL.md files to keep at disable-model-invocation: true.
# remove names the skill directories to delete, each with everything inside it.
# Either block may be left out, but together they must name at least one path.

deactivate:
  patterns:
    - "~/.claude/skills/foo-bar/SKILL.md"
    - "~/.agents/skills/foo-bar/SKILL.md"

remove:
  patterns:
    - "~/.claude/skills/foo-bar-old"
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

// Path is the file this tool reads and writes.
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

// Load returns an error only when a path cannot be resolved or the file exists but cannot be
// read: a missing file yields the defaults plus one warn finding.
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
			loaded.Findings = append(loaded.Findings, Finding{
				Level:   LevelWarn,
				Subject: path,
				Message: "config file not found: both lists are empty, so nothing can be matched",
				Suggest: "create " + path + " with the keys deactivate, remove, debounce, and rescan_interval",
			})
			return loaded, nil
		}
		return Loaded{Path: path}, fmt.Errorf("cannot read the config file %s: %w", path, err)
	}

	loaded.Exists = true
	loaded.Bytes = int64(len(data))
	loaded.Findings = append(loaded.Findings, decode(data, path, &loaded)...)
	return loaded, nil
}

// Validate reads no file: the load findings come first, then the checks the caller computed.
func Validate(l Loaded, extra []Finding) []Finding {
	findings := make([]Finding, 0, len(l.Findings)+len(extra))
	findings = append(findings, l.Findings...)
	findings = append(findings, extra...)
	return findings
}

// fileConfig is the shape the decoder fills. The node walk below has already refused every
// unknown key and every value of the wrong kind, so a decode error here is rare and reported
// as one finding rather than guessed at.
type fileConfig struct {
	Deactivate struct {
		Patterns []string `yaml:"patterns"`
	} `yaml:"deactivate"`
	Remove struct {
		Patterns []string `yaml:"patterns"`
	} `yaml:"remove"`
	Debounce       string `yaml:"debounce"`
	RescanInterval string `yaml:"rescan_interval"`
}

// decode reads the file in two steps: a yaml.Node walk that names the exact key and line at
// fault, then one typed decode. The walk exists because a decoder that only fails reports a Go
// type name, and because YAML silently drops a null list element and coerces an unquoted
// scalar, both of which would change a pattern list without saying so.
func decode(data []byte, path string, loaded *Loaded) []Finding {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return []Finding{{
			Level:   LevelFail,
			Subject: path,
			Message: "config is not valid YAML: " + err.Error(),
			Suggest: "write the config as keys and lists, with two spaces per indent level",
		}}
	}
	// A file holding only comments yields no document: there is nothing to name a pattern.
	if root.Kind == 0 {
		return []Finding{{
			Level:   LevelFail,
			Subject: FieldDeactivate,
			Message: FieldDeactivate + " and " + FieldRemove + " name no pattern: the config is empty",
			Suggest: fmt.Sprintf("add a %q list, or run smd config create for an example", FieldDeactivatePatterns),
		}}
	}

	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return []Finding{{
			Level:   LevelFail,
			Subject: path,
			Message: fmt.Sprintf("the config must be a mapping of keys, not a %s", nodeKind(doc)),
			Suggest: "top the file with " + FieldDeactivate + ": and a list of patterns",
		}}
	}

	var findings []Finding
	for i := 0; i < len(doc.Content); i += 2 {
		key, value := doc.Content[i], doc.Content[i+1]
		switch key.Value {
		case FieldDeactivate, FieldRemove:
			patterns, blockFindings := decodeBlock(key.Value, value, loaded)
			findings = append(findings, blockFindings...)
			loaded.Config.Deactivate, loaded.Config.Remove = assignBlock(key.Value, patterns, loaded.Config)
		case FieldDebounce, FieldRescanInterval:
			duration, finding := decodeDuration(key.Value, value)
			if finding != nil {
				findings = append(findings, *finding)
				continue
			}
			loaded.fromFile[key.Value] = true
			if key.Value == FieldDebounce {
				loaded.Config.Debounce = duration
			} else {
				loaded.Config.RescanInterval = duration
			}
		default:
			findings = append(findings, Finding{
				Level:   LevelFail,
				Subject: key.Value,
				Message: unknownKeyMessage(key.Value, knownKeys),
				Suggest: "remove it, or use one of the known keys: " + strings.Join(knownKeys, ", "),
			})
		}
	}
	for _, key := range []string{FieldDeactivate, FieldRemove} {
		if _, ok := loaded.fromFile[key]; ok {
			resolveBlock(key, loaded, &findings)
		}
	}

	if loaded.Config.Debounce <= 0 && loaded.fromFile[FieldDebounce] {
		findings = append(findings, Finding{
			Level:   LevelFail,
			Subject: FieldDebounce,
			Message: fmt.Sprintf("%s must be greater than zero: got %s", FieldDebounce, loaded.Config.Debounce),
			Suggest: fmt.Sprintf(`set %q to a positive duration, for example "250ms"`, FieldDebounce),
		})
	}

	if len(loaded.Config.Deactivate) == 0 && len(loaded.Config.Remove) == 0 && !hasFail(findings) {
		findings = append(findings, Finding{
			Level:   LevelFail,
			Subject: FieldDeactivate,
			Message: FieldDeactivate + " and " + FieldRemove + " name no pattern: nothing would be matched",
			Suggest: fmt.Sprintf(`add at least one path to %q or to %q`, FieldDeactivate, FieldRemove),
		})
	}

	return findings
}

// resolveBlock runs the checks that need a decoded list: the removal rules, and the overlap
// between a removal directory and a file the deactivate block names.
func resolveBlock(field string, loaded *Loaded, findings *[]Finding) {
	patterns := loaded.Config.Remove
	if field == FieldDeactivate {
		patterns = loaded.Config.Deactivate
	}

	if field == FieldRemove {
		*findings = append(*findings, checkRemove(patterns)...)
	}
	for _, dir := range loaded.Config.Remove {
		for _, file := range loaded.Config.Deactivate {
			if overlaps(dir, file) {
				*findings = append(*findings, Finding{
					Level:   LevelFail,
					Subject: dir,
					Message: fmt.Sprintf("%q in %s holds %q from %s: one deletes what the other disables", dir, FieldRemove, file, FieldDeactivate),
					Suggest: "keep the directory in one block, usually " + FieldRemove,
				})
			}
		}
	}
}

// decodeBlock reads one {patterns: [...]} block. A block that names no pattern is not a
// finding here: the caller reports it only when the other block is empty too.
func decodeBlock(field string, node *yaml.Node, loaded *Loaded) ([]string, []Finding) {
	if node.Kind != yaml.MappingNode {
		return nil, []Finding{{
			Level:   LevelFail,
			Subject: field,
			Message: fmt.Sprintf("%s must be a mapping holding %q, not a %s", field, FieldPatterns, nodeKind(node)),
			Suggest: fmt.Sprintf(`write it as a "patterns" key under %s, with one indented "- path" per line`, field),
		}}
	}

	var findings []Finding
	var patterns []string
	found := false
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Value != FieldPatterns {
			findings = append(findings, Finding{
				Level:   LevelFail,
				Subject: field + "." + key.Value,
				Message: unknownKeyMessage(field+"."+key.Value, blockKeys),
				Suggest: fmt.Sprintf(`remove it, or use %q`, FieldPatterns),
			})
			continue
		}
		found = true
		list, listFindings := decodePatterns(field, value)
		findings = append(findings, listFindings...)
		patterns = list
	}

	if !found {
		return nil, append(findings, Finding{
			Level:   LevelFail,
			Subject: field,
			Message: fmt.Sprintf("%s has no %q key", field, FieldPatterns),
			Suggest: fmt.Sprintf(`add "%s" with at least one path`, FieldPatterns),
		})
	}
	if hasFail(findings) {
		return nil, findings
	}
	loaded.fromFile[field] = true
	return patterns, findings
}

// decodePatterns reads one patterns list. Every element must be a string: an unquoted `~` is
// null and would be dropped from the list without a word, so it is refused and named.
func decodePatterns(field string, node *yaml.Node) ([]string, []Finding) {
	if node.Kind != yaml.SequenceNode {
		return nil, []Finding{{
			Level:   LevelFail,
			Subject: field + "." + FieldPatterns,
			Message: fmt.Sprintf("%s.%s must be a list of strings, not a %s", field, FieldPatterns, nodeKind(node)),
			Suggest: `write one "- path" line per pattern, indented under "patterns"`,
		}}
	}

	var patterns []string
	var findings []Finding
	for _, element := range node.Content {
		if element.Kind != yaml.ScalarNode || element.Tag != "!!str" {
			findings = append(findings, Finding{
				Level:   LevelFail,
				Subject: field + "." + FieldPatterns,
				Message: fmt.Sprintf("line %d: %s.%s holds a %s, so it must be a quoted string", element.Line, field, FieldPatterns, nodeKind(element)),
				Suggest: `quote the value, for example "- \"~/.claude/skills/foo/SKILL.md\""`,
			})
			continue
		}
		patterns = append(patterns, element.Value)
	}
	return patterns, findings
}

// checkRemove applies the removal rules: a plain directory path, and a warning for a repeat.
func checkRemove(patterns []string) []Finding {
	found := make(map[string]bool)
	var findings []Finding

	for _, path := range patterns {
		if strings.Contains(path, `\`) {
			findings = append(findings, Finding{
				Level:   LevelFail,
				Subject: path,
				Message: fmt.Sprintf("%s entry %q contains a backslash: write it with forward slashes", FieldRemovePatterns, path),
				Suggest: `write it with forward slashes: ` + strings.ReplaceAll(path, `\`, "/"),
			})
		}
		if strings.ContainsAny(path, "*?[{") {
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
			Suggest: fmt.Sprintf(`remove the block, or name a directory in %q`, FieldPatterns),
		})
	}
	return findings
}

// assignBlock puts one decoded list in its field and leaves the other as it was.
func assignBlock(field string, patterns []string, cfg Config) (deactivate, remove []string) {
	if field == FieldDeactivate {
		return patterns, cfg.Remove
	}
	return cfg.Deactivate, patterns
}

// unknownKeyMessage names the key and the keys that would have worked, so a typo is answered
// without a guess at which key was meant.
func unknownKeyMessage(key string, valid []string) string {
	if len(valid) == 1 {
		return fmt.Sprintf("unknown key %q: the only key is %q", key, valid[0])
	}
	return fmt.Sprintf("unknown key %q: the valid keys are %s", key, strings.Join(valid, ", "))
}

// nodeKind names a node the way a reader sees it, so a finding can say "a list" or "a string"
// rather than a YAML tag.
func nodeKind(node *yaml.Node) string {
	switch node.Kind {
	case yaml.MappingNode:
		return "mapping"
	case yaml.SequenceNode:
		return "list"
	case yaml.ScalarNode:
		switch node.Tag {
		case "!!null":
			return "null value"
		case "!!bool":
			return "boolean"
		case "!!int", "!!float":
			return "number"
		case "!!str":
			return "string"
		}
		return "scalar"
	case yaml.AliasNode:
		return "alias"
	}
	return "empty value"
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

// decodeDuration reports a value that is not a string, so a bare number is a finding and not a
// silent zero.
func decodeDuration(field string, node *yaml.Node) (time.Duration, *Finding) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return 0, &Finding{
			Level:   LevelFail,
			Subject: field,
			Message: fmt.Sprintf("line %d: %s must be a quoted string holding a Go duration, not a %s", node.Line, field, nodeKind(node)),
			Suggest: fmt.Sprintf(`write %q as a string, for example "250ms"`, field),
		}
	}

	duration, err := time.ParseDuration(node.Value)
	if err != nil {
		finding := &Finding{
			Level:   LevelWarn,
			Subject: field,
			Message: fmt.Sprintf("%s: %v", field, err),
			Suggest: fmt.Sprintf("write %q with a unit, for example \"250ms\"", field),
		}
		if unit, ok := unitForm(node.Value); ok {
			finding.Message = fmt.Sprintf("%s: %q is not a duration: did you mean %q?", field, node.Value, unit)
			finding.Suggest = fmt.Sprintf("did you mean %q?", unit)
		}
		finding.Level = LevelFail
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
