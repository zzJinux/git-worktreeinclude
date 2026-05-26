package engine

// Tests in this file lock down the DST-as-source-of-truth semantics:
//
//   eligible := (DST/.worktreeinclude matches ∩ DST/.gitignore-ignored) − DST-tracked − {.worktreeinclude}
//
// SRC is treated as an arbitrary working tree that supplies file contents
// for paths that DST's rules deem eligible. SRC's .worktreeinclude and
// SRC's .gitignore are ignored by the engine.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/satococoa/git-worktreeinclude/internal/exitcode"
)

// dstFixture is a SRC/DST pair from the same repo where the test can freely
// rewrite either side's .worktreeinclude and .gitignore without those edits
// being entangled with the initial commit.
//
// Layout:
//
//	base/
//	  src/   — main worktree, initial commit only contains README.md
//	  dst/   — feature worktree
//
// Neither .gitignore nor .worktreeinclude is committed; tests create them
// per scenario in whichever side(s) they care about.
type dstFixture struct {
	src string
	dst string
}

func setupDSTFixture(t *testing.T) dstFixture {
	t.Helper()

	base := t.TempDir()
	src := filepath.Join(base, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}

	runGit(t, src, "init", "-q")
	runGit(t, src, "config", "user.name", "Test User")
	runGit(t, src, "config", "user.email", "test@example.com")
	runGit(t, src, "branch", "-M", "main")

	writeFile(t, filepath.Join(src, "README.md"), "tracked\n")
	runGit(t, src, "add", "README.md")
	runGit(t, src, "commit", "-q", "-m", "init")

	dst := filepath.Join(base, "dst")
	runGit(t, src, "worktree", "add", "-q", dst, "-b", "feature")

	return dstFixture{src: src, dst: dst}
}

// applyFromSrc runs Apply against the DST fixture, passing SRC explicitly via
// --from so the test does not depend on auto-selection order.
func (fx dstFixture) applyFromSrc(t *testing.T, opts ApplyOptions) (Result, int, error) {
	t.Helper()
	opts.From = fx.src
	if opts.Include == "" {
		opts.Include = ".worktreeinclude"
	}
	return NewEngine().Apply(context.Background(), fx.dst, opts)
}

// --- DST .worktreeinclude is SoT (SRC's is ignored) ---------------------------

func TestDSTSemantics_DSTWorktreeincludeIsSoT(t *testing.T) {
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.src, ".gitignore"), ".env\n.env.local\n")
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".env\n.env.local\n")

	// SRC lists .env only; DST lists .env.local only. New semantics use DST.
	writeFile(t, filepath.Join(fx.src, ".worktreeinclude"), ".env\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), ".env.local\n")

	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")
	writeFile(t, filepath.Join(fx.src, ".env.local"), "LOCAL\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}

	if _, err := os.Stat(filepath.Join(fx.dst, ".env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".env should NOT be copied (only in SRC's include); stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(fx.dst, ".env.local")); err != nil {
		t.Fatalf(".env.local should be copied (in DST's include); stat err=%v", err)
	}
}

// --- DST .gitignore is SoT for the ignored filter -----------------------------

func TestDSTSemantics_PathIgnoredOnlyAtSRCIsNotCopied(t *testing.T) {
	fx := setupDSTFixture(t)

	// SRC ignores .env; DST does not. Both .worktreeinclude files list .env.
	writeFile(t, filepath.Join(fx.src, ".gitignore"), ".env\n")
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), "")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), ".env\n")
	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if _, err := os.Stat(filepath.Join(fx.dst, ".env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".env not gitignored at DST → must not be copied; stat err=%v", err)
	}
	if res.Summary.Copied != 0 {
		t.Fatalf("expected Copied=0, got %+v", res.Summary)
	}
}

