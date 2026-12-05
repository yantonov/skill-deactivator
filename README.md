# skill-model-deactivator

Lets you keep many skills installed but allow only some of them to be invoked
automatically. The rest stay available as explicit commands, and the tool re-applies that
choice every time something rewrites the skill files.

## Why this exists

A skill does two jobs. You can call it yourself, as a slash command. And the model can pick
it on its own, because every installed skill loads its name and description into the
model's context on every turn and competes for the moment when the model decides which
skill to reach for.

Those two jobs do not always belong together. You can want a skill at hand without wanting
the model to reach for it:

- **It is a tool you call deliberately.** A release checklist, a destructive cleanup, a
  long research workflow: useful when you ask for it, a surprise when the model starts it
  because a description happened to match.
- **It overlaps another skill.** A generic skill next to one tailored to your own
  environment, or two skills that cover the same ground in different ways. When two
  descriptions overlap, the choice becomes a coin flip. Keeping only one of them
  model-invocable removes the coin flip.
- **The list is simply too long.** Each description costs context on every turn, and each
  extra candidate makes the model's choice less precise. A short automatic set and a long
  manual one gives you both coverage and focus.

The runtime switch for this is a frontmatter line, `disable-model-invocation: true`. The
skill stays installed and callable by name; the model just stops choosing it. Pi and Claude
Code both honour it.

**The setting does not survive an update.** Skill directories are not yours alone. Agent
installers, plugin registries, and package update commands write into `~/.claude/skills`,
`~/.pi/agent/skills`, and `~/.agents/skills`, and they re-sync those files on the next
update. Write the line by hand and the next sync, refresh, or package update can rewrite or
replace the file and drop your edit. When the skill comes from a registry you cannot patch,
there is nothing to fix upstream either. Auto-installed skills are the sharpest case, but
any skill you do not fully own has the same problem.

So the problem is not "turn a skill off once". It is "decide which skills the model may pick
on its own, and keep that decision in place while the tools that own the files keep
changing them".

## What it does

One file declares intent. A background daemon makes the skill files match it.

```yaml
# The skills the model may not pick on its own.
deactivate:
  patterns:
    - "~/.claude/skills/foo-bar/SKILL.md"
    - "~/.agents/skills/foo-bar/SKILL.md"

# The skill directories to delete, with everything inside them.
remove:
  patterns:
    - "~/.claude/skills/foo-bar-old"
```

`foo-bar` is a placeholder: replace it with the skills you want to disable. `debounce` and
`rescan_interval` are optional, and take their defaults when the file leaves them out. Either
block may be left out.

For every file `deactivate.patterns` matches, the daemon computes a one-line difference and
writes it:

| Current frontmatter | Path in `deactivate.patterns` | Path not in `deactivate.patterns` |
|---|---|---|
| no key | add `disable-model-invocation: true` | no change |
| `false` or another falsy value | replace with `true` | no change |
| `true` | no change | no change |

Nothing else in the file changes. The exact bytes outside that one line stay as they are,
including the end-of-line style, a BOM, and the file mode.

Every directory `remove.patterns` names is deleted, with everything inside it. That list is
the only way this tool deletes anything, and it has four limits:

- **One plain path per entry.** No globs: a wildcard is a config error and the daemon does not
  start. A trailing slash is fine.
- **`SKILL.md` inside the directory is required.** A directory without one is left alone with
  a warning, so a mistyped parent path cannot take a project with it. It is also what keeps a
  directory safe while an installer is still writing it.
- **A symlink is unlinked, not followed.** The link goes when the directory it points at holds
  a `SKILL.md`; the tree it names stays.
- **A fixed floor.** The home directory, a filesystem root, anything outside your home
  directory, and anything that holds the config or the log are refused, with an `ERROR` line
  naming the refusal.

It reacts to a file change within about a second, and sweeps the whole tree every thirty
minutes to repair anything a watcher missed, including a change made while the machine was
asleep. A removed directory that comes back, which is what an installer sync does, is deleted
again on the next pass.

## Install

```bash
go install github.com/yantonov/skill-model-deactivator/cmd/smd@latest
smd config create     # writes ~/.skill-deactivator.yaml
```

The created file names two example skills, `foo-bar`, and one example directory,
`foo-bar-old`, because only you can name the ones on your machine: replace them, then run
`smd config show` and `smd serve --once --dry-run`. The example removal directory holds no
`SKILL.md`, so a fresh config deletes nothing.

Starting it at login is your own process configuration; the tool writes no unit file,
plist, or scheduled task.

## Use

```bash
smd config create         # write the default config, once
smd config show           # the effective config, both paths
smd config validate       # static checks, no writes
smd serve --once --dry-run  # show the diff and the deletions, write nothing
smd serve --once            # apply both lists and exit
smd log                   # last 10 log lines, --lines N for more
smd help                  # paths, commands, options
smd version               # build version, Go version, platform
```

Config is YAML at `~/.skill-deactivator.yaml`, the same path on Windows, Linux, and
macOS, with no flag to move it. YAML is what lets the file carry `#` comments: a list of skill
paths is where a reader asks why a path is there. Quote every path, because an unquoted `~` is
null and an unquoted `true` is a boolean, and the tool refuses either rather than dropping it.

A `deactivate` pattern may use either separator, so a copied Windows path works unchanged.
`debounce` and `rescan_interval` are optional: a missing key takes the default, so the file only
has to hold one of the two lists.

Log lines go to stdout, and to `smd.log` in the state directory as well, so both work:

```bash
smd serve                 # watch it live
smd serve | grep ERROR    # filter live
smd log --follow          # tail the file instead
```

The file rotates at 1 MiB. stderr carries command failures only, never log lines.

`serve` reads the config once. After an edit, restart it, or use `smd serve --once`. A config
written before this version named a top-level `patterns` key; that key is now `deactivate`, and
an old file is reported as an unknown key rather than guessed at, so move the list under
`deactivate` when you upgrade.

## Licence

Apache License 2.0, Copyright 2026 Yury Antonov. See [`LICENSE`](LICENSE).

## What it does not do

- It does not edit descriptions, bodies, or any other frontmatter key.
- It does not repair broken frontmatter. The daemon reports a file it cannot parse and
  leaves it alone.
- It does not install or update skills. It deletes a skill only when you name its directory in
  `remove`.
- It touches only the paths you list. The daemon reads nothing else on disk.

## Design

The daemon is a reconciler: one pure function turns a file plus the config into new bytes
and an action, and a single loop applies it. That gives idempotency, safety against its own
watcher events, and recovery after a crash or a sleep, with no state machine.

Full design, including the measured differences between how Pi and Claude Code parse the
key: [`docs/spec.md`](docs/spec.md).
