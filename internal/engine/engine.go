package engine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/satococoa/git-worktreeinclude/internal/exitcode"
	"github.com/satococoa/git-worktreeinclude/internal/gitexec"
)

type Action struct {
	Op     string `json:"op"`
	Path   string `json:"path"`
	Status string `json:"status"`
}

type Summary struct {
	Matched           int `json:"matched"`
	Copied            int `json:"copied,omitempty"`
	CopyPlanned       int `json:"copy_planned,omitempty"`
	SkippedSame       int `json:"skipped_same"`
	SkippedMissingSrc int `json:"skipped_missing_src"`
	Conflicts         int `json:"conflicts"`
	Errors            int `json:"errors"`
}

type Result struct {
	DryRun      bool     `json:"dry_run"`
	From        string   `json:"from"`
	To          string   `json:"to"`
	IncludeFile string   `json:"include_file"`
	Summary     Summary  `json:"summary"`
	Actions     []Action `json:"actions"`

	// Non-JSON metadata for human-readable CLI output.
	ResolvedIncludePath string `json:"-"`
	IncludeFound        bool   `json:"-"`
	IncludeOrigin       string `json:"-"`
	IncludeMissingHint  string `json:"-"`
	TargetIncludePath   string `json:"-"`
	SourceIncludePath   string `json:"-"`
	PatternCount        int    `json:"-"`

	// Trace of the SRC enumeration, shown by `apply --verbose`: ScanScoped
	// reports whether it was limited to ScanPrefixes (literal directories
	// derived from the include patterns) instead of SRC's whole working tree.
	ScanScoped   bool     `json:"-"`
	ScanPrefixes []string `json:"-"`
}

type ApplyOptions struct {
	From    string
	Include string
	DryRun  bool
	Force   bool

	// IncludeStdin, when set, makes the engine read include patterns from
	// IncludeReader instead of from a file on disk. Callers set this when the
	// user passes `--include -`. IncludeReader must be non-nil in that case.
	IncludeStdin  bool
	IncludeReader io.Reader
}

type Engine struct {
	git *gitexec.Runner

	// forceFullScan disables scan scoping; tests use it as the reference
	// behaviour that scoping must reproduce.
	forceFullScan bool
}

type CLIError struct {
	Code int
	Msg  string
	Err  error
}

func (e *CLIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return e.Msg
	}
	if e.Msg == "" {
		return e.Err.Error()
	}
	return e.Msg + ": " + e.Err.Error()
}