func TestDSTSemantics_PathIgnoredOnlyAtDSTIsCopied(t *testing.T) {
	fx := setupDSTFixture(t)

	// DST ignores .secret; SRC does not. DST .worktreeinclude lists .secret.
	// File exists in SRC as a plain untracked file (no SRC .gitignore entry).
	writeFile(t, filepath.Join(fx.src, ".gitignore"), "")
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".secret\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), ".secret\n")
	writeFile(t, filepath.Join(fx.src, ".secret"), "SECRET\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	got, err := os.ReadFile(filepath.Join(fx.dst, ".secret"))
	if err != nil {
		t.Fatalf("read copied .secret: %v", err)
	}
	if string(got) != "SECRET\n" {
		t.Fatalf("unexpected .secret content: %q", got)
	}
	if res.Summary.Copied != 1 {
		t.Fatalf("expected Copied=1, got %+v", res.Summary)
	}
}

// --- SRC can be an arbitrary working tree -------------------------------------

func TestDSTSemantics_TrackedAtSRCIsCopiedWhenEligibleAtDST(t *testing.T) {
	// SRC is treated as a random working tree: its tracked/untracked
	// distinction does NOT gate copying. Eligibility is decided purely at DST.
	fx := setupDSTFixture(t)

	// At SRC: notes.txt is a tracked file (committed on main).
	writeFile(t, filepath.Join(fx.src, "notes.txt"), "FROM_SRC\n")
	runGit(t, fx.src, "add", "notes.txt")
	runGit(t, fx.src, "commit", "-q", "-m", "add notes")

	// At DST: working tree is still on its own feature branch which does NOT
	// have notes.txt. DST ignores notes.txt and includes it.
	if _, err := os.Stat(filepath.Join(fx.dst, "notes.txt")); err == nil {
		// Defensive: if branches share the commit, drop it from DST's worktree.
		_ = os.Remove(filepath.Join(fx.dst, "notes.txt"))
	}
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), "notes.txt\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), "notes.txt\n")

	// Skip if notes.txt is tracked at DST (would be subtracted by tracked-set).
	if out := runGit(t, fx.dst, "ls-files", "--", "notes.txt"); out != "" {
		t.Skip("notes.txt is tracked at DST in this branch layout; tracked-at-DST is covered by another test")
	}

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	got, err := os.ReadFile(filepath.Join(fx.dst, "notes.txt"))
	if err != nil {
		t.Fatalf("read copied notes.txt: %v", err)
	}
	if string(got) != "FROM_SRC\n" {
		t.Fatalf("unexpected content: %q", got)
	}
}

func TestDSTSemantics_TrackedAtDSTIsExcluded(t *testing.T) {
	fx := setupDSTFixture(t)

	// README.md is tracked at DST (committed during fixture setup).
	// Even if DST .worktreeinclude lists it AND DST .gitignore "ignores" it,
	// a tracked file must never be touched.
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), "README.md\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), "README.md\n")

	// SRC has a divergent README.md content; we must not see it appear at DST.
	writeFile(t, filepath.Join(fx.src, "README.md"), "MUTATED_SRC\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}

	got, err := os.ReadFile(filepath.Join(fx.dst, "README.md"))
	if err != nil {
		t.Fatalf("read DST README.md: %v", err)
	}
	if string(got) == "MUTATED_SRC\n" {
		t.Fatalf("tracked-at-DST file must not be overwritten, but content matched SRC")
	}
	for _, a := range res.Actions {
		if a.Path == "README.md" && a.Op == "copy" {
			t.Fatalf("tracked-at-DST file should not appear as copy action: %+v", a)
		}
	}
}

// --- Hard rule: .worktreeinclude is never copied -----------------------------

func TestDSTSemantics_WorktreeincludeItselfNeverCopied(t *testing.T) {
	fx := setupDSTFixture(t)

	// Set things up so that, by pattern matching alone, .worktreeinclude
	// would otherwise be eligible at DST: it is gitignored at DST and listed
	// in DST/.worktreeinclude. The hard rule must still exclude it.
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".worktreeinclude\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), ".worktreeinclude\n")
	writeFile(t, filepath.Join(fx.src, ".worktreeinclude"), "SRC_CONTENT\n")

	dstBefore, err := os.ReadFile(filepath.Join(fx.dst, ".worktreeinclude"))
	if err != nil {
		t.Fatalf("read DST .worktreeinclude before: %v", err)
	}

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}

	dstAfter, err := os.ReadFile(filepath.Join(fx.dst, ".worktreeinclude"))
	if err != nil {
		t.Fatalf("read DST .worktreeinclude after: %v", err)
	}
	if string(dstAfter) != string(dstBefore) {
		t.Fatalf(".worktreeinclude must never be copied; content changed: before=%q after=%q", dstBefore, dstAfter)
	}
	for _, a := range res.Actions {
		if a.Path == ".worktreeinclude" && a.Op == "copy" {
			t.Fatalf("should never see a copy action for .worktreeinclude: %+v", a)
		}
	}
}

