package gitexec

import (
	"bytes"
	"context"
	"errors"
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
	return execGit(ctx, cwd, scrubRedirectingGitEnv(os.Environ()), nil, args)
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
	return execGit(ctx, cwd, os.Environ(), nil, args)
}

func (r *Runner) RunInheritText(ctx context.Context, cwd string, args ...string) (string, error) {
	out, err := r.RunInherit(ctx, cwd, args...)
	if err != nil {
		return "", err
	}
	return trimTrailingEOL(string(out)), nil
}

// RunWithStdin runs git with the given stdin payload. Like Run, it scrubs
// redirecting GIT_* variables. The returned ExitError lets callers inspect
// the exit code — git check-ignore in particular uses exit code 1 to mean
// "no matches" (not a failure).
func (r *Runner) RunWithStdin(ctx context.Context, cwd string, stdin []byte, args ...string) ([]byte, error) {
	return execGit(ctx, cwd, scrubRedirectingGitEnv(os.Environ()), stdin, args)
}

// RunWithStdinIsolatedConfig is for implementation-internal repos whose config
// must not inherit caller-provided `git -c` / GIT_CONFIG_COUNT values.
func (r *Runner) RunWithStdinIsolatedConfig(ctx context.Context, cwd string, stdin []byte, args ...string) ([]byte, error) {
	env := scrubCommandScopedGitConfigEnv(scrubRedirectingGitEnv(os.Environ()))
	return execGit(ctx, cwd, env, stdin, args)
}

// RunWithOwnPathspecs is Run for calls whose pathspecs carry their own magic
// (e.g. ":(literal)dir"). It also drops the GIT_*_PATHSPECS variables, which
// would otherwise change how those pathspecs are parsed:
// GIT_LITERAL_PATHSPECS, for one, turns the magic into part of the path.
func (r *Runner) RunWithOwnPathspecs(ctx context.Context, cwd string, args ...string) ([]byte, error) {
	return execGit(ctx, cwd, scrubPathspecGitEnv(scrubRedirectingGitEnv(os.Environ())), nil, args)
}

// ExitCode extracts the exit status from an error returned by Run* methods.
// Returns -1 if the error is not from a git process exit.
func ExitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func execGit(ctx context.Context, cwd string, env []string, stdin []byte, args []string) ([]byte, error) {
	cmdArgs := append([]string{"-C", cwd}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Env = env

	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = err.Error()
		}
		return stdout.Bytes(), &gitRunError{
			args:    cmdArgs,
			message: errMsg,
			cause:   err,
		}
	}

	return stdout.Bytes(), nil
}

type gitRunError struct {
	args    []string
	message string
	cause   error
}

func (e *gitRunError) Error() string {
	return fmt.Sprintf("git %s failed: %s", strings.Join(e.args, " "), e.message)
}

func (e *gitRunError) Unwrap() error { return e.cause }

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

func scrubCommandScopedGitConfigEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			out = append(out, kv)
			continue
		}
		if isCommandScopedGitConfigVar(kv[:eq]) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func isCommandScopedGitConfigVar(key string) bool {
	switch {
	case key == "GIT_CONFIG_COUNT",
		key == "GIT_CONFIG_PARAMETERS":
		return true
	case strings.HasPrefix(key, "GIT_CONFIG_KEY_"),
		strings.HasPrefix(key, "GIT_CONFIG_VALUE_"):
		return true
	default:
		return false
	}
}

func scrubPathspecGitEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		eq := strings.IndexByte(kv, '=')
		if eq > 0 && isPathspecGitVar(kv[:eq]) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func isPathspecGitVar(key string) bool {
	switch key {
	case "GIT_LITERAL_PATHSPECS",
		"GIT_GLOB_PATHSPECS",
		"GIT_NOGLOB_PATHSPECS",
		"GIT_ICASE_PATHSPECS":
		return true
	}
	return false
}
