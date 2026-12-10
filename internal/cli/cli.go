package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	ucli "github.com/urfave/cli/v3"

	"github.com/satococoa/git-worktreeinclude/internal/engine"
	"github.com/satococoa/git-worktreeinclude/internal/exitcode"
)

type App struct {
	stdout      io.Writer
	stderr      io.Writer
	stdin       io.Reader
	stdoutIsTTY bool
	engine      *engine.Engine
}

// Version is injected at build time via ldflags. Default is for local builds.
var Version = "dev"

func New(stdout, stderr io.Writer) *App {
	return &App{
		stdout:      stdout,
		stderr:      stderr,
		stdin:       os.Stdin,
		stdoutIsTTY: isTTY(stdout),
		engine:      engine.NewEngine(),
	}
}

// isTTY reports whether w is an interactive terminal. Anything that is not an
// *os.File (e.g. a test buffer) is treated as non-TTY so machine output is the
// default in non-interactive contexts.
func isTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func (a *App) Run(args []string) int {
	cmd := a.newRootCommand()
	runArgs := append([]string{cmd.Name}, args...)
	err := cmd.Run(context.Background(), runArgs)
	if err == nil {
		return exitcode.OK
	}

	var exitErr ucli.ExitCoder
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}

	return exitcode.Internal
}

func (a *App) newRootCommand() *ucli.Command {
	return &ucli.Command{
		Name:           "git-worktreeinclude",
		Usage:          "apply ignored files listed in .worktreeinclude between Git worktrees",
		Version:        Version,
		Writer:         a.stdout,
		ErrWriter:      a.stderr,
		OnUsageError:   a.onUsageError,
		ExitErrHandler: a.handleExitError,
		Commands: []*ucli.Command{
			a.newApplyCommand(),
			a.newSchemaCommand(),
		},
	}
}

func (a *App) newApplyCommand() *ucli.Command {
	return &ucli.Command{
		Name:         "apply",
		Usage:        "copy ignored files from source worktree to current worktree",
		OnUsageError: a.onUsageError,
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "from", Value: "auto", Usage: "source worktree path or 'auto'"},
			&ucli.StringFlag{Name: "include", Value: ".worktreeinclude", Usage: "path to include file, or '-' to read patterns from stdin", TakesFile: true},
			&ucli.StringFlag{Name: "output", Usage: "output mode: human, json, or ndjson (defaults to json when stdout is not a TTY)"},
			&ucli.StringFlag{Name: "fields", Usage: "comma-separated action fields to emit (op,path,status)"},
			&ucli.BoolFlag{Name: "dry-run", Usage: "show planned actions without copying"},
			&ucli.BoolFlag{Name: "force", Usage: "overwrite differing target files"},
			&ucli.BoolFlag{Name: "json", Usage: "shorthand for --output json"},
			&ucli.BoolFlag{Name: "quiet", Usage: "suppress human-readable output"},
			&ucli.BoolFlag{Name: "verbose", Usage: "enable verbose output"},
		},
		Action: a.runApply,
	}
}

func (a *App) runApply(ctx context.Context, cmd *ucli.Command) error {
	if cmd.Args().Len() != 0 {
		return a.onUsageError(ctx, cmd, errors.New("apply does not accept positional arguments"), true)
	}

	from := cmd.String("from")
	include := cmd.String("include")
	dryRun := cmd.Bool("dry-run")
	force := cmd.Bool("force")
	jsonOut := cmd.Bool("json")
	quiet := cmd.Bool("quiet")
	verbose := cmd.Bool("verbose")
	outputFlag := cmd.String("output")
	fieldsFlag := cmd.String("fields")

	if quiet && verbose {
		return a.onUsageError(ctx, cmd, errors.New("--quiet and --verbose cannot be used together"), true)
	}
	if from == "" {
		return a.onUsageError(ctx, cmd, errors.New("--from must not be empty"), true)
	}

	mode, err := resolveOutputMode(outputFlag, jsonOut, a.stdoutIsTTY)
	if err != nil {
		return a.onUsageError(ctx, cmd, err, true)
	}

	fields, err := parseFields(fieldsFlag)
	if err != nil {
		return a.fail(mode, exitcode.Args, err.Error())
	}
	if len(fields) > 0 && !isMachineMode(mode) {
		return a.onUsageError(ctx, cmd, errors.New("--fields requires --output json or ndjson"), true)
	}

	applyOpts := engine.ApplyOptions{
		From:    from,
		Include: include,
		DryRun:  dryRun,
		Force:   force,
	}
	if include == "-" {
		applyOpts.IncludeStdin = true
		applyOpts.IncludeReader = a.stdin
	}

	wd, err := currentWorkdir()
	if err != nil {
		return a.fail(mode, exitcode.Env, err.Error())
	}

	result, code, err := a.engine.Apply(ctx, wd, applyOpts)
	if err != nil {
		return a.fail(mode, code, err.Error())
	}

	switch mode {
	case outputJSON:
		if err := renderJSON(a.stdout, result, fields); err != nil {
			return a.fail(mode, exitcode.Internal, fmt.Sprintf("failed to write JSON: %v", err))
		}
	case outputNDJSON:
		if err := renderNDJSON(a.stdout, result, fields); err != nil {
			return a.fail(mode, exitcode.Internal, fmt.Sprintf("failed to write NDJSON: %v", err))
		}
	default: // human
		if !quiet {
			renderHuman(a.stdout, result, force, dryRun, verbose)
		}
	}

	return exitWithCode(code)
}