func (e *CLIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func NewEngine() *Engine {
	return &Engine{git: gitexec.NewRunner()}
}

type prepared struct {
	targetRoot         string
	sourceRoot         string
	fromMode           string
	includeArg         string
	includePath        string
	includeFound       bool
	includeOrigin      string
	includeMissingHint string
	targetIncludePath  string
	sourceIncludePath  string
	patternCount       int
	matched            []string
	scan               scanScope
}

const (
	IncludeOriginTarget   = "target"
	IncludeOriginExplicit = "explicit"
	IncludeOriginStdin    = "stdin"

	IncludeMissingHintTargetMissing             = "target_missing"
	IncludeMissingHintTargetMissingSourceExists = "target_missing_source_exists"
)

func (e *Engine) Apply(ctx context.Context, cwd string, opts ApplyOptions) (Result, int, error) {
	prep, err := e.prepare(ctx, cwd, opts)
	if err != nil {
		return Result{}, errorCode(err), err
	}

	result, code := e.executePrepared(prep, opts.DryRun, opts.Force)
	return result, code, nil
}

// Env policy across git invocations:
//
//   - The very first call resolves the *target* worktree from the user's
//     environment via `git rev-parse --show-toplevel` against the user's cwd.
//     This call inherits the parent env so the user's GIT_DIR / GIT_WORK_TREE /
//     GIT_COMMON_DIR (and any other discovery overrides) take effect — the same
//     way plain `git status` would behave in their shell.
//   - Every subsequent call is bound to a concrete path (targetRoot or
//     sourceRoot) via `-C <path>` with redirecting GIT_* vars stripped. Once a
//     root has been chosen, no inherited env can swing it elsewhere.
//   - Config-affecting env (GIT_CONFIG_*, etc.) is always preserved so
//     `ls-files --exclude-standard` honors the user's `core.excludesFile`
//     overrides.

func (e *Engine) executePrepared(prep prepared, dryRun, force bool) (Result, int) {
	result := Result{
		DryRun:              dryRun,
		From:                prep.sourceRoot,
		To:                  prep.targetRoot,
		IncludeFile:         prep.includeArg,
		ResolvedIncludePath: prep.includePath,
		IncludeFound:        prep.includeFound,
		IncludeOrigin:       prep.includeOrigin,
		IncludeMissingHint:  prep.includeMissingHint,
		TargetIncludePath:   prep.targetIncludePath,
		SourceIncludePath:   prep.sourceIncludePath,
		PatternCount:        prep.patternCount,
		ScanScoped:          prep.scan.scoped,
		ScanPrefixes:        prep.scan.prefixes,
		Summary: Summary{
			Matched: len(prep.matched),
		},
		Actions: make([]Action, 0, len(prep.matched)),
	}

	if !prep.includeFound {
		return result, exitcode.OK
	}

	executeCopies := !dryRun
	for _, rel := range prep.matched {
		srcPath, err := secureJoin(prep.sourceRoot, rel)
		if err != nil {
			result.Actions = append(result.Actions, Action{Op: "skip", Path: rel, Status: "error"})
			result.Summary.Errors++
			continue
		}
		dstPath, err := secureJoin(prep.targetRoot, rel)
		if err != nil {
			result.Actions = append(result.Actions, Action{Op: "skip", Path: rel, Status: "error"})
			result.Summary.Errors++
			continue
		}

		srcInfo, err := os.Lstat(srcPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				result.Actions = append(result.Actions, Action{Op: "skip", Path: rel, Status: "missing_src"})
				result.Summary.SkippedMissingSrc++
				continue
			}
			result.Actions = append(result.Actions, Action{Op: "skip", Path: rel, Status: "error"})
			result.Summary.Errors++
			continue
		}

		if srcInfo.Mode()&os.ModeSymlink != 0 {
			result.Actions = append(result.Actions, Action{Op: "skip", Path: rel, Status: "symlink"})
			result.Summary.SkippedMissingSrc++
			continue
		}
		if !srcInfo.Mode().IsRegular() {
			result.Actions = append(result.Actions, Action{Op: "skip", Path: rel, Status: "missing_src"})
			result.Summary.SkippedMissingSrc++
			continue
		}

		dstInfo, err := os.Lstat(dstPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			result.Actions = append(result.Actions, Action{Op: "skip", Path: rel, Status: "error"})
			result.Summary.Errors++
			continue
		}

		if errors.Is(err, os.ErrNotExist) {
			status := "planned"
			if executeCopies {
				if err := copyFileAtomic(prep.targetRoot, srcPath, dstPath, srcInfo.Mode().Perm()); err != nil {
					result.Actions = append(result.Actions, Action{Op: "copy", Path: rel, Status: "error"})
					result.Summary.Errors++
					continue
				}
				status = "done"
			}
			result.Actions = append(result.Actions, Action{Op: "copy", Path: rel, Status: status})
			if dryRun {
				result.Summary.CopyPlanned++
			} else {
				result.Summary.Copied++
			}
			continue
		}

		if dstInfo.IsDir() {
			result.Actions = append(result.Actions, Action{Op: "conflict", Path: rel, Status: "diff"})
			result.Summary.Conflicts++
			continue
		}

		if dstInfo.Mode()&os.ModeSymlink == 0 {
			same, err := filesSame(srcPath, dstPath)
			if err != nil {
				result.Actions = append(result.Actions, Action{Op: "skip", Path: rel, Status: "error"})
				result.Summary.Errors++
				continue
			}
			if same {
				result.Actions = append(result.Actions, Action{Op: "skip", Path: rel, Status: "same"})
				result.Summary.SkippedSame++
				continue
			}
		}

		if !force {
			result.Actions = append(result.Actions, Action{Op: "conflict", Path: rel, Status: "diff"})
			result.Summary.Conflicts++
			continue
		}

		status := "planned"
		if executeCopies {
			if err := copyFileAtomic(prep.targetRoot, srcPath, dstPath, srcInfo.Mode().Perm()); err != nil {
				result.Actions = append(result.Actions, Action{Op: "copy", Path: rel, Status: "error"})
				result.Summary.Errors++
				continue
			}
			status = "done"
		}
		result.Actions = append(result.Actions, Action{Op: "copy", Path: rel, Status: status})
		if dryRun {
			result.Summary.CopyPlanned++
		} else {
			result.Summary.Copied++
		}
	}

	if result.Summary.Errors > 0 {
		return result, exitcode.Internal
	}
	if result.Summary.Conflicts > 0 && !force {
		return result, exitcode.Conflict
	}
	return result, exitcode.OK
}

