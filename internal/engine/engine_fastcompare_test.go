package engine

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/satococoa/git-worktreeinclude/internal/exitcode"
)

// A fixed instant with a non-zero sub-second part, so the stat fast path is
// eligible, and one with no sub-second part, so it is not.
var (
	subSecondMtime   = time.Unix(1_700_000_000, 123_456_789)
	wholeSecondMtime = time.Unix(1_700_000_000, 0)
)

func writeWithMtime(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	writeFile(t, path, content)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if !info.ModTime().Equal(mtime) {
		t.Skipf("filesystem does not keep nanosecond mtimes: set %v, got %v", mtime, info.ModTime())
	}
}

func TestFilesSameStatFastPath(t *testing.T) {
	cases := []struct {
		name       string
		srcContent string
		dstContent string
		srcMtime   time.Time
		dstMtime   time.Time
		want       bool
	}{
		{
			// Pins the accepted tradeoff: equal size and nanosecond mtime
			// count as "same" even though the bytes differ.
			name:       "equal size and nanosecond mtime, different content",
			srcContent: "AAAA", dstContent: "BBBB",
			srcMtime: subSecondMtime, dstMtime: subSecondMtime,
			want: true,
		},
		{
			name:       "mtimes 1ns apart, identical content",
			srcContent: "AAAA", dstContent: "AAAA",
			srcMtime: subSecondMtime, dstMtime: subSecondMtime.Add(time.Nanosecond),
			want: true,
		},
		{
			name:       "mtimes 1ns apart, different content",
			srcContent: "AAAA", dstContent: "BBBB",
			srcMtime: subSecondMtime, dstMtime: subSecondMtime.Add(time.Nanosecond),
			want: false,
		},
		{
			// Whole-second mtimes on both sides (SOURCE_DATE_EPOCH, normalised
			// installs, coarse filesystems) carry too little information to
			// skip the hash.
			name:       "equal whole-second mtimes, different content",
			srcContent: "AAAA", dstContent: "BBBB",
			srcMtime: wholeSecondMtime, dstMtime: wholeSecondMtime,
			want: false,
		},
		{
			name:       "equal whole-second mtimes, identical content",
			srcContent: "AAAA", dstContent: "AAAA",
			srcMtime: wholeSecondMtime, dstMtime: wholeSecondMtime,
			want: true,
		},
		{
			name:       "different size, equal nanosecond mtime",
			srcContent: "AAAA", dstContent: "AAAAA",
			srcMtime: subSecondMtime, dstMtime: subSecondMtime,
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "src")
			dst := filepath.Join(dir, "dst")
			writeWithMtime(t, src, tc.srcContent, tc.srcMtime)
			writeWithMtime(t, dst, tc.dstContent, tc.dstMtime)

			got, err := filesSame(src, dst)
			if err != nil {
				t.Fatalf("filesSame: %v", err)
			}
			if got != tc.want {
				t.Fatalf("filesSame = %v, want %v", got, tc.want)
			}
		})
	}
}

// fastPathFixture gives .env at source and target the same size and the same
// nanosecond mtime, but different bytes.
func fastPathFixture(t *testing.T) engineFixture {
	t.Helper()
	fx := setupEngineFixture(t)
	writeWithMtime(t, filepath.Join(fx.root, ".env"), "SOURCE_ENV\n", subSecondMtime)
	writeWithMtime(t, filepath.Join(fx.wt, ".env"), "TARGET_ENV\n", subSecondMtime)
	return fx
}

func TestEngineApplyEqualStatDifferentContentIsSame(t *testing.T) {
	fx := fastPathFixture(t)

	res, code, err := NewEngine().Apply(context.Background(), fx.wt, ApplyOptions{
		From:    "auto",
		Include: testIncludeFile,
	})
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("Apply exit code = %d, want %d (no conflict reported)", code, exitcode.OK)
	}
	if action := findAction(t, res.Actions, ".env"); action.Op != "skip" || action.Status != "same" {
		t.Fatalf("expected .env skipped as same, got %+v", action)
	}
	if res.Summary.Conflicts != 0 {
		t.Fatalf("expected no conflicts, got %+v", res.Summary)
	}
}

