# git-worktreeinclude

`git-worktreeinclude` safely copies ignored files from a source worktree when they are listed in the current target worktree's `.worktreeinclude`.

## Quickstart

### Install (Homebrew)

```sh
brew tap satococoa/tap
brew install satococoa/tap/git-worktreeinclude
```

### Build

```sh
go build -o git-worktreeinclude ./cmd/git-worktreeinclude
```

To use the Git extension form (`git worktreeinclude ...`), place `git-worktreeinclude` on your `PATH`.

Subcommands are explicit. Use `git-worktreeinclude apply ...`.

### Apply

```sh
git-worktreeinclude apply
```

Or via Git extension:

```sh
git worktreeinclude apply
```

## `.worktreeinclude` semantics

- Place `.worktreeinclude` at the **target** worktree root (the worktree you run the command in).
- Format is gitignore-compatible (`#` comments, blank lines, `!` negation, `/` anchors, `**`, etc.).
- `.worktreeinclude` may be tracked, untracked, or ignored; if the file exists in the target worktree, it is used.
- Actual sync target is the intersection of:
  - Paths matching the target's `.worktreeinclude`
  - Paths the target's gitignore stack classifies as ignored
- Files tracked at the target are never overwritten. The source worktree is treated as a plain working tree that supplies file contents; its own `.gitignore` / `.worktreeinclude` are not consulted.
- The literal path `.worktreeinclude` is never copied, even if it would otherwise match.

Example for a typical app repo with local env, editor settings, and tool-specific cache:

```gitignore
.env
.env.local
!.env.example

.vscode/settings.json
.mise.local.toml
turbo/.cache/
```

## Commands

### `git-worktreeinclude --version`

Print the installed version.

```sh
git-worktreeinclude --version
git-worktreeinclude -v
```

### `git-worktreeinclude apply`

Uses the current worktree as target and copies from source worktree.

```sh
git-worktreeinclude apply [--from auto|<path>] [--include <path>|-] [--output human|json|ndjson] [--fields <list>] [--dry-run] [--force] [--json] [--quiet] [--verbose]
```

- `--from`: `auto` (default) chooses the first non-bare worktree from `git worktree list --porcelain -z` (typically the main worktree)
- `--include`: include file path (default: `.worktreeinclude`)
  - relative path: resolved from target worktree root only
  - absolute path: must be inside target worktree root
  - `-`: read include patterns from stdin (gitignore syntax), no file required
- `--output`: output mode — `human`, `json`, or `ndjson`. **Defaults to `json` when stdout is not a TTY** (e.g. in a pipeline) and `human` on an interactive terminal.
- `--fields`: comma-separated subset of action fields to emit in JSON/NDJSON (`op`, `path`, `status`); requires a machine output mode
- `--dry-run`: plan only, make no changes
  - use `--dry-run --verbose` when you want diagnostics about source/target selection, include file resolution, and planned actions
  - in dry-run mode, the human-readable summary uses `copy_planned=` instead of `copied=`, and the JSON summary uses `"copy_planned"` instead of `"copied"`
- `--force`: overwrite differing target files
- `--json`: shorthand for `--output json`
- `--quiet`: suppress human-readable output (human mode only)
- `--verbose`: print additional details (human mode only), including a `SCAN scope:` line that says which part of the source working tree was enumerated
  - when every positive include pattern starts with a literal directory (for example `/config/*.env` or `apps/web/.env.local`), only those directories are listed; any other pattern, or more directories than fit safely on one `git ls-files` command line, means the whole source working tree is listed
  - the result is the same either way; scoping only saves time on large trees the patterns cannot reach

Safe defaults:

- Copies prefer copy-on-write (APFS `clonefile` on macOS, `FICLONE` reflink on Linux) and fall back to a regular copy when the filesystem does not support it
- Never overwrites files tracked at the target
- Never deletes files
- Never overwrites by default (differences become conflicts, exit code `3`)
- Missing target `.worktreeinclude` is a no-op success (exit code `0`)

How "same" is decided when the target file already exists:

- Both sides must be regular files of the same size. A different size, or a directory or symlink at the target, is a difference.
- If both mtimes are equal at nanosecond precision and at least one has a non-zero sub-second part, the files count as the same without being read. Copy-on-write copies keep the source's nanosecond mtime, so re-running `apply` over unchanged copies costs a stat comparison.
- Otherwise both files are compared by SHA-256. This includes files whose mtimes are equal whole seconds on both sides (for example, reproducible builds stamped with `SOURCE_DATE_EPOCH`).
- Accepted tradeoff: content that differs but has equal size and mtime counts as "same", which loses the conflict report, and under `--force` the stale file is not overwritten.
  - The realistic way to hit it is the coarse-tick case. File timestamps advance in clock ticks (on Linux usually one jiffy, 1–10 ms), so a nanosecond mtime is not unique. Two ways follow:
    - The source file is rewritten with the same size within the tick of its previous write. It keeps the mtime that an earlier copy-on-write copy in the target already carries, and that stale copy counts as the same.
    - The source and target files are written independently, with the same size, within one tick (for example by a script that creates both). They get equal mtimes, and the conflict goes unreported.
  - Writes in different ticks get different mtimes and are compared by content as usual.

