package engine

import "context"

// Skeleton for DST-as-source-of-truth eligibility. Wired by a follow-up commit.
//
// Eligibility, expressed as a set equation over repo-relative paths:
//
//	eligible := (wi_dst ∩ gi_dst) − tracked_dst − {selfExcludedPath}
//
// where the universe of candidates comes from SRC's working tree:
//
//	universe    = files reachable in SRC's working tree (tracked + untracked,
//	              including SRC-ignored; .git/ excluded by git itself)
//	gi_dst      = { p ∈ universe : DST's gitignore stack would ignore p }
//	wi_dst      = { p ∈ universe : DST/.worktreeinclude patterns match p }
//	tracked_dst = paths git tracks at DST
//
// SRC's own .gitignore and .worktreeinclude are NOT consulted: SRC is just a
// content provider, DST is the source of truth for what is eligible.

// selfExcludedPath is the literal repo-relative path that must never be
// copied, regardless of patterns/ignored/tracked status. The hard rule keeps
// the include file itself from being clobbered between worktrees.
const selfExcludedPath = ".worktreeinclude"

// enumerateSRCUniverse returns repo-relative slash-separated candidate paths
// from SRC's working tree.
//
// AITODO: `git -C srcRoot ls-files -z -c -o` — tracked + untracked, no
// --exclude-standard (so SRC-ignored files are also part of the universe).
// Non-regular entries (symlinks, dirs, sockets) are filtered later at copy
// time via Lstat, as today.
func (e *Engine) enumerateSRCUniverse(ctx context.Context, srcRoot string) ([]string, error) {
	_ = ctx
	_ = srcRoot
	panic("not implemented")
}

// checkIgnoredAtDST returns the subset of paths DST's gitignore stack would
// treat as ignored, without requiring those paths to exist at DST.
//
// AITODO: `git -C dstRoot check-ignore --no-index --stdin -z` with paths fed
// NUL-separated on stdin. Exit code 1 means "no matches" — must not be
// treated as failure; exit >1 is a real error. Output is the matched subset,
// NUL-separated.
func (e *Engine) checkIgnoredAtDST(ctx context.Context, dstRoot string, paths []string) ([]string, error) {
	_ = ctx
	_ = dstRoot
	_ = paths
	panic("not implemented")
}

// matchAgainstInclude returns the subset of paths matched by the patterns in
// includePath (typically DST/.worktreeinclude). Implemented via the
// scratch-repo trick: a throwaway repo whose .gitignore is a copy of
// includePath, then queried with `git check-ignore --no-index --stdin -z`.
// Reusing git's matcher guarantees full gitignore-syntax fidelity (`!`,
// anchors, `**`, comments, etc.) at zero new-dep cost.
//
// AITODO:
//  1. tmp := os.MkdirTemp("", "wtinc-match-*"); defer os.RemoveAll(tmp)
//  2. git -C tmp init -q
//  3. copy includePath -> tmp/.gitignore (the patterns ARE gitignore syntax)
//  4. git -C tmp check-ignore --no-index --stdin -z < paths
//  5. return matched subset
func (e *Engine) matchAgainstInclude(ctx context.Context, includePath string, paths []string) ([]string, error) {
	_ = ctx
	_ = includePath
	_ = paths
	panic("not implemented")
}

// listTrackedAtDST returns paths git tracks at DST.
//
// AITODO: `git -C dstRoot ls-files -z`.
func (e *Engine) listTrackedAtDST(ctx context.Context, dstRoot string) ([]string, error) {
	_ = ctx
	_ = dstRoot
	panic("not implemented")
}

// computeEligible orchestrates the steps above and applies the hard rule.
// Returns repo-relative paths in deterministic (sorted) order.
//
// AITODO:
//
//	universe := enumerateSRCUniverse(ctx, srcRoot)
//	gi       := checkIgnoredAtDST(ctx, dstRoot, universe)
//	wi       := matchAgainstInclude(ctx, includePath, universe)
//	tracked  := listTrackedAtDST(ctx, dstRoot)
//	eligible := (intersect(gi, wi)) \ tracked \ {selfExcludedPath}
//	sort.Strings(eligible); return eligible
//
// Set operations should reuse intersectPaths-style helpers; consider
// extracting a subtractPaths helper.
func (e *Engine) computeEligible(ctx context.Context, srcRoot, dstRoot, includePath string) ([]string, error) {
	_ = ctx
	_ = srcRoot
	_ = dstRoot
	_ = includePath
	panic("not implemented")
}
