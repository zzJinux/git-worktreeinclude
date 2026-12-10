package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/satococoa/git-worktreeinclude/internal/engine"
	"github.com/satococoa/git-worktreeinclude/internal/exitcode"
)

// Output modes. Machine-readable modes (json, ndjson) emit only structured
// data on stdout; human mode emits the prose summary humans expect.
const (
	outputHuman  = "human"
	outputJSON   = "json"
	outputNDJSON = "ndjson"
)

// actionFields are the selectable keys on a per-file action record. Field
// selection (--fields) lets an agent trim the payload to just what it needs.
var actionFields = []string{"op", "path", "status"}

// errorEnvelope is the stable machine-readable error contract. It is written
// to stderr (stdout stays reserved for result data) whenever a machine output
// mode is active and the command fails.
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	ExitCode int    `json:"exit_code"`
	Kind     string `json:"kind"`
	Message  string `json:"message"`
}

func errorKind(exitCode int) string {
	switch exitCode {
	case exitcode.Internal:
		return "internal"
	case exitcode.Args:
		return "usage"
	case exitcode.Conflict:
		return "conflict"
	case exitcode.Env:
		return "environment"
	default:
		return "error"
	}
}

// jsonEncoder returns a JSON encoder configured the way every machine-readable
// output path in this package wants it: HTML escaping off so paths render
// literally.
func jsonEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc
}

func writeErrorEnvelope(w io.Writer, exitCode int, message string) {
	env := errorEnvelope{Error: errorBody{
		ExitCode: exitCode,
		Kind:     errorKind(exitCode),
		Message:  message,
	}}
	_ = jsonEncoder(w).Encode(env)
}

func isMachineMode(mode string) bool {
	return mode == outputJSON || mode == outputNDJSON
}

// resolveOutputMode picks the effective output mode from explicit flags,
// falling back to human on a TTY and JSON when stdout is piped.
func resolveOutputMode(outputFlag string, jsonFlag, stdoutIsTTY bool) (string, error) {
	if outputFlag != "" {
		switch outputFlag {
		case outputHuman, outputJSON, outputNDJSON:
		default:
			return "", fmt.Errorf("invalid --output %q (want human, json, or ndjson)", outputFlag)
		}
		if jsonFlag && outputFlag != outputJSON {
			return "", fmt.Errorf("--json conflicts with --output %s", outputFlag)
		}
		return outputFlag, nil
	}
	if jsonFlag {
		return outputJSON, nil
	}
	if stdoutIsTTY {
		return outputHuman, nil
	}
	return outputJSON, nil
}

// parseFields validates and de-duplicates a --fields selection against the
// known action fields, preserving the canonical field order.
func parseFields(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	want := make(map[string]struct{})
	for f := range strings.SplitSeq(raw, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if !slices.Contains(actionFields, f) {
			return nil, fmt.Errorf("unknown field %q (valid: %s)", f, strings.Join(actionFields, ", "))
		}
		want[f] = struct{}{}
	}
	out := make([]string, 0, len(want))
	for _, f := range actionFields {
		if _, ok := want[f]; ok {
			out = append(out, f)
		}
	}
	return out, nil
}

// actionRecord projects one action to a map carrying only the selected fields
// (all three when fields is empty). The optional extra key/value is set on the
// same map so callers adding a discriminator (e.g. "type") need no second map.
func actionRecord(a engine.Action, fields []string, extraKey, extraVal string) map[string]any {
	full := map[string]string{"op": a.Op, "path": a.Path, "status": a.Status}
	rec := make(map[string]any, 3)
	if len(fields) == 0 {
		for k, v := range full {
			rec[k] = v
		}
	} else {
		for _, f := range fields {
			rec[f] = full[f]
		}
	}
	if extraKey != "" {
		rec[extraKey] = extraVal
	}
	return rec
}

// renderJSON emits the result as a single JSON object. When fields are
// selected, each action is projected to just those keys.
func renderJSON(w io.Writer, result engine.Result, fields []string) error {
	enc := jsonEncoder(w)
	if len(fields) == 0 {
		return enc.Encode(result)
	}

	actions := make([]map[string]any, 0, len(result.Actions))
	for _, a := range result.Actions {
		actions = append(actions, actionRecord(a, fields, "", ""))
	}
	return enc.Encode(map[string]any{
		"dry_run":      result.DryRun,
		"from":         result.From,
		"to":           result.To,
		"include_file": result.IncludeFile,
		"summary":      result.Summary,
		"actions":      actions,
	})
}

// renderNDJSON streams the result as newline-delimited JSON: a meta record,
// one record per action, then a summary record. Every record carries a "type"
// discriminator so an agent can process the stream line-by-line without
// buffering the whole actions array.
func renderNDJSON(w io.Writer, result engine.Result, fields []string) error {
	enc := jsonEncoder(w)

	meta := map[string]any{
		"type":         "meta",
		"dry_run":      result.DryRun,
		"from":         result.From,
		"to":           result.To,
		"include_file": result.IncludeFile,
	}
	if err := enc.Encode(meta); err != nil {
		return err
	}

	for _, a := range result.Actions {
		if err := enc.Encode(actionRecord(a, fields, "type", "action")); err != nil {
			return err
		}
	}

	summary := map[string]any{
		"type":    "summary",
		"summary": result.Summary,
	}
	return enc.Encode(summary)
}

// renderHuman writes the prose summary previously emitted by runApply. It is
// kept verbatim in behavior so existing human-facing output is unchanged.
func renderHuman(w io.Writer, result engine.Result, force, dryRun, verbose bool) {
	writef(w, "APPLY from: %s\n", result.From)
	writef(w, "APPLY to:   %s\n", result.To)
	if verbose {
		writeln(w, formatIncludeStatusLine(
			result.ResolvedIncludePath,
			result.IncludeFound,
			result.IncludeOrigin,
			result.IncludeMissingHint,
			result.SourceIncludePath,
			result.PatternCount,
		))
		if result.IncludeFound {
			writeln(w, formatScanScopeLine(result.ScanScoped, result.ScanPrefixes))
		}
	}
	if result.Summary.Matched == 0 {
		writeln(w, "No matched ignored files.")
		if !result.IncludeFound && result.IncludeMissingHint == engine.IncludeMissingHintTargetMissingSourceExists {
			if result.SourceIncludePath != "" {
				writef(
					w,
					"Hint: include file is missing from the target worktree but exists in the source at %s; copy or symlink it to %s\n",
					result.SourceIncludePath,
					result.ResolvedIncludePath,
				)
			} else {
				writeln(w, "Hint: include file is missing from the target worktree but exists in the source worktree.")
			}
		}
	}
	for _, action := range result.Actions {
		writeln(w, formatActionLine(action, force))
	}
	if verbose || result.Summary.Matched > 0 {
		if dryRun {
			writef(
				w,
				"SUMMARY matched=%d copy_planned=%d skipped_same=%d skipped_missing_src=%d conflicts=%d errors=%d\n",
				result.Summary.Matched,
				result.Summary.CopyPlanned,
				result.Summary.SkippedSame,
				result.Summary.SkippedMissingSrc,
				result.Summary.Conflicts,
				result.Summary.Errors,
			)
		} else {
			writef(
				w,
				"SUMMARY matched=%d copied=%d skipped_same=%d skipped_missing_src=%d conflicts=%d errors=%d\n",
				result.Summary.Matched,
				result.Summary.Copied,
				result.Summary.SkippedSame,
				result.Summary.SkippedMissingSrc,
				result.Summary.Conflicts,
				result.Summary.Errors,
			)
		}
	}
}
