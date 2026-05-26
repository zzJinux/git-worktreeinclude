package gitexec

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrimTrailingEOL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "lf", in: "value\n", want: "value"},
		{name: "crlf", in: "value\r\n", want: "value"},
		{name: "multiple lines", in: "a\n\n", want: "a"},
		{name: "preserve spaces", in: " value with spaces \n", want: " value with spaces "},
		{name: "preserve tabs", in: "\tvalue\t\n", want: "\tvalue\t"},
		{name: "no eol", in: "value", want: "value"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := trimTrailingEOL(tt.in)
			if got != tt.want {
				t.Fatalf("want %q, got %q", tt.want, got)
			}
		})
	}
}

func TestScrubRedirectingGitEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"GIT_DIR=/tmp/bad",
		"GIT_WORK_TREE=/tmp/tree",
		"GIT_COMMON_DIR=/tmp/common",
		"GIT_INDEX_FILE=/tmp/index",
		"GIT_OBJECT_DIRECTORY=/tmp/objs",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=/tmp/alt",
		"GIT_NAMESPACE=foo",
		"GIT_CONFIG_GLOBAL=/tmp/gitconfig",
		"GIT_CONFIG_SYSTEM=/tmp/system",
		"GIT_CONFIG_COUNT=1",
		"GIT_PREFIX=sub/",
		"GIT_ASKPASS=/usr/bin/true",
		"GIT_TRACE=1",
		"HOME=/tmp/home",
		"NOEQUAL",
	}

	out := scrubRedirectingGitEnv(in)
	got := make(map[string]bool, len(out))
	for _, kv := range out {
		got[kv] = true
	}

	mustDrop := []string{
		"GIT_DIR=/tmp/bad",
		"GIT_WORK_TREE=/tmp/tree",
		"GIT_COMMON_DIR=/tmp/common",
		"GIT_INDEX_FILE=/tmp/index",
		"GIT_OBJECT_DIRECTORY=/tmp/objs",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=/tmp/alt",
		"GIT_NAMESPACE=foo",
	}
	for _, kv := range mustDrop {
		if got[kv] {
			t.Fatalf("redirecting var should be removed: %q", kv)
		}
	}

	mustKeep := []string{
		"PATH=/usr/bin",
		"HOME=/tmp/home",
		"NOEQUAL",
		"GIT_CONFIG_GLOBAL=/tmp/gitconfig",
		"GIT_CONFIG_SYSTEM=/tmp/system",
		"GIT_CONFIG_COUNT=1",
		"GIT_PREFIX=sub/",
		"GIT_ASKPASS=/usr/bin/true",
		"GIT_TRACE=1",
	}
	for _, kv := range mustKeep {
		if !got[kv] {
			t.Fatalf("non-redirecting var should be preserved: %q (got %v)", kv, out)
		}
	}
}

func TestScrubCommandScopedGitConfigEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=core.excludesFile",
		"GIT_CONFIG_VALUE_0=/tmp/excludes",
		"GIT_CONFIG_PARAMETERS='core.excludesfile'='/tmp/excludes'",
		"GIT_CONFIG_GLOBAL=/tmp/gitconfig",
		"GIT_TRACE=1",
		"NOEQUAL",
	}

	out := scrubCommandScopedGitConfigEnv(in)
	got := make(map[string]bool, len(out))
	for _, kv := range out {
		got[kv] = true
	}

	mustDrop := []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=core.excludesFile",
		"GIT_CONFIG_VALUE_0=/tmp/excludes",
		"GIT_CONFIG_PARAMETERS='core.excludesfile'='/tmp/excludes'",
	}
	for _, kv := range mustDrop {
		if got[kv] {
			t.Fatalf("command-scoped config var should be removed: %q", kv)
		}
	}

	mustKeep := []string{
		"PATH=/usr/bin",
		"GIT_CONFIG_GLOBAL=/tmp/gitconfig",
		"GIT_TRACE=1",
		"NOEQUAL",
	}
	for _, kv := range mustKeep {
		if !got[kv] {
			t.Fatalf("non-command-scoped var should be preserved: %q (got %v)", kv, out)
		}
	}
}

func TestRunnerRunTextScrubsGitEnv(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")

	// If these are not scrubbed, git commands in a valid repo will fail.
	t.Setenv("GIT_DIR", filepath.Join(repo, "definitely-not-a-git-dir"))
	t.Setenv("GIT_WORK_TREE", filepath.Join(repo, "definitely-not-a-work-tree"))

	r := NewRunner()
	got, err := r.RunText(context.Background(), repo, "rev-parse", "--show-toplevel")
	if err != nil {
		t.Fatalf("RunText returned error: %v", err)
	}
	if realPath(t, got) != realPath(t, repo) {
		t.Fatalf("unexpected repo root: got %q want %q", got, repo)
	}
}

func TestRunnerRunInheritHonorsGitDir(t *testing.T) {
	repoA := t.TempDir()
	repoB := t.TempDir()
	runGit(t, repoA, "init", "-q")
	runGit(t, repoB, "init", "-q")

	// Point env at repoA but invoke -C repoB. With RunInherit, GIT_DIR wins.
	t.Setenv("GIT_DIR", filepath.Join(repoA, ".git"))
	t.Setenv("GIT_WORK_TREE", repoA)

	r := NewRunner()
	got, err := r.RunInheritText(context.Background(), repoB, "rev-parse", "--show-toplevel")
	if err != nil {
		t.Fatalf("RunInheritText returned error: %v", err)
	}
	if realPath(t, got) != realPath(t, repoA) {
		t.Fatalf("expected GIT_WORK_TREE (%q) to win, got %q", repoA, got)
	}
}

func TestRunnerRunIncludesCommandAndStderr(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")

	r := NewRunner()
	_, err := r.Run(context.Background(), repo, "definitely-not-a-command")
	if err == nil {
		t.Fatalf("expected error for invalid git command")
	}

	msg := err.Error()
	if !strings.Contains(msg, "git -C") {
		t.Fatalf("error should include command context, got %q", msg)
	}
	if !strings.Contains(msg, "definitely-not-a-command") {
		t.Fatalf("error should mention unknown subcommand, got %q", msg)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func realPath(t *testing.T, p string) string {
	t.Helper()
	rp, err := filepath.EvalSymlinks(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(rp)
}