### `git-worktreeinclude schema`

Print a machine-readable description of the CLI for runtime introspection:
flags and their types, exit codes, output modes, selectable fields, value
enums, and the result/error shapes. Agents can call this instead of parsing
`--help` prose.

```sh
git-worktreeinclude schema
```

## JSON output

`apply --output json` (or `--json`, or any non-TTY invocation) emits a single JSON object to stdout.

Normal execution (`apply --json`):

```json
{
  "dry_run": false,
  "from": "/abs/path/source",
  "to": "/abs/path/target",
  "include_file": ".worktreeinclude",
  "summary": {
    "matched": 12,
    "copied": 8,
    "skipped_same": 3,
    "skipped_missing_src": 1,
    "conflicts": 0,
    "errors": 0
  },
  "actions": [
    {"op": "copy", "path": ".env", "status": "done"},
    {"op": "skip", "path": ".mise.local.toml", "status": "same"},
    {"op": "conflict", "path": ".vscode/settings.json", "status": "diff"}
  ]
}
```

Dry-run mode (`apply --dry-run --json`):

```json
{
  "dry_run": true,
  "from": "/abs/path/source",
  "to": "/abs/path/target",
  "include_file": ".worktreeinclude",
  "summary": {
    "matched": 12,
    "copy_planned": 8,
    "skipped_same": 3,
    "skipped_missing_src": 1,
    "conflicts": 0,
    "errors": 0
  },
  "actions": [
    {"op": "copy", "path": ".env", "status": "planned"},
    {"op": "skip", "path": ".mise.local.toml", "status": "same"},
    {"op": "conflict", "path": ".vscode/settings.json", "status": "diff"}
  ]
}
```

- `"dry_run": true` indicates no files were written
- In dry-run mode `"copy_planned"` is used instead of `"copied"` in the summary (they are mutually exclusive)
- `path` is repo-root relative and slash-separated
- File contents and secrets are never output

### Field selection

Trim the per-action payload with `--fields` (machine modes only):

```sh
git-worktreeinclude apply --output json --fields path,op
```

### NDJSON streaming

`--output ndjson` emits one JSON record per line — a `meta` record, one
`action` record per file, then a `summary` record — so large result sets can be
processed without buffering the whole `actions` array. Every record carries a
`"type"` discriminator:

```jsonl
{"type":"meta","dry_run":true,"from":"/abs/source","to":"/abs/target","include_file":".worktreeinclude"}
{"type":"action","op":"copy","path":".env","status":"planned"}
{"type":"summary","summary":{"matched":1,"copy_planned":1,"skipped_same":0,"skipped_missing_src":0,"conflicts":0,"errors":0}}
```

### Error envelope

In a machine output mode, failures print a structured error to **stderr**
(stdout stays reserved for result data) and the process exits with the matching
code:

```json
{"error": {"exit_code": 4, "kind": "environment", "message": "not inside a git repository: ..."}}
```

`kind` is one of `internal`, `usage`, `conflict`, `environment`, `error`.

### Schema introspection

Discover flags, types, exit codes, enums, and the result shape at runtime:

```sh
git-worktreeinclude schema
```

## External tool integration

Run this immediately after creating a worktree:

```sh
git worktree add <path> -b <branch>
git -C <path> worktreeinclude apply --output json
```

- Evaluate success by exit code
- Use JSON `summary` and `actions` for details

## Exit codes

- `0`: success
- `1`: internal error
- `2`: argument/usage error
- `3`: conflict (`apply`) or unknown help topic
- `4`: environment/prerequisite error

## Troubleshooting

- `not inside a git repository`: run from a Git repository
- `source and target are not from the same repository`: verify `--from` points to the same repo worktree
- conflict exit: use `--force` or resolve target differences first
- no-op due to missing include: verify `.worktreeinclude` exists in the target worktree (the one you run the command in)
- if the include file only exists in the source worktree, `apply --verbose` prints a hint with the source path so you can copy or symlink it into the target

## Development

```sh
make fmt
make check-fmt
make vet
make lint
make test
make test-race
make ci
```

CI runs on pull requests and pushes to `main` via GitHub Actions.
`golangci-lint` is used with its default configuration (no `.golangci.yml`).
`make lint` installs a pinned `golangci-lint` binary into `.cache/bin` on first run, so the first run needs network access to fetch the tool.

## License

MIT. See [LICENSE](LICENSE).