// fail reports a runtime error. In a machine output mode it writes a structured
// error envelope to stderr (stdout stays reserved for data) and returns a
// silent exit. In human mode it returns the error for the default handler to
// print as prose.
func (a *App) fail(mode string, code int, message string) error {
	if isMachineMode(mode) {
		writeErrorEnvelope(a.stderr, code, message)
		return ucli.Exit("", code)
	}
	return ucli.Exit(message, code)
}

func (a *App) handleExitError(_ context.Context, _ *ucli.Command, err error) {
	var exitErr ucli.ExitCoder
	if !errors.As(err, &exitErr) {
		if strings.TrimSpace(err.Error()) != "" {
			writeln(a.stderr, err.Error())
		}
		return
	}

	if strings.TrimSpace(exitErr.Error()) == "" {
		return
	}

	writeln(a.stderr, exitErr.Error())
}

func (a *App) onUsageError(_ context.Context, cmd *ucli.Command, err error, isSubcommand bool) error {
	writef(a.stderr, "Incorrect Usage: %s\n\n", err.Error())

	root := cmd.Root()
	origWriter := root.Writer
	root.Writer = a.stderr
	defer func() {
		root.Writer = origWriter
	}()

	if isSubcommand {
		_ = ucli.ShowSubcommandHelp(cmd)
	} else {
		_ = ucli.ShowRootCommandHelp(root)
	}

	return ucli.Exit("", exitcode.Args)
}

func exitWithCode(code int) error {
	if code == exitcode.OK {
		return nil
	}

	return ucli.Exit("", code)
}

func formatActionLine(action engine.Action, force bool) string {
	switch action.Op {
	case "copy":
		if action.Status == "planned" {
			return fmt.Sprintf("COPY      %s (dry-run)", action.Path)
		}
		if action.Status == "error" {
			return fmt.Sprintf("ERROR     %s (copy failed)", action.Path)
		}
		return fmt.Sprintf("COPY      %s", action.Path)
	case "conflict":
		if force {
			return fmt.Sprintf("COPY      %s", action.Path)
		}
		return fmt.Sprintf("CONFLICT  %s (differs; use --force)", action.Path)
	case "skip":
		switch action.Status {
		case "same":
			return fmt.Sprintf("SKIP      %s (same)", action.Path)
		case "missing_src":
			return fmt.Sprintf("SKIP      %s (missing source)", action.Path)
		case "symlink":
			return fmt.Sprintf("SKIP      %s (source symlink)", action.Path)
		default:
			return fmt.Sprintf("ERROR     %s (processing failed)", action.Path)
		}
	default:
		return fmt.Sprintf("SKIP      %s", action.Path)
	}
}

func formatIncludeStatusLine(path string, found bool, origin, hint, sourceIncludePath string, patternCount int) string {
	if found {
		originLabel := origin
		if originLabel == "" {
			originLabel = engine.IncludeOriginTarget
		}
		return fmt.Sprintf("INCLUDE file: %s (origin=%s, patterns=%d)", path, originLabel, patternCount)
	}

	if hint == engine.IncludeMissingHintTargetMissingSourceExists {
		if sourceIncludePath != "" {
			return fmt.Sprintf("INCLUDE file: %s (not found at target; found in source at %s; no-op)", path, sourceIncludePath)
		}
		return fmt.Sprintf("INCLUDE file: %s (not found at target; source has include file; no-op)", path)
	}

	return fmt.Sprintf("INCLUDE file: %s (not found; no-op)", path)
}

// maxScanScopeShown caps how many scan prefixes the verbose line lists.
const maxScanScopeShown = 5

// formatScanScopeLine says which part of the source working tree apply
// enumerated: the literal directories of the include patterns, or all of it.
func formatScanScopeLine(scoped bool, prefixes []string) string {
	if !scoped {
		return "SCAN scope: whole source working tree"
	}
	switch len(prefixes) {
	case 0:
		return "SCAN scope: nothing (no positive include pattern)"
	case 1:
		return fmt.Sprintf("SCAN scope: 1 directory (%s)", prefixes[0])
	}
	shown := prefixes
	more := ""
	if len(shown) > maxScanScopeShown {
		shown = shown[:maxScanScopeShown]
		more = fmt.Sprintf(", and %d more", len(prefixes)-maxScanScopeShown)
	}
	return fmt.Sprintf("SCAN scope: %d directories (%s%s)", len(prefixes), strings.Join(shown, ", "), more)
}

func currentWorkdir() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to determine current working directory: %w", err)
	}
	return wd, nil
}

func writeln(w io.Writer, a ...any) {
	_, _ = fmt.Fprintln(w, a...)
}

func writef(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}
