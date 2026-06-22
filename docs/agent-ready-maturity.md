# Agent-Ready CLI Maturity

Tracks how well `git-worktreeinclude` works as a tool for AI agents (not just humans).

Based on [You Need to Rewrite Your CLI for AI Agents](https://justin.poehnelt.com/posts/rewrite-your-cli-for-ai-agents/).

## Levels

The current level is the highest level where **all** items are satisfied.
Higher-level capabilities may already exist partially — track them under "What we have" regardless.

| Level | Name | What it means |
|-------|------|---------------|
| 0 | Human-only | Text output, interactive prompts, no structured I/O |
| 1 | Parseable | JSON output mode, structured error envelope, stderr/stdout separation |
| 2 | Hardened | Validates agent-typical bad input: path traversals, control chars, embedded query fragments, double-encoding |
| 3 | Discoverable | Runtime schema introspection (`schema`, `describe`, or `--help --json`); agents can learn the CLI without external docs |
| 4 | Composable | Field selection, pagination/NDJSON, raw JSON input for all parameters |
| 5 | Autonomous | Dry-run for mutations, response sanitization, agent-facing context files, non-interactive auth |

## Current Status: Level 5

All level gates are satisfied. `git-worktreeinclude` has a single mutating
command (`apply`) with a small, stable contract, so several level-4/5 items
(pagination cursors, response sanitization of untrusted remote content) are
satisfied trivially or are N/A — there is no remote API and no large list
endpoint. Remaining growth is breadth (MCP surface), not depth.

### What we have

- **JSON output mode** (`--output json`, default when stdout is not a TTY) — _Level 1_
- **NDJSON streaming** (`--output ndjson`: `meta` / `action` / `summary` records) — _Level 4_
- **stdout/stderr separation** (data on stdout; logs and errors on stderr) — _Level 1_
- **Structured error envelope** (`{"error":{"exit_code","kind","message"}}` on stderr in machine modes) — _Level 1_
- **Stable exit codes** (`0/1/2/3/4`, documented in `schema`) — _Level 1_
- **Path-traversal hardening** (`normalizeRepoPath`, `secureJoin`, `ensurePathWithinRoot`) — _Level 2_
- **Symlink-escape & boundary checks** (include file and copy targets sandboxed to the target root via `EvalSymlinks`) — _Level 2_
- **NUL / control-character rejection** in repo paths — _Level 2_
- **Runtime schema introspection** (`git-worktreeinclude schema`: flags, types, exit codes, enums, result shape, mutation flag) — _Level 3_
- **Field selection** (`--fields op,path,status`) — _Level 4_
- **Raw structured input via stdin** (`--include -` reads gitignore-syntax patterns; this *is* the payload schema, no flag fan-out) — _Level 4_
- **Dry-run for the mutating command** (`apply --dry-run`, identical plan, no writes) — _Level 5_
- **Non-overwriting safe defaults** (tracked files never touched; conflicts exit `3` unless `--force`) — _Level 5_
- **Agent-facing context file** (`AGENTS.md` with invariants and workflows) — _Level 5_
- **Non-interactive auth posture** (no auth; honors inherited `GIT_*` / `core.excludesFile`; no prompts) — _Level 5_

### What's next (breadth, not a level gate)

- [ ] MCP surface (stdio JSON-RPC) reusing the same `apply` contract as a typed tool
- [ ] Homebrew/install metadata so agents can treat the CLI as a native capability
- [ ] `--include @file` parity with `--include -` if a file-payload path is wanted alongside stdin