func TestDSTSemantics_CustomIncludeFileIsNotSelfExcluded(t *testing.T) {
	// The hard rule applies specifically to ".worktreeinclude". If the user
	// chose a different include file via --include, that custom file is
	// governed by ordinary eligibility (and is typically tracked, hence
	// excluded — but not by the hard rule).
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".alt-include\n.env\n")
	writeFile(t, filepath.Join(fx.dst, ".alt-include"), ".env\n")
	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{Include: ".alt-include"})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if _, err := os.Stat(filepath.Join(fx.dst, ".env")); err != nil {
		t.Fatalf(".env should have been copied via .alt-include; stat err=%v", err)
	}
}

// --- Include file location semantics ------------------------------------------

func TestDSTSemantics_IncludeResolvedAtDSTNotSRC(t *testing.T) {
	fx := setupDSTFixture(t)

	// Only DST has the include file; SRC has none.
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".env\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), ".env\n")
	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if !res.IncludeFound {
		t.Fatalf("expected IncludeFound=true (DST has .worktreeinclude)")
	}
	if res.IncludeOrigin != IncludeOriginTarget {
		t.Fatalf("expected target include origin, got %q", res.IncludeOrigin)
	}
	if _, err := os.Stat(filepath.Join(fx.dst, ".env")); err != nil {
		t.Fatalf(".env should be copied; stat err=%v", err)
	}
}

func TestDSTSemantics_NoopWhenDSTIncludeMissingEvenIfSRCHasOne(t *testing.T) {
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.src, ".gitignore"), ".env\n")
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".env\n")

	// SRC has an include file; DST does not.
	writeFile(t, filepath.Join(fx.src, ".worktreeinclude"), ".env\n")
	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if res.IncludeFound {
		t.Fatalf("expected IncludeFound=false when DST/.worktreeinclude missing")
	}
	if res.IncludeMissingHint != IncludeMissingHintTargetMissingSourceExists {
		t.Fatalf("expected target-missing-source-exists hint, got %q", res.IncludeMissingHint)
	}
	if res.SourceIncludePath == "" {
		t.Fatalf("expected SourceIncludePath to point at SRC's include file")
	}
	if res.Summary.Matched != 0 || res.Summary.Copied != 0 || len(res.Actions) != 0 {
		t.Fatalf("expected no-op summary, got %+v actions=%v", res.Summary, res.Actions)
	}
	if _, err := os.Stat(filepath.Join(fx.dst, ".env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".env must not be copied when DST/.worktreeinclude is missing; stat err=%v", err)
	}
}

func TestDSTSemantics_IncludeAbsolutePathMustBeWithinDST(t *testing.T) {
	fx := setupDSTFixture(t)

	// An absolute --include pointing outside DST root is rejected (it used
	// to be checked against SRC root; under new semantics it is checked
	// against DST root).
	outside := filepath.Join(filepath.Dir(fx.dst), "outside.include")
	writeFile(t, outside, ".env\n")

	_, code, err := fx.applyFromSrc(t, ApplyOptions{Include: outside})
	if err == nil {
		t.Fatalf("expected error for include outside DST repository root")
	}
	if code != exitcode.Env {
		t.Fatalf("exit code = %d, want %d", code, exitcode.Env)
	}
}

func TestDSTSemantics_IncludeAbsolutePathInsideSRCButOutsideDSTRejected(t *testing.T) {
	// A path inside SRC's worktree (a sibling directory in the same repo)
	// is still outside DST's worktree, so it must be rejected.
	fx := setupDSTFixture(t)

	insideSRC := filepath.Join(fx.src, ".worktreeinclude")
	writeFile(t, insideSRC, ".env\n")

	_, code, err := fx.applyFromSrc(t, ApplyOptions{Include: insideSRC})
	if err == nil {
		t.Fatalf("expected error: SRC-side path is outside DST root")
	}
	if code != exitcode.Env {
		t.Fatalf("exit code = %d, want %d", code, exitcode.Env)
	}
}

// --- Pattern semantics flow through DST's .worktreeinclude --------------------

