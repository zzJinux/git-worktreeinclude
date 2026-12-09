package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseWorktreePorcelainZ(t *testing.T) {
	data := []byte("worktree /repo/main\x00HEAD deadbeef\x00branch refs/heads/main\x00\x00worktree /repo/wt\x00HEAD cafebabe\x00branch refs/heads/feature\x00\x00")

	entries, err := parseWorktreePorcelainZ(data)
	if err != nil {
		t.Fatalf("parseWorktreePorcelainZ failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if entries[0].Path != "/repo/main" {
		t.Fatalf("unexpected first path: %s", entries[0].Path)
	}
	if entries[0].Bare {
		t.Fatalf("first entry should not be bare")
	}
}

func TestNormalizeRepoPath(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "normal", in: ".env", want: ".env"},
		{name: "clean", in: "./foo/../bar/.env", want: "bar/.env"},
		{name: "absolute", in: "/etc/passwd", wantErr: true},
		{name: "traversal", in: "../secret", wantErr: true},
		{name: "empty", in: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeRepoPath(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("want %q, got %q", tt.want, got)
			}
		})
	}
}

func TestNormalizeRepoPathBackslashBehavior(t *testing.T) {
	got, err := normalizeRepoPath(`dir\file.txt`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if runtime.GOOS == "windows" {
		if got != "dir/file.txt" {
			t.Fatalf("expected slash-normalized path on Windows, got %q", got)
		}
		return
	}

	if got != `dir\file.txt` {
		t.Fatalf("expected backslash to remain a literal character on non-Windows, got %q", got)
	}
}

func TestSecureJoinRejectsTraversal(t *testing.T) {
	root := t.TempDir()

	if _, err := secureJoin(root, "../oops"); err == nil {
		t.Fatalf("expected traversal error")
	}
	got, err := secureJoin(root, "a/b.txt")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if filepath.Dir(got) != filepath.Join(root, "a") {
		t.Fatalf("unexpected joined path: %s", got)
	}
}

func TestFilesSame(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	c := filepath.Join(dir, "c.txt")

	if err := os.WriteFile(a, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write a: %v", err)
	}
	if err := os.WriteFile(b, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write b: %v", err)
	}
	if err := os.WriteFile(c, []byte("world"), 0o644); err != nil {
		t.Fatalf("write c: %v", err)
	}
	// Filesystems with coarse timestamp ticks can give a and c the same
	// mtime, which the stat fast path would accept as "same". Move c away.
	if err := os.Chtimes(c, time.Unix(1_600_000_000, 1), time.Unix(1_600_000_000, 1)); err != nil {
		t.Fatalf("chtimes c: %v", err)
	}

	same, err := filesSame(a, b)
	if err != nil {
		t.Fatalf("filesSame(a,b): %v", err)
	}
	if !same {
		t.Fatalf("expected same files")
	}

	same, err = filesSame(a, c)
	if err != nil {
		t.Fatalf("filesSame(a,c): %v", err)
	}
	if same {
		t.Fatalf("expected different files")
	}
}

func TestCountPatternsSupportsLongLine(t *testing.T) {
	longLine := strings.Repeat("a", 70*1024)
	content := "# comment\n\n" + longLine + "\n"

	count := countPatterns([]byte(content))
	if count != 1 {
		t.Fatalf("expected count 1, got %d", count)
	}
}

func TestEnsurePathWithinRootBoundaries(t *testing.T) {
	root := t.TempDir()

	inside := filepath.Join(root, "sub", ".worktreeinclude")
	if err := os.MkdirAll(filepath.Dir(inside), 0o755); err != nil {
		t.Fatalf("mkdir inside: %v", err)
	}
	if err := os.WriteFile(inside, []byte(".env\n"), 0o644); err != nil {
		t.Fatalf("write inside include: %v", err)
	}

	if err := ensurePathWithinRoot(root, inside); err != nil {
		t.Fatalf("inside path should be allowed, got error: %v", err)
	}

	// Guard against naive prefix checks such as /repo vs /repo2.
	outsideSibling := root + "2"
	if err := ensurePathWithinRoot(root, outsideSibling); err == nil {
		t.Fatalf("outside sibling path should be rejected")
	}
}

func TestEnsurePathWithinRootRejectsSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on Windows")
	}

	root := t.TempDir()
	outside := t.TempDir()

	link := filepath.Join(root, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	escaped := filepath.Join(link, ".worktreeinclude")
	if err := os.WriteFile(filepath.Join(outside, ".worktreeinclude"), []byte(".env\n"), 0o644); err != nil {
		t.Fatalf("write outside include: %v", err)
	}

	if err := ensurePathWithinRoot(root, escaped); err == nil {
		t.Fatalf("symlink escape path should be rejected")
	}
}

func TestCopyFileAtomicProducesIndependentCopy(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "sub", "dst.txt")

	original := []byte("hello cow")
	if err := os.WriteFile(src, original, 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	if err := copyFileAtomic(root, src, dst, 0o640); err != nil {
		t.Fatalf("copyFileAtomic: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	if string(got) != string(original) {
		t.Fatalf("dst content mismatch: %q", got)
	}

	info, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat dst: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o640 {
			t.Fatalf("expected perm 0640, got %o", perm)
		}
	}

	if err := os.WriteFile(src, []byte("MUTATED"), 0o600); err != nil {
		t.Fatalf("rewrite src: %v", err)
	}
	after, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("re-read dst: %v", err)
	}
	if string(after) != string(original) {
		t.Fatalf("dst changed after src mutation: %q", after)
	}

	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		t.Fatalf("readdir parent: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".git-worktreeinclude-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestCopyFileAtomicOverwritesExisting(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "dst.txt")

	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatalf("write dst: %v", err)
	}

	if err := copyFileAtomic(root, src, dst, 0o600); err != nil {
		t.Fatalf("copyFileAtomic: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	if string(got) != "new" {
		t.Fatalf("dst not overwritten, got %q", got)
	}
}

func TestCopyFileAtomicCleansTempOnError(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "sub", "dst.txt")

	if err := copyFileAtomic(root, filepath.Join(root, "missing.txt"), dst, 0o600); err == nil {
		t.Fatalf("expected error copying missing source")
	}

	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("dst should not exist after failed copy, stat err = %v", err)
	}

	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		t.Fatalf("readdir parent: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".git-worktreeinclude-") {
			t.Fatalf("leftover temp file after error: %s", e.Name())
		}
	}
}