func (e *Engine) prepare(ctx context.Context, cwd string, opts ApplyOptions) (prepared, error) {
	targetRoot, err := e.discoverRepoRoot(ctx, cwd)
	if err != nil {
		return prepared{}, err
	}

	includeArg := opts.Include
	if includeArg == "" {
		includeArg = ".worktreeinclude"
	}

	fromMode := opts.From
	if fromMode == "" {
		fromMode = "auto"
	}

	sourceRoot, err := e.resolveSourceRoot(ctx, targetRoot, cwd, fromMode)
	if err != nil {
		return prepared{}, err
	}

	if err := e.assertSameRepository(ctx, targetRoot, sourceRoot); err != nil {
		return prepared{}, err
	}

	prep := prepared{
		targetRoot: targetRoot,
		sourceRoot: sourceRoot,
		fromMode:   fromMode,
		includeArg: includeArg,
	}

	if opts.IncludeStdin {
		return e.prepareFromStdin(ctx, prep, opts.IncludeReader)
	}

	// --include resolves at DST (the source of truth). Absolute paths must
	// also be inside DST root, never SRC.
	includePath := includeArg
	if !filepath.IsAbs(includePath) {
		includePath = filepath.Join(targetRoot, includePath)
		prep.includeOrigin = IncludeOriginTarget
	} else {
		prep.includeOrigin = IncludeOriginExplicit
	}

	includePath = filepath.Clean(includePath)
	if err := ensurePathWithinRoot(targetRoot, includePath); err != nil {
		return prepared{}, &CLIError{Code: exitcode.Env, Msg: "include path must be inside target repository root", Err: err}
	}
	prep.includePath = includePath
	prep.targetIncludePath = includePath

	info, err := os.Stat(includePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			prep.includeMissingHint = IncludeMissingHintTargetMissing
			// If the user kept their include file at SRC (the old DST-flipped
			// layout), surface that so they know where to move/copy it from.
			if prep.includeOrigin == IncludeOriginTarget {
				srcGuess := filepath.Clean(filepath.Join(sourceRoot, includeArg))
				if srcInfo, srcErr := os.Lstat(srcGuess); srcErr == nil && !srcInfo.IsDir() {
					prep.includeMissingHint = IncludeMissingHintTargetMissingSourceExists
					prep.sourceIncludePath = srcGuess
				}
			}
			return prep, nil
		}
		return prepared{}, &CLIError{Code: exitcode.Env, Msg: "failed to read include file", Err: err}
	}
	if info.IsDir() {
		return prepared{}, &CLIError{Code: exitcode.Env, Msg: "include path is a directory", Err: nil}
	}

	includeBody, err := os.ReadFile(includePath)
	if err != nil {
		return prepared{}, &CLIError{Code: exitcode.Env, Msg: "failed to read include file", Err: err}
	}

	return e.finalizePrepared(ctx, prep, includeBody)
}