func TestEngineApplyForceKeepsEqualStatDifferentContent(t *testing.T) {
	fx := fastPathFixture(t)

	res, code, err := NewEngine().Apply(context.Background(), fx.wt, ApplyOptions{
		From:    "auto",
		Include: testIncludeFile,
		Force:   true,
	})
	if err != nil {
		t.Fatalf("Apply --force returned error: %v", err)
	}
	if code != exitcode.OK {
		t.Fatalf("Apply --force exit code = %d, want %d", code, exitcode.OK)
	}
	if action := findAction(t, res.Actions, ".env"); action.Op != "skip" || action.Status != "same" {
		t.Fatalf("expected .env skipped as same under --force, got %+v", action)
	}
	got, err := os.ReadFile(filepath.Join(fx.wt, ".env"))
	if err != nil {
		t.Fatalf("read target .env: %v", err)
	}
	if string(got) != "TARGET_ENV\n" {
		t.Fatalf("stale target .env must not be overwritten under --force, got %q", got)
	}
}

func TestEngineApplyWholeSecondMtimeStillReportsConflict(t *testing.T) {
	fx := setupEngineFixture(t)
	writeWithMtime(t, filepath.Join(fx.root, ".env"), "SOURCE_ENV\n", wholeSecondMtime)
	writeWithMtime(t, filepath.Join(fx.wt, ".env"), "TARGET_ENV\n", wholeSecondMtime)

	res, code, err := NewEngine().Apply(context.Background(), fx.wt, ApplyOptions{
		From:    "auto",
		Include: testIncludeFile,
	})
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if code != exitcode.Conflict {
		t.Fatalf("Apply exit code = %d, want %d", code, exitcode.Conflict)
	}
	if action := findAction(t, res.Actions, ".env"); action.Op != "conflict" {
		t.Fatalf("expected .env conflict, got %+v", action)
	}
}

func TestEngineApplyTargetSymlinkWithEqualStatIsConflict(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink behavior and permissions vary on Windows")
	}
	fx := setupEngineFixture(t)
	writeWithMtime(t, filepath.Join(fx.root, ".env"), "SOURCE_ENV\n", subSecondMtime)
	// The symlink's target has the same size, mtime and bytes as the source.
	other := filepath.Join(t.TempDir(), "elsewhere")
	writeWithMtime(t, other, "SOURCE_ENV\n", subSecondMtime)
	if err := os.Symlink(other, filepath.Join(fx.wt, ".env")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	res, code, err := NewEngine().Apply(context.Background(), fx.wt, ApplyOptions{
		From:    "auto",
		Include: testIncludeFile,
	})
	if err != nil {
		t.Fatalf("Apply returned error: %v", err)
	}
	if code != exitcode.Conflict {
		t.Fatalf("Apply exit code = %d, want %d", code, exitcode.Conflict)
	}
	if action := findAction(t, res.Actions, ".env"); action.Op != "conflict" {
		t.Fatalf("expected .env conflict for a symlink at the target, got %+v", action)
	}
}

// On darwin, copyFileAtomic clones with clonefile, which keeps the source's
// nanosecond mtime, so a re-run over that copy takes the stat fast path.
func TestCopyFileAtomicKeepsSourceMtimeOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only darwin's clonefile keeps the source mtime")
	}
	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "dst.txt")
	writeWithMtime(t, src, "SOURCE_ENV\n", subSecondMtime)

	probe := filepath.Join(root, "probe.txt")
	if err := cloneFile(src, probe); err != nil {
		t.Skipf("copy-on-write clone unsupported on this filesystem: %v", err)
	}

	if err := copyFileAtomic(root, src, dst, 0o600); err != nil {
		t.Fatalf("copyFileAtomic: %v", err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat dst: %v", err)
	}
	if !info.ModTime().Equal(subSecondMtime) {
		t.Fatalf("dst mtime = %v, want source mtime %v", info.ModTime(), subSecondMtime)
	}
}
