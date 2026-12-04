package reconcile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yantonov/skill-model-deactivator/internal/config"
	"github.com/yantonov/skill-model-deactivator/internal/match"
)

// GuardFileName is the one name a directory must hold before the tool deletes it. It is the
// only guard that catches a parent path mistyped as a skill directory, so it is not a
// convention the caller may skip. It is exported because the watcher accepts an event on it:
// a re-synced directory usually appears before its SKILL.md does.
const GuardFileName = "SKILL.md"

// removeAll and removeLink are vars so a test can fail one of them.
var (
	removeAll  = os.RemoveAll
	removeLink = os.Remove
	statPath   = os.Stat
)

// removePass deletes every directory the config names, before the file pass runs, so a
// directory this pass deletes is never patched first. Nothing is read from the directory: the
// one guard is a stat of SKILL.md inside it, which a symlink is checked through and sees.
func removePass(cfg config.Config, opts Options, summary *Summary) {
	if len(cfg.Remove) == 0 {
		return
	}

	logger := opts.logger()
	resolved, err := match.ResolveDirs(cfg.Remove)
	if err != nil {
		// A home directory that cannot be resolved is already a pass-level failure, and the
		// file pass returns the same error.
		return
	}
	for _, finding := range resolved.Findings {
		logFinding(logger, finding)
	}
	for _, path := range resolved.Gone {
		// The entry asks for the directory to be absent, and it is: one debug line says the
		// pass looked, and nothing warns on every pass about work that is finished.
		logger.Line(levelDebug, "",
			kv("path", displayPath(path)),
			kv("action", actionRemoved),
			kv("result", "absent"))
	}

	// Sorted, so a parent and a child listed together delete the child first and the log
	// reads the same on every run.
	paths := append([]string(nil), resolved.Dirs...)
	sort.Strings(paths)

	for _, path := range paths {
		if path == "" || strings.HasSuffix(filepath.Base(path), tmpSuffix) {
			continue
		}
		if reason, ok := safeToRemove(path, opts); !ok {
			summary.RemoveFailed++
			logger.Line(levelError, reason,
				kv("path", displayPath(path)),
				kv("action", actionRemoved),
				kv("result", "refused"))
			continue
		}
		removeOne(path, resolved.Symlinks[path], opts, summary)
	}
}

// removeOne deletes one directory, or one symlink, and logs one line. Both go through the same
// guard: SKILL.md is looked for through the path, so a link to a skill directory passes and a
// link to anything else is left alone with the tree it names.
func removeOne(path string, symlink bool, opts Options, summary *Summary) {
	logger := opts.logger()

	// os.Stat and not Lstat: the question is whether SKILL.md is there, and for a symlink that
	// means through it.
	if info, err := statPath(filepath.Join(path, GuardFileName)); err != nil || !info.Mode().IsRegular() {
		summary.RemoveSkipped++
		logger.Line(levelWarn, "directory holds no "+GuardFileName+": left in place",
			kv("path", displayPath(path)),
			kv("action", actionRemoved),
			kv("result", "skipped"))
		return
	}

	if opts.DryRun {
		logger.Line(levelWarn, "",
			kv("path", displayPath(path)),
			kv("action", actionRemoved),
			kv("result", "would-remove"))
		return
	}

	remove := removeAll
	if symlink {
		// RemoveAll would follow the link and take the tree it names with it, so a link is
		// unlinked: only the entry the config names goes.
		remove = removeLink
	}
	if err := remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Another process removed it between the resolve and this call.
			summary.RemoveSkipped++
			logger.Line(levelWarn, "directory is already gone",
				kv("path", displayPath(path)),
				kv("action", actionRemoved),
				kv("result", "skipped"))
			return
		}
		summary.RemoveFailed++
		logger.Line(levelError, "",
			kv("path", displayPath(path)),
			kv("action", actionRemoved),
			kv("result", "failed"),
			kv("error", err.Error()))
		return
	}

	summary.Removed++
	logger.Line(levelWarn, "",
		kv("path", displayPath(path)),
		kv("action", actionRemoved),
		kv("result", "ok"))
}

// safeToRemove refuses the paths whose deletion would take more than a skill directory. A
// removal is irreversible and the daemon acts without a prompt, so the floor is a check and
// not a comment.
func safeToRemove(path string, opts Options) (string, bool) {
	clean := filepath.Clean(path)
	if clean == string(filepath.Separator) || filepath.VolumeName(clean)+string(filepath.Separator) == clean {
		return "refusing to remove a filesystem root", false
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "cannot resolve the home directory, so a removal is refused", false
	}
	if clean == filepath.Clean(home) {
		return "refusing to remove the home directory", false
	}
	if !strings.HasPrefix(clean, filepath.Clean(home)+string(filepath.Separator)) {
		return "refusing to remove a path outside the home directory", false
	}

	for _, guarded := range guardedPaths(opts) {
		if guarded == "" {
			continue
		}
		guarded = filepath.Clean(guarded)
		if clean == guarded || strings.HasPrefix(guarded, clean+string(filepath.Separator)) {
			return fmt.Sprintf("refusing to remove a directory that holds %s", displayPath(guarded)), false
		}
	}

	return "", true
}

// guardedPaths lists the files a removal must leave reachable. The state directory is listed
// by its own field rather than guessed from the log path, so a log that has not been created
// yet still protects the directory around it.
func guardedPaths(opts Options) []string {
	return []string{opts.ConfigPath, opts.LogPath, opts.StateDir}
}