// prepareFromStdin builds the prepared plan from include patterns read on
// stdin (`--include -`). The include is always "found" — an empty stream is a
// well-formed include with zero patterns, not a missing file — so there is no
// missing-include hint path here.
func (e *Engine) prepareFromStdin(ctx context.Context, prep prepared, r io.Reader) (prepared, error) {
	if r == nil {
		return prepared{}, &CLIError{Code: exitcode.Internal, Msg: "stdin reader is nil", Err: nil}
	}
	prep.includeOrigin = IncludeOriginStdin
	prep.includePath = "-"
	prep.targetIncludePath = "-"

	includeBody, err := io.ReadAll(io.LimitReader(r, maxStdinIncludeBytes+1))
	if err != nil {
		return prepared{}, &CLIError{Code: exitcode.Env, Msg: "failed to read include patterns from stdin", Err: err}
	}
	if len(includeBody) > maxStdinIncludeBytes {
		return prepared{}, &CLIError{Code: exitcode.Args, Msg: "stdin include input exceeds size limit", Err: nil}
	}

	return e.finalizePrepared(ctx, prep, includeBody)
}

// finalizePrepared completes a prepared plan from an in-memory include body,
// shared by the file and stdin paths.
func (e *Engine) finalizePrepared(ctx context.Context, prep prepared, includeBody []byte) (prepared, error) {
	prep.patternCount = countPatterns(includeBody)
	prep.includeFound = true

	matched, scan, err := e.computeEligible(ctx, prep.sourceRoot, prep.targetRoot, includeBody)
	if err != nil {
		return prepared{}, err
	}
	prep.matched = matched
	prep.scan = scan
	return prep, nil
}

// maxStdinIncludeBytes bounds how much include text the engine will read from
// stdin, defending against an unbounded or hostile stream. 4 MiB is far above
// any realistic .worktreeinclude.
const maxStdinIncludeBytes = 4 << 20

// discoverRepoRoot resolves the target worktree from the caller's environment.
// Unlike repoRoot, it inherits redirecting GIT_* vars so the user's GIT_DIR /
// GIT_WORK_TREE / GIT_COMMON_DIR (if any) take effect.
func (e *Engine) discoverRepoRoot(ctx context.Context, cwd string) (string, error) {
	root, err := e.git.RunInheritText(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", &CLIError{Code: exitcode.Env, Msg: "not inside a git repository", Err: err}
	}
	return root, nil
}

func (e *Engine) repoRoot(ctx context.Context, cwd string) (string, error) {
	root, err := e.git.RunText(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", &CLIError{Code: exitcode.Env, Msg: "not inside a git repository", Err: err}
	}
	return root, nil
}

func (e *Engine) resolveSourceRoot(ctx context.Context, targetRoot, cwd, from string) (string, error) {
	if from == "auto" {
		out, err := e.git.Run(ctx, targetRoot, "worktree", "list", "--porcelain", "-z")
		if err != nil {
			return "", &CLIError{Code: exitcode.Env, Msg: "failed to list worktrees", Err: err}
		}
		worktrees, err := parseWorktreePorcelainZ(out)
		if err != nil {
			return "", &CLIError{Code: exitcode.Env, Msg: "failed to parse worktree list", Err: err}
		}
		for _, wt := range worktrees {
			if wt.Bare {
				continue
			}
			if wt.Path == "" {
				continue
			}
			return filepath.Clean(wt.Path), nil
		}
		return "", &CLIError{Code: exitcode.Env, Msg: "no non-bare worktree found for --from auto", Err: nil}
	}

	sourcePath := from
	if !filepath.IsAbs(sourcePath) {
		sourcePath = filepath.Join(cwd, sourcePath)
	}
	sourcePath = filepath.Clean(sourcePath)

	sourceRoot, err := e.repoRoot(ctx, sourcePath)
	if err != nil {
		return "", &CLIError{Code: exitcode.Env, Msg: "invalid --from path", Err: err}
	}
	return sourceRoot, nil
}

func (e *Engine) assertSameRepository(ctx context.Context, targetRoot, sourceRoot string) error {
	targetCommon, err := e.git.RunText(ctx, targetRoot, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return &CLIError{Code: exitcode.Env, Msg: "failed to resolve target git common dir", Err: err}
	}
	sourceCommon, err := e.git.RunText(ctx, sourceRoot, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return &CLIError{Code: exitcode.Env, Msg: "failed to resolve source git common dir", Err: err}
	}

	if filepath.Clean(targetCommon) != filepath.Clean(sourceCommon) {
		return &CLIError{Code: exitcode.Env, Msg: "source and target are not from the same repository", Err: nil}
	}
	return nil
}

