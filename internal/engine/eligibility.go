package engine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/satococoa/git-worktreeinclude/internal/exitcode"
	"github.com/satococoa/git-worktreeinclude/internal/gitexec"
)

// DST-as-source-of-truth eligibility.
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
// copied, regardless of patterns/ignored/tracked status. The hard rule
// applies to the canonical name only; users who pick a different file via
// --include (e.g. ".alt-include") opt out of this protection and rely on
// ordinary eligibility (typically: the include file is tracked at DST and
// therefore filtered out by listTrackedAtDST).
const selfExcludedPath = ".worktreeinclude"

func (e *Engine) enumerateSRCUniverse(ctx context.Context, srcRoot string) ([]string, error) {
	out, err := e.git.Run(ctx, srcRoot, "ls-files", "-z", "-c", "-o")
	if err != nil {
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to list SRC working tree files", Err: err}
	}
	paths, err := parseNULPaths(out)
	if err != nil {
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to parse SRC file list", Err: err}
	}
	return paths, nil
}

func (e *Engine) checkIgnoredAtDST(ctx context.Context, dstRoot string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out, err := e.git.RunWithStdin(
		ctx, dstRoot, buildNULPayload(paths),
		"check-ignore", "--no-index", "--stdin", "-z",
	)
	if err != nil {
		if gitexec.ExitCode(err) == 1 {
			return nil, nil
		}
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to evaluate DST gitignore", Err: err}
	}
	return parseNULPaths(out)
}

// matchAgainstInclude returns the subset of paths matched by the patterns in
// includePath (DST/.worktreeinclude). Implemented via the scratch-repo trick:
// a throwaway repo whose .gitignore is a copy of includePath, then queried
// with `git check-ignore --no-index --stdin -z`. Reusing git's matcher gives
// full gitignore-syntax fidelity (`!`, anchors, `**`, comments) at zero new
// dependency cost.
func (e *Engine) matchAgainstInclude(ctx context.Context, includePath string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}

	includeBody, err := os.ReadFile(includePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to read include file", Err: err}
	}

	tmp, err := os.MkdirTemp("", "wtinc-match-")
	if err != nil {
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to create scratch dir", Err: err}
	}
	defer func() {
		_ = os.RemoveAll(tmp)
	}()

	// Use --template= to suppress init.templateDir (and any info/exclude or
	// hooks it would otherwise copy in). core.excludesFile is overridden
	// after init too, and the check-ignore call strips command-scoped Git
	// config so inherited `git -c core.excludesFile=...` cannot behave like
	// extra include patterns.
	if _, err := e.git.Run(ctx, tmp, "init", "-q", "--template="); err != nil {
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to initialize scratch repo", Err: err}
	}
	if _, err := e.git.Run(ctx, tmp, "config", "--local", "core.excludesFile", ""); err != nil {
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to configure scratch repo", Err: err}
	}
	if err := os.WriteFile(filepath.Join(tmp, ".gitignore"), includeBody, 0o644); err != nil {
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to seed scratch .gitignore", Err: err}
	}

	out, err := e.git.RunWithStdinIsolatedConfig(
		ctx, tmp, buildNULPayload(paths),
		"check-ignore", "--no-index", "--stdin", "-z",
	)
	if err != nil {
		if gitexec.ExitCode(err) == 1 {
			return nil, nil
		}
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to evaluate .worktreeinclude patterns", Err: err}
	}
	return parseNULPaths(out)
}

func (e *Engine) listTrackedAtDST(ctx context.Context, dstRoot string) ([]string, error) {
	out, err := e.git.Run(ctx, dstRoot, "ls-files", "-z")
	if err != nil {
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to list DST tracked files", Err: err}
	}
	return parseNULPaths(out)
}

func (e *Engine) computeEligible(ctx context.Context, srcRoot, dstRoot, includePath string) ([]string, error) {
	universe, err := e.enumerateSRCUniverse(ctx, srcRoot)
	if err != nil {
		return nil, err
	}

	// Augment with literal-looking paths from the include file so that DST
	// can still report "eligible but missing at SRC" when a user pins a
	// concrete path that does not exist in SRC's working tree.
	literals, err := literalPathsFromInclude(includePath)
	if err != nil {
		return nil, err
	}
	universe = unionPaths(universe, literals)
	if len(universe) == 0 {
		return nil, nil
	}

	// Order matters for cost: wi_dst is bounded by the (typically small)
	// include pattern set, while gi_dst walks DST's full gitignore stack.
	// Match against the include first, then only feed survivors to the
	// gitignore check.
	wi, err := e.matchAgainstInclude(ctx, includePath, universe)
	if err != nil {
		return nil, err
	}
	if len(wi) == 0 {
		return nil, nil
	}
	gi, err := e.checkIgnoredAtDST(ctx, dstRoot, wi)
	if err != nil {
		return nil, err
	}
	tracked, err := e.listTrackedAtDST(ctx, dstRoot)
	if err != nil {
		return nil, err
	}

	eligible := intersectPaths(gi, wi)
	eligible = subtractPaths(eligible, tracked)
	eligible = subtractPaths(eligible, []string{selfExcludedPath})
	sort.Strings(eligible)
	return eligible, nil
}

// literalPathsFromInclude returns plain (non-pattern) paths listed in the
// include file. The result is best-effort: it lets the engine report
// "eligible but missing at SRC" for paths a user pinned literally that do
// not yet exist in SRC's working tree.
//
// Lines that the lexical heuristic cannot safely reduce to a single concrete
// path (globs, character classes, negations, directory patterns, gitignore
// backslash escapes) are skipped — those paths will still be matched via
// check-ignore against the SRC-enumerated universe when the underlying file
// exists, and silently dropped when it does not.
func literalPathsFromInclude(includePath string) ([]string, error) {
	f, err := os.Open(includePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to read include file", Err: err}
	}
	defer func() {
		_ = f.Close()
	}()

	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	out := make([]string, 0)
	for s.Scan() {
		raw := s.Text()
		// Reject any line with trailing whitespace before trimming: gitignore
		// treats unescaped trailing spaces as part of the pattern (rare, but
		// the heuristic must err on "skip" rather than misinterpret).
		if raw != strings.TrimRight(raw, " \t") {
			continue
		}
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		// Backslash is gitignore's escape character; safe literalization would
		// require a full unescape pass. Skip rather than emit a wrong path.
		if strings.ContainsAny(line, "*?[\\") {
			continue
		}
		if strings.HasSuffix(line, "/") {
			continue
		}
		line = strings.TrimPrefix(line, "/")
		norm, err := normalizeRepoPath(line)
		if err != nil {
			continue
		}
		out = append(out, norm)
	}
	if err := s.Err(); err != nil {
		return nil, &CLIError{Code: exitcode.Env, Msg: "failed to parse include file", Err: err}
	}
	return out, nil
}

func unionPaths(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, p := range a {
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, p := range b {
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func subtractPaths(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	exclude := make(map[string]struct{}, len(b))
	for _, p := range b {
		exclude[p] = struct{}{}
	}
	out := make([]string, 0, len(a))
	for _, p := range a {
		if _, ok := exclude[p]; ok {
			continue
		}
		out = append(out, p)
	}
	return out
}

func buildNULPayload(paths []string) []byte {
	var buf bytes.Buffer
	for _, p := range paths {
		buf.WriteString(p)
		buf.WriteByte(0)
	}
	return buf.Bytes()
}
