package gitexec

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Runner executes git commands. Two call modes are exposed:
//
//   - Run / RunText: strip GIT_* variables that redirect git to a different
//     repository/worktree (e.g. GIT_DIR, GIT_WORK_TREE, GIT_COMMON_DIR). The
//     -C <cwd> argument is then authoritative. Config-affecting variables
//     (GIT_CONFIG_*) and behavior knobs are preserved.
//   - RunInherit / RunInheritText: inherit the full environment. Use only
//     when the call should honor the user's redirecting GIT_* env, i.e. when
//     resolving "where am I?" from the caller's shell.
type Runner struct{}

func NewRunner() *Runner {
	return &Runner{}
}

func (r *Runner) Run(ctx context.Context, cwd string, args ...string) ([]byte, error) {
	return execGit(ctx, cwd, scrubRedirectingGitEnv(os.Environ()), args)
}

func (r *Runner) RunText(ctx context.Context, cwd string, args ...string) (string, error) {
	out, err := r.Run(ctx, cwd, args...)
	if err != nil {
		return "", err
	}
	return trimTrailingEOL(string(out)), nil
}

// RunInherit runs git with the full parent environment, including any
// redirecting GIT_* vars (GIT_DIR, GIT_WORK_TREE, GIT_COMMON_DIR, ...). Use
// for calls whose purpose is to discover the repository implied by the
// caller's environment.
func (r *Runner) RunInherit(ctx context.Context, cwd string, args ...string) ([]byte, error) {
	return execGit(ctx, cwd, os.Environ(), args)
}

func (r *Runner) RunInheritText(ctx context.Context, cwd string, args ...string) (string, error) {
	out, err := r.RunInherit(ctx, cwd, args...)
	if err != nil {
		return "", err
	}
	return trimTrailingEOL(string(out)), nil
}

func execGit(ctx context.Context, cwd string, env []string, args []string) ([]byte, error) {
	cmdArgs := append([]string{"-C", cwd}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Env = env

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = err.Error()
		}
		return nil, fmt.Errorf("git %s failed: %s", strings.Join(cmdArgs, " "), errMsg)
	}

	return stdout.Bytes(), nil
}

func trimTrailingEOL(s string) string {
	for {
		switch {
		case strings.HasSuffix(s, "\r\n"):
			s = strings.TrimSuffix(s, "\r\n")
		case strings.HasSuffix(s, "\n"):
			s = strings.TrimSuffix(s, "\n")
		case strings.HasSuffix(s, "\r"):
			s = strings.TrimSuffix(s, "\r")
		default:
			return s
		}
	}
}

func scrubRedirectingGitEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			out = append(out, kv)
			continue
		}
		if isRedirectingGitVar(kv[:eq]) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// isRedirectingGitVar reports whether the env var causes git to operate on a
// different repository/worktree than the one implied by -C/cwd. Config and
// behavior vars (GIT_CONFIG_*, GIT_PREFIX, GIT_ASKPASS, GIT_TRACE*, ...) are
// preserved.
func isRedirectingGitVar(key string) bool {
	switch key {
	case "GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_COMMON_DIR",
		"GIT_INDEX_FILE",
		"GIT_NAMESPACE",
		"GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES":
		return true
	}
	return false
}