func TestDSTSemantics_NegationInDSTIncludeIsHonored(t *testing.T) {
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".env\n.env.local\n")
	// Include everything matching .env*, except .env.local.
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), ".env*\n!.env.local\n")

	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")
	writeFile(t, filepath.Join(fx.src, ".env.local"), "LOCAL\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if _, err := os.Stat(filepath.Join(fx.dst, ".env")); err != nil {
		t.Fatalf(".env should be copied; stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(fx.dst, ".env.local")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".env.local should be excluded by negation; stat err=%v", err)
	}
}

func TestDSTSemantics_SkipsMissingSourceFiles(t *testing.T) {
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".env\n.env.local\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), ".env\n.env.local\n")

	// Only one of the two referenced files exists at SRC.
	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if res.Summary.Copied != 1 {
		t.Fatalf("expected Copied=1, got %+v", res.Summary)
	}
	if res.Summary.SkippedMissingSrc != 1 {
		t.Fatalf("expected SkippedMissingSrc=1 for .env.local, got %+v", res.Summary)
	}
}

// --- Subdirectories and the DST gitignore stack -------------------------------

func TestDSTSemantics_SubdirectoryPathIsEligible(t *testing.T) {
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.dst, ".gitignore"), "secrets/\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), "secrets/api.key\n")

	if err := os.MkdirAll(filepath.Join(fx.src, "secrets"), 0o755); err != nil {
		t.Fatalf("mkdir SRC secrets: %v", err)
	}
	writeFile(t, filepath.Join(fx.src, "secrets", "api.key"), "KEY\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	got, err := os.ReadFile(filepath.Join(fx.dst, "secrets", "api.key"))
	if err != nil {
		t.Fatalf("read DST secrets/api.key: %v", err)
	}
	if string(got) != "KEY\n" {
		t.Fatalf("unexpected content: %q", got)
	}
}

func TestDSTSemantics_NestedDSTGitignoreParticipatesInIgnoreFilter(t *testing.T) {
	fx := setupDSTFixture(t)

	// Root .gitignore at DST does NOT mention build.log; the nested one does.
	// The implementation must defer to git's full gitignore stack at DST.
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), "")
	if err := os.MkdirAll(filepath.Join(fx.dst, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir DST sub: %v", err)
	}
	writeFile(t, filepath.Join(fx.dst, "sub", ".gitignore"), "build.log\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), "sub/build.log\n")

	if err := os.MkdirAll(filepath.Join(fx.src, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir SRC sub: %v", err)
	}
	writeFile(t, filepath.Join(fx.src, "sub", "build.log"), "LOG\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if _, err := os.Stat(filepath.Join(fx.dst, "sub", "build.log")); err != nil {
		t.Fatalf("nested-gitignore-ignored file should be copied; stat err=%v", err)
	}
}

func TestDSTSemantics_DirectoryIgnorePatternCoversFilesInside(t *testing.T) {
	fx := setupDSTFixture(t)

	// node_modules/ at DST ignores everything inside; .worktreeinclude opts
	// in a specific nested file.
	writeFile(t, filepath.Join(fx.dst, ".gitignore"), "node_modules/\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), "node_modules/.bin/local-tool\n")

	if err := os.MkdirAll(filepath.Join(fx.src, "node_modules", ".bin"), 0o755); err != nil {
		t.Fatalf("mkdir SRC node_modules/.bin: %v", err)
	}
	writeFile(t, filepath.Join(fx.src, "node_modules", ".bin", "local-tool"), "BIN\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	got, err := os.ReadFile(filepath.Join(fx.dst, "node_modules", ".bin", "local-tool"))
	if err != nil {
		t.Fatalf("read DST node_modules/.bin/local-tool: %v", err)
	}
	if string(got) != "BIN\n" {
		t.Fatalf("unexpected content: %q", got)
	}
}

// --- Hard-rule corners and include-file edge cases ----------------------------

func TestDSTSemantics_HardRuleAppliesEvenWhenIncludeIsCustom(t *testing.T) {
	// The hard rule excludes the literal path ".worktreeinclude" unconditionally,
	// even when the user picked a different file via --include.
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".worktreeinclude\n.env\n")
	// Custom include opts BOTH .env and .worktreeinclude.
	writeFile(t, filepath.Join(fx.dst, ".alt-include"), ".worktreeinclude\n.env\n")

	// DST .worktreeinclude exists with distinct content; must not be touched.
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), "DST_VALUE\n")
	writeFile(t, filepath.Join(fx.src, ".worktreeinclude"), "SRC_VALUE\n")
	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{Include: ".alt-include"})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}

	got, err := os.ReadFile(filepath.Join(fx.dst, ".worktreeinclude"))
	if err != nil {
		t.Fatalf("read DST .worktreeinclude: %v", err)
	}
	if string(got) != "DST_VALUE\n" {
		t.Fatalf(".worktreeinclude must never be copied even with custom --include; got %q", got)
	}
	// .env should still have been copied normally.
	if _, err := os.Stat(filepath.Join(fx.dst, ".env")); err != nil {
		t.Fatalf(".env should still be copied; stat err=%v", err)
	}
}