func countPatterns(includeBody []byte) int {
	s := bufio.NewScanner(bytes.NewReader(includeBody))
	s.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	count := 0
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		count++
	}
	return count
}

type worktreeEntry struct {
	Path string
	Bare bool
}

func parseWorktreePorcelainZ(out []byte) ([]worktreeEntry, error) {
	parts := bytes.Split(out, []byte{0})
	entries := make([]worktreeEntry, 0)
	current := worktreeEntry{}
	hasCurrent := false

	for _, raw := range parts {
		if len(raw) == 0 {
			if hasCurrent {
				entries = append(entries, current)
				current = worktreeEntry{}
				hasCurrent = false
			}
			continue
		}

		hasCurrent = true
		line := string(raw)
		switch {
		case strings.HasPrefix(line, "worktree "):
			current.Path = strings.TrimPrefix(line, "worktree ")
		case line == "bare":
			current.Bare = true
		}
	}

	if hasCurrent {
		entries = append(entries, current)
	}

	if len(entries) == 0 {
		return nil, fmt.Errorf("worktree list is empty")
	}
	return entries, nil
}

func parseNULPaths(out []byte) ([]string, error) {
	parts := bytes.Split(out, []byte{0})
	seen := make(map[string]struct{}, len(parts))
	paths := make([]string, 0, len(parts))
	for _, raw := range parts {
		if len(raw) == 0 {
			continue
		}
		norm, err := normalizeRepoPath(string(raw))
		if err != nil {
			return nil, err
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		paths = append(paths, norm)
	}
	return paths, nil
}

func normalizeRepoPath(raw string) (string, error) {
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("path contains NUL")
	}
	rel := raw
	if os.PathSeparator == '\\' {
		rel = strings.ReplaceAll(rel, "\\", "/")
	}
	rel = path.Clean(rel)
	rel = strings.TrimPrefix(rel, "./")
	if rel == "" || rel == "." {
		return "", fmt.Errorf("path is empty")
	}
	if strings.HasPrefix(rel, "/") || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("unsafe relative path: %s", raw)
	}
	return rel, nil
}

