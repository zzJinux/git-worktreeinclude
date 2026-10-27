package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCloneFileProducesIndependentCopy(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "dst.txt")

	original := []byte("hello cow")
	if err := os.WriteFile(src, original, 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	if err := cloneFile(src, dst); err != nil {
		t.Skipf("copy-on-write clone unsupported on this filesystem: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	if string(got) != string(original) {
		t.Fatalf("dst content mismatch: %q", got)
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
}

func TestCloneFileMissingSourceLeavesNoDst(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "dst.txt")

	if err := cloneFile(filepath.Join(root, "missing.txt"), dst); err == nil {
		t.Fatalf("expected error cloning missing source")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("dst should not exist after failed clone, stat err = %v", err)
	}
}
