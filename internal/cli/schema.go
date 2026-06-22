package cli

import (
	"context"

	ucli "github.com/urfave/cli/v3"

	"github.com/satococoa/git-worktreeinclude/internal/exitcode"
)

// schemaFlag describes one command flag in the machine-readable schema.
type schemaFlag struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Default string `json:"default,omitempty"`
	Usage   string `json:"usage"`
}

// schemaCommand describes one command in the machine-readable schema.
type schemaCommand struct {
	Name     string       `json:"name"`
	Usage    string       `json:"usage"`
	Mutates  bool         `json:"mutates"`
	Flags    []schemaFlag `json:"flags"`
	ExitCode []schemaExit `json:"exit_codes"`
}

type schemaExit struct {
	Code    int    `json:"code"`
	Meaning string `json:"meaning"`
}

// schemaDoc is the top-level runtime introspection payload. It is intentionally
// hand-maintained alongside the command definitions so an agent can discover
// flags, types, exit codes, output modes, and the result shape without parsing
// prose help.
type schemaDoc struct {
	Tool        string          `json:"tool"`
	Version     string          `json:"version"`
	OutputModes []string        `json:"output_modes"`
	Fields      []string        `json:"selectable_action_fields"`
	Commands    []schemaCommand `json:"commands"`
	Result      schemaResult    `json:"result_shape"`
}

type schemaResult struct {
	Object  map[string]string   `json:"object"`
	Summary map[string]string   `json:"summary"`
	Action  map[string]string   `json:"action"`
	Enums   map[string][]string `json:"enums"`
	NDJSON  map[string]string   `json:"ndjson_record_types"`
	Error   map[string]string   `json:"error_envelope"`
}

func buildSchema() schemaDoc {
	return schemaDoc{
		Tool:        "git-worktreeinclude",
		Version:     Version,
		OutputModes: []string{outputHuman, outputJSON, outputNDJSON},
		Fields:      append([]string(nil), actionFields...),
		Commands: []schemaCommand{
			{
				Name:    "apply",
				Usage:   "copy ignored files from source worktree to current worktree",
				Mutates: true,
				Flags: []schemaFlag{
					{Name: "from", Type: "string", Default: "auto", Usage: "source worktree path or 'auto'"},
					{Name: "include", Type: "string", Default: ".worktreeinclude", Usage: "path to include file, or '-' to read patterns from stdin"},
					{Name: "output", Type: "enum(human|json|ndjson)", Usage: "output mode; defaults to json when stdout is not a TTY"},
					{Name: "fields", Type: "csv", Usage: "comma-separated action fields to emit (op,path,status)"},
					{Name: "dry-run", Type: "bool", Default: "false", Usage: "show planned actions without copying"},
					{Name: "force", Type: "bool", Default: "false", Usage: "overwrite differing target files"},
					{Name: "json", Type: "bool", Default: "false", Usage: "shorthand for --output json"},
					{Name: "quiet", Type: "bool", Default: "false", Usage: "suppress human-readable output"},
					{Name: "verbose", Type: "bool", Default: "false", Usage: "enable verbose human output"},
				},
				ExitCode: exitCodeSchema(),
			},
			{
				Name:     "schema",
				Usage:    "print machine-readable schema for runtime introspection",
				Mutates:  false,
				Flags:    []schemaFlag{},
				ExitCode: []schemaExit{{Code: exitcode.OK, Meaning: "success"}},
			},
		},
		Result: schemaResult{
			Object: map[string]string{
				"dry_run":      "bool",
				"from":         "string (source worktree absolute path)",
				"to":           "string (target worktree absolute path)",
				"include_file": "string (include arg as given; '-' for stdin)",
				"summary":      "object (see summary)",
				"actions":      "array of action",
			},
			Summary: map[string]string{
				"matched":             "int",
				"copied":              "int (apply mode; omitted in dry-run)",
				"copy_planned":        "int (dry-run mode; omitted otherwise)",
				"skipped_same":        "int",
				"skipped_missing_src": "int",
				"conflicts":           "int",
				"errors":              "int",
			},
			Action: map[string]string{
				"op":     "enum(copy|conflict|skip)",
				"path":   "string (repo-root-relative, slash-separated)",
				"status": "enum (depends on op)",
			},
			Enums: map[string][]string{
				"op":     {"copy", "conflict", "skip"},
				"status": {"planned", "done", "error", "diff", "same", "missing_src", "symlink"},
			},
			NDJSON: map[string]string{
				"meta":    "first record: dry_run, from, to, include_file",
				"action":  "one record per file with the selected fields",
				"summary": "final record: summary object",
			},
			Error: map[string]string{
				"error.exit_code": "int (matches process exit code)",
				"error.kind":      "enum(internal|usage|conflict|environment|error)",
				"error.message":   "string",
			},
		},
	}
}

func exitCodeSchema() []schemaExit {
	return []schemaExit{
		{Code: exitcode.OK, Meaning: "success"},
		{Code: exitcode.Internal, Meaning: "internal error"},
		{Code: exitcode.Args, Meaning: "argument/usage error"},
		{Code: exitcode.Conflict, Meaning: "conflict (differing target file without --force)"},
		{Code: exitcode.Env, Meaning: "environment/prerequisite error"},
	}
}

func (a *App) newSchemaCommand() *ucli.Command {
	return &ucli.Command{
		Name:         "schema",
		Usage:        "print machine-readable schema for runtime introspection",
		OnUsageError: a.onUsageError,
		Action:       a.runSchema,
	}
}

func (a *App) runSchema(_ context.Context, _ *ucli.Command) error {
	enc := jsonEncoder(a.stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(buildSchema()); err != nil {
		return ucli.Exit("failed to encode schema", exitcode.Internal)
	}
	return nil
}