func TestDSTSemantics_EmptyIncludeIsFoundButNoop(t *testing.T) {
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".env\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), "")
	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if !res.IncludeFound {
		t.Fatalf("expected IncludeFound=true for empty include file")
	}
	if res.Summary.Matched != 0 || res.Summary.Copied != 0 {
		t.Fatalf("expected no matches for empty include, got %+v", res.Summary)
	}
	if _, err := os.Stat(filepath.Join(fx.dst, ".env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".env should not be copied with empty include; stat err=%v", err)
	}
}

func TestDSTSemantics_CustomIncludeInDSTSubdirectory(t *testing.T) {
	// --include should be resolved relative to DST root, including subdir paths.
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".env\n")
	if err := os.MkdirAll(filepath.Join(fx.dst, "tools"), 0o755); err != nil {
		t.Fatalf("mkdir DST tools: %v", err)
	}
	writeFile(t, filepath.Join(fx.dst, "tools", "myinclude"), ".env\n")
	writeFile(t, filepath.Join(fx.src, ".env"), "ENV\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{Include: "tools/myinclude"})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if !res.IncludeFound {
		t.Fatalf("expected IncludeFound=true via subdir --include")
	}
	if _, err := os.Stat(filepath.Join(fx.dst, ".env")); err != nil {
		t.Fatalf(".env should be copied; stat err=%v", err)
	}
}

// --- Copy-phase behavior under new fixture ------------------------------------
// These guard that the new eligibility computation feeds into the existing
// copy-phase logic (conflict, --force) the same way as today.

func TestDSTSemantics_ConflictAndForce(t *testing.T) {
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".env\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), ".env\n")
	writeFile(t, filepath.Join(fx.src, ".env"), "FROM_SRC\n")
	writeFile(t, filepath.Join(fx.dst, ".env"), "DST_PRESERVED\n")

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.Conflict {
		t.Fatalf("expected Conflict exit code, got %d (result=%+v)", code, res)
	}
	got, err := os.ReadFile(filepath.Join(fx.dst, ".env"))
	if err != nil {
		t.Fatalf("read DST .env: %v", err)
	}
	if string(got) != "DST_PRESERVED\n" {
		t.Fatalf("DST must be unchanged on conflict, got %q", got)
	}

	res, code, err = fx.applyFromSrc(t, ApplyOptions{Force: true})
	if err != nil {
		t.Fatalf("Apply --force error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("expected OK with --force, got %d (result=%+v)", code, res)
	}
	got, err = os.ReadFile(filepath.Join(fx.dst, ".env"))
	if err != nil {
		t.Fatalf("read DST .env after --force: %v", err)
	}
	if string(got) != "FROM_SRC\n" {
		t.Fatalf("expected DST overwritten with --force, got %q", got)
	}
}

// --- Symlinks at SRC remain skipped under new semantics ----------------------

func TestDSTSemantics_SymlinkAtSRCSkipped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink behavior varies on Windows")
	}
	fx := setupDSTFixture(t)

	writeFile(t, filepath.Join(fx.dst, ".gitignore"), ".env\n")
	writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), ".env\n")

	target := filepath.Join(fx.src, "real.txt")
	writeFile(t, target, "REAL\n")
	if err := os.Symlink(target, filepath.Join(fx.src, ".env")); err != nil {
		t.Fatalf("symlink SRC .env: %v", err)
	}

	res, code, err := fx.applyFromSrc(t, ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("exit code = %d, want %d (result=%+v)", code, exitcode.OK, res)
	}
	if res.Summary.Copied != 0 {
		t.Fatalf("symlink at SRC should not be copied, got %+v", res.Summary)
	}
	if _, err := os.Lstat(filepath.Join(fx.dst, ".env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("SRC symlink should not produce a DST file; stat err=%v", err)
	}
}
