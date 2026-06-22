# AGENTS.md

Runtime guidance for AI agents and automation using `git-worktreeinclude`.

## What this tool does

`git-worktreeinclude apply` copies ignored files (e.g. `.env`, local tool
caches) from a source worktree into the current worktree, limited to paths
listed in the **target** worktree's `.worktreeinclude`. It never overwrites
tracked files, never deletes, and never overwrites differing files unless
`--force` is given.

## Invariants (always follow)

- **Drive by exit code.** `0` success · `1` internal · `2` usage · `3` conflict
  · `4` environment. Do not parse prose to decide success.
- **Default output is JSON when stdout is not a TTY.** In a pipeline you can
  omit `--output` and still get JSON. Be explicit with `--output json` /
  `--output ndjson` / `--output human` when it matters.
- **Preview first.** Run `apply --dry-run` before a real apply; the plan is
  identical except copies show `status: "planned"` and the summary uses
  `copy_planned` instead of `copied`.
- **Resolve conflicts deliberately.** Exit `3` means a target file differs.
  Re-run with `--force` only after confirming the overwrite is intended.
- **Errors are structured in machine modes.** On failure, a JSON error envelope
  goes to **stderr** (`{"error":{"exit_code","kind","message"}}`); stdout stays
  reserved for result data.
- **Narrow the payload** with `--fields op,path,status` when you only need some
  action fields, and use `--output ndjson` to stream large result sets.

## Discover the interface at runtime

```sh
git-worktreeinclude schema        # machine-readable flags, types, exit codes, result shape
```

## Common workflows

Apply right after creating a worktree:

```sh
git worktree add ../feature -b feature
git -C ../feature worktreeinclude apply --output json   # evaluate by exit code
```

Pass include patterns inline (no file needed) via stdin:

```sh
printf '.env\n.env.local\n' | git-worktreeinclude apply --include - --dry-run --output json
```

Stream actions, only the path field:

```sh
git-worktreeinclude apply --output ndjson --fields path
```

## Auth / environment

No authentication. The tool shells out to `git` and honors inherited
`GIT_DIR` / `GIT_WORK_TREE` / `GIT_COMMON_DIR` / `core.excludesFile` for target
discovery — it works headless with no interactive prompts.

## Developer commands

- Format: `make fmt`
- Run tests: `make test`
- Run full checks: `make ci`