func secureJoin(root, rel string) (string, error) {
	norm, err := normalizeRepoPath(rel)
	if err != nil {
		return "", err
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(absRoot, filepath.FromSlash(norm))
	joined, err = filepath.Abs(joined)
	if err != nil {
		return "", err
	}

	if joined != absRoot && !strings.HasPrefix(joined, absRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes repository root: %s", rel)
	}
	return joined, nil
}

func intersectPaths(a, b []string) []string {
	set := make(map[string]struct{}, len(a))
	for _, p := range a {
		set[p] = struct{}{}
	}
	outSet := make(map[string]struct{})
	for _, p := range b {
		if _, ok := set[p]; ok {
			outSet[p] = struct{}{}
		}
	}
	out := make([]string, 0, len(outSet))
	for p := range outSet {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func filesSame(srcPath, dstPath string) (bool, error) {
	srcInfo, err := os.Stat(srcPath)
	if err != nil {
		return false, err
	}
	dstInfo, err := os.Stat(dstPath)
	if err != nil {
		return false, err
	}

	if !srcInfo.Mode().IsRegular() || !dstInfo.Mode().IsRegular() {
		return false, nil
	}
	if srcInfo.Size() != dstInfo.Size() {
		return false, nil
	}
	if statSame(srcInfo, dstInfo) {
		return true, nil
	}

	srcHash, err := hashFile(srcPath)
	if err != nil {
		return false, err
	}
	dstHash, err := hashFile(dstPath)
	if err != nil {
		return false, err
	}

	return bytes.Equal(srcHash[:], dstHash[:]), nil
}

// statSame reports whether two regular files of equal size can be taken as
// identical without hashing: their mtimes are equal at nanosecond precision,
// and at least one of them has a non-zero sub-second part. Copies made by
// clonefile (including cloneToTemp on darwin) or by FICLONE plus copystat
// keep the source's nanosecond mtime, so a re-run over unchanged copies skips
// both SHA-256 passes. cloneToTemp on Linux (FICLONE alone) and
// streamCopyAtomic give the copy a fresh mtime, so those copies keep hashing.
//
// Accepted tradeoff: content that differs but has equal size and mtime counts
// as "same", which loses the conflict report, and under --force the stale
// file is not overwritten.
//
// The coarse-tick case is the realistic way to get there. Kernels stamp
// mtimes from a clock that advances in ticks (on Linux usually the coarse
// clock, one jiffy of 1-10 ms), so the nanosecond field is non-zero but not
// unique. Two ways follow:
//   - a same-size rewrite of SRC within the tick of its previous write keeps
//     the mtime a clone at DST already carries, so the stale copy counts as
//     "same";
//   - SRC and DST written independently, with the same size, within one tick
//     (a script or test creating both) get equal mtimes, so a real conflict
//     goes unreported.
//
// Writes in different ticks get different mtimes and are compared by content.
//
// Whole-second mtimes on both sides always hash: reproducible builds
// (SOURCE_DATE_EPOCH), mtime-normalising installers and coarse filesystems
// stamp fixed whole-second times, so equality there says little.
func statSame(srcInfo, dstInfo os.FileInfo) bool {
	srcMtime := srcInfo.ModTime()
	// Equal instants have equal sub-second parts, so checking SRC's suffices.
	return srcMtime.Equal(dstInfo.ModTime()) && srcMtime.Nanosecond() != 0
}

func hashFile(filePath string) ([32]byte, error) {
	var zero [32]byte
	f, err := os.Open(filePath)
	if err != nil {
		return zero, err
	}
	defer func() {
		_ = f.Close()
	}()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return zero, err
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

func copyFileAtomic(targetRoot, srcPath, dstPath string, perm os.FileMode) error {
	parent := filepath.Dir(dstPath)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}

	if err := ensurePathWithinRoot(targetRoot, parent); err != nil {
		return err
	}

	if tmpName, err := cloneToTemp(parent, srcPath); err == nil {
		if err := finalizeTemp(tmpName, dstPath, perm); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
		return nil
	}

	return streamCopyAtomic(parent, srcPath, dstPath, perm)
}

func cloneToTemp(parent, srcPath string) (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	tmpName := filepath.Join(parent, ".git-worktreeinclude-clone-"+hex.EncodeToString(buf[:]))
	if err := cloneFile(srcPath, tmpName); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return tmpName, nil
}

func finalizeTemp(tmpName, dstPath string, perm os.FileMode) error {
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return os.Rename(tmpName, dstPath)
}

func streamCopyAtomic(parent, srcPath, dstPath string, perm os.FileMode) error {
	tmp, err := os.CreateTemp(parent, ".git-worktreeinclude-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = os.Remove(tmpName)
	}

	src, err := os.Open(srcPath)
	if err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}

	if _, err := io.Copy(tmp, src); err != nil {
		_ = src.Close()
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := src.Close(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}

	if err := os.Rename(tmpName, dstPath); err != nil {
		cleanup()
		return err
	}

	return nil
}

func ensurePathWithinRoot(root, candidate string) error {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	candAbs, err := filepath.Abs(candidate)
	if err != nil {
		return err
	}

	rootCanonical := rootAbs
	if realRoot, err := filepath.EvalSymlinks(rootAbs); err == nil {
		rootCanonical = realRoot
	}
	candCanonical := candAbs
	if realCand, err := filepath.EvalSymlinks(candAbs); err == nil {
		candCanonical = realCand
	}

	rel, err := filepath.Rel(rootCanonical, candCanonical)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("path escapes repository root")
	}

	if rel == "" || rel == "." {
		return nil
	}
	if strings.HasPrefix(rel, "."+string(os.PathSeparator)) {
		return nil
	}
	if filepath.IsAbs(rel) {
		return fmt.Errorf("path escapes repository root")
	}
	return nil
}

func errorCode(err error) int {
	var coded *CLIError
	if errors.As(err, &coded) {
		return coded.Code
	}
	return exitcode.Internal
}
