package engine

import (
	"bufio"
	"bytes"
	"context"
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
//
// The universe may be narrowed to the literal leading directories of DST's
// positive include patterns (see scanPrefixes): a path outside all of them
// is never in wi_dst, so the result is the same as for the full universe.

// selfExcludedPath is the literal repo-relative path that must never be
// copied, regardless of patterns/ignored/tracked status. The hard rule
// applies to the canonical name only; users who pick a different file via
// --include (e.g. ".alt-include") opt out of this protection and rely on
// ordinary eligibility (typically: the include file is tracked at DST and
// therefore filtered out by listTrackedAtDST).
const selfExcludedPath = ".worktreeinclude"

// scanScope records how the SRC universe was enumerated.
type scanScope struct {
	scoped   bool
	prefixes []string
}

// enumerateSRCUniverse lists SRC's working tree. When every positive include
// pattern has a literal leading directory (see scanPrefixes), and their
// pathspecs fit maxScopedPathspecBytes, only those directories are listed: a path outside all of them can never match a
// positive pattern, so it can never be eligible. This keeps large trees no
// pattern can reach (e.g. an ignored .venv) out of the scan.
func (e *Engine) enumerateSRCUniverse(ctx context.Context, srcRoot string, includeBody []byte) ([]string, scanScope, error) {
	args := []string{"ls-files", "-z", "-c", "-o"}
	var scope scanScope
	if !e.forceFullScan {
		if prefixes, ok := scanPrefixes(includeBody); ok && pathspecArgvBytes(prefixes) <= maxScopedPathspecBytes {
			scope = scanScope{scoped: true, prefixes: prefixes}
			if len(prefixes) == 0 {
				return nil, scope, nil
			}
			// icase regardless of DST's core.ignorecase: the include matcher
			// runs in a scratch repo whose case folding follows the temp
			// directory's filesystem, not DST's config. Folding here only
			// widens the universe, which is always safe.
			args = append(args, "--")
			for _, p := range prefixes {
				args = append(args, scopedPathspecMagic+p)
			}
		}
	}
	out, err := e.git.RunWithOwnPathspecs(ctx, srcRoot, args...)
	if err != nil {
		return nil, scanScope{}, &CLIError{Code: exitcode.Env, Msg: "failed to list SRC working tree files", Err: err}
	}
	paths, err := parseNULPaths(out)
	if err != nil {
		return nil, scanScope{}, &CLIError{Code: exitcode.Env, Msg: "failed to parse SRC file list", Err: err}
	}
	return paths, scope, nil
}

// maxScopedPathspecBytes caps the argv bytes the scoped scan's pathspecs may
// take. Above it the scan covers SRC's whole working tree instead: one
// pathspec per prefix could otherwise push the ls-files argv past ARG_MAX
// (1 MiB on macOS, environment included) and fail the whole apply. The cap
// leaves ample room for the environment, and an include file with this many
// distinct directories is far outside what scoping is meant to speed up.
const maxScopedPathspecBytes = 128 * 1024

const scopedPathspecMagic = ":(literal,icase)"

// pathspecArgvBytes is the argv space the scoped scan's pathspecs need,
// counting each argument's terminating NUL.
func pathspecArgvBytes(prefixes []string) int {
	n := 0
	for _, p := range prefixes {
		n += len(scopedPathspecMagic) + len(p) + 1
	}
	return n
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
// includeBody (the DST/.worktreeinclude contents). Implemented via the
// scratch-repo trick: a throwaway repo whose .gitignore is a copy of the
// include body, then queried with `git check-ignore --no-index --stdin -z`.
// Reusing git's matcher gives full gitignore-syntax fidelity (`!`, anchors,
// `**`, comments) at zero new dependency cost.
func (e *Engine) matchAgainstInclude(ctx context.Context, includeBody []byte, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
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

func (e *Engine) computeEligible(ctx context.Context, srcRoot, dstRoot string, includeBody []byte) ([]string, scanScope, error) {
	universe, scope, err := e.enumerateSRCUniverse(ctx, srcRoot, includeBody)
	if err != nil {
		return nil, scanScope{}, err
	}

	// Augment with literal-looking paths from the include file so that DST
	// can still report "eligible but missing at SRC" when a user pins a
	// concrete path that does not exist in SRC's working tree.
	literals := literalPathsFromInclude(includeBody)
	universe = unionPaths(universe, literals)
	if len(universe) == 0 {
		return nil, scope, nil
	}

	// Order matters for cost: wi_dst is bounded by the (typically small)
	// include pattern set, while gi_dst walks DST's full gitignore stack.
	// Match against the include first, then only feed survivors to the
	// gitignore check.
	wi, err := e.matchAgainstInclude(ctx, includeBody, universe)
	if err != nil {
		return nil, scanScope{}, err
	}
	if len(wi) == 0 {
		return nil, scope, nil
	}
	gi, err := e.checkIgnoredAtDST(ctx, dstRoot, wi)
	if err != nil {
		return nil, scanScope{}, err
	}
	tracked, err := e.listTrackedAtDST(ctx, dstRoot)
	if err != nil {
		return nil, scanScope{}, err
	}

	eligible := intersectPaths(gi, wi)
	eligible = subtractPaths(eligible, tracked)
	eligible = subtractPaths(eligible, []string{selfExcludedPath})
	sort.Strings(eligible)
	return eligible, scope, nil
}

// literalPathsFromInclude returns plain (non-pattern) paths listed in the
// include body. The result is best-effort: it lets the engine report
// "eligible but missing at SRC" for paths a user pinned literally that do
// not yet exist in SRC's working tree.
//
// Lines that the lexical heuristic cannot safely reduce to a single concrete
// path (globs, character classes, negations, directory patterns, gitignore
// backslash escapes) are skipped — those paths will still be matched via
// check-ignore against the SRC-enumerated universe when the underlying file
// exists, and silently dropped when it does not.
func literalPathsFromInclude(includeBody []byte) []string {
	s := bufio.NewScanner(bytes.NewReader(includeBody))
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
	return out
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

// scanPrefixes derives, from an include body, the literal directories that
// bound every path a positive pattern could match. ok=false means "scan
// SRC's whole working tree": some positive pattern has no fixed leading
// directory, or the line is unusual enough that a lexical reading could
// disagree with git's. Every doubt resolves to a full scan, because a
// missing prefix would silently shrink the eligible set.
//
// A non-nil empty result with ok=true means the body has no positive
// pattern, so nothing can be eligible through pattern matching.
//
// Negations are ignored: they only subtract from what positive patterns
// match, so they can never need a path outside the positive prefixes.
func scanPrefixes(includeBody []byte) (prefixes []string, ok bool) {
	if bytes.HasPrefix(includeBody, []byte("\xef\xbb\xbf")) {
		return nil, false
	}
	s := bufio.NewScanner(bytes.NewReader(includeBody))
	s.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	found := make([]string, 0)
	for s.Scan() {
		line := s.Text()
		if line == "" {
			continue
		}
		// Git decides comment and negation from the first byte, so
		// whitespace elsewhere on such a line does not matter here.
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		// Git keeps leading whitespace and strips only some trailing
		// whitespace; do not guess which.
		if line != strings.TrimSpace(line) {
			return nil, false
		}
		prefix, ok := patternPrefix(line)
		if !ok {
			return nil, false
		}
		found = append(found, prefix)
	}
	if s.Err() != nil {
		return nil, false
	}
	return collapsePrefixes(found), true
}

// patternPrefix returns the run of leading literal directory segments of an
// anchored positive pattern. The last segment is never part of the prefix,
// even when literal, because it may name a file.
func patternPrefix(pattern string) (string, bool) {
	// Under gitignore rules a pattern is anchored only by a slash other than
	// a sole trailing one; an unanchored pattern matches at any depth. Such
	// a pattern has no directory part left once the trailing slash and the
	// last segment are dropped, so it falls through to the n == 0 case.
	dirOnly := strings.TrimSuffix(pattern, "/")
	segments := strings.Split(strings.TrimPrefix(dirOnly, "/"), "/")
	segments = segments[:len(segments)-1]
	n := 0
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			// Not something git's matcher normalizes; and ".." would make
			// the pathspec point outside the repository.
			return "", false
		}
		if strings.ContainsAny(seg, "*?[\\") {
			break
		}
		n++
	}
	if n == 0 {
		return "", false
	}
	return strings.Join(segments[:n], "/"), true
}

// collapsePrefixes sorts and de-duplicates prefixes, dropping any prefix
// nested under another one.
func collapsePrefixes(prefixes []string) []string {
	sorted := append([]string(nil), prefixes...)
	sort.Strings(sorted)
	out := make([]string, 0, len(sorted))
	for _, p := range sorted {
		covered := false
		for _, q := range out {
			if p == q || strings.HasPrefix(p, q+"/") {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, p)
		}
	}
	return out
}
