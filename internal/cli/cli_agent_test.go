package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestApplyDefaultsToJSONWhenPiped pins the agent-first contract: with no
// --output and stdout not a TTY (as in tests / pipelines), output is JSON.
func TestApplyDefaultsToJSONWhenPiped(t *testing.T) {
	fx := setupFixture(t)

	stdout, stderr, code := runCmd(t, fx.wt, nil, testBinary, "apply", "--from", "auto", "--include", testIncludeFile, "--dry-run")
	if code != 0 {
		t.Fatalf("apply exit code = %d stderr=%s", code, stderr)
	}
	res := decodeSingleJSON(t, stdout)
	if !res.DryRun {
		t.Fatalf("expected dry_run=true, got %+v", res)
	}
	if res.Summary.CopyPlanned == 0 {
		t.Fatalf("expected copy_planned > 0 by default-JSON, got %+v", res.Summary)
	}
}

func TestApplyOutputHumanFlag(t *testing.T) {
	fx := setupFixture(t)

	stdout, _, code := runCmd(t, fx.wt, nil, testBinary, "apply", "--from", "auto", "--include", testIncludeFile, "--output", "human", "--dry-run")
	if code != 0 {
		t.Fatalf("apply --output human exit code = %d", code)
	}
	if !strings.Contains(stdout, "APPLY from:") || !strings.Contains(stdout, "SUMMARY ") {
		t.Fatalf("expected human prose output, got: %s", stdout)
	}
}

// TestApplyErrorEnvelope verifies machine mode emits a structured error on
// stderr (stdout reserved for data) and a matching exit code.
func TestApplyErrorEnvelope(t *testing.T) {
	base := t.TempDir()
	// The temp dir may physically live inside the repo (tests run under a
	// repo-local GOTMPDIR), so git would otherwise discover the enclosing
	// repo. Run from a subdir and cap upward discovery at base.
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	ceiling := []string{"GIT_CEILING_DIRECTORIES=" + base}

	stdout, stderr, code := runCmd(t, work, ceiling, testBinary, "apply", "--output", "json")
	if code != 4 {
		t.Fatalf("expected exit code 4 outside a repo, got %d", code)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Fatalf("expected empty stdout for error envelope, got %q", stdout)
	}

	var env struct {
		Error struct {
			ExitCode int    `json:"exit_code"`
			Kind     string `json:"kind"`
			Message  string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stderr)), &env); err != nil {
		t.Fatalf("error envelope not valid JSON: %v; raw=%q", err, stderr)
	}
	if env.Error.ExitCode != 4 || env.Error.Kind != "environment" {
		t.Fatalf("unexpected error envelope: %+v", env.Error)
	}
	if env.Error.Message == "" {
		t.Fatalf("error envelope message should not be empty")
	}
}

// TestApplyHumanErrorStaysProse verifies human mode does not emit JSON on error.
func TestApplyHumanErrorStaysProse(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	ceiling := []string{"GIT_CEILING_DIRECTORIES=" + base}

	_, stderr, code := runCmd(t, work, ceiling, testBinary, "apply", "--output", "human")
	if code != 4 {
		t.Fatalf("expected exit code 4, got %d", code)
	}
	if strings.Contains(stderr, "{") {
		t.Fatalf("human-mode error should be prose, not JSON: %q", stderr)
	}
	if !strings.Contains(stderr, "not inside a git repository") {
		t.Fatalf("unexpected human error: %q", stderr)
	}
}

func TestApplyIncludeFromStdin(t *testing.T) {
	fx := setupFixture(t)

	stdout, stderr, code := runCmdStdin(t, fx.wt, ".env\n", testBinary, "apply", "--from", "auto", "--include", "-", "--dry-run")
	if code != 0 {
		t.Fatalf("apply --include - exit code = %d stderr=%s", code, stderr)
	}
	res := decodeSingleJSON(t, stdout)
	if res.IncludeFile != "-" {
		t.Fatalf("expected include_file=-, got %q", res.IncludeFile)
	}
	if res.Summary.Matched != 1 {
		t.Fatalf("expected exactly .env matched from stdin, got %+v actions=%+v", res.Summary, res.Actions)
	}
	if len(res.Actions) != 1 || res.Actions[0].Path != ".env" {
		t.Fatalf("expected only .env action, got %+v", res.Actions)
	}
}

// TestApplyStdinHardensTraversal proves stdin input is hardened the same way
// file input is: a traversal pattern cannot escape the repo root.
func TestApplyStdinHardensTraversal(t *testing.T) {
	fx := setupFixture(t)

	stdout, stderr, code := runCmdStdin(t, fx.wt, "../escape.txt\n.env\n", testBinary, "apply", "--from", "auto", "--include", "-", "--dry-run")
	if code != 0 {
		t.Fatalf("apply exit code = %d stderr=%s", code, stderr)
	}
	res := decodeSingleJSON(t, stdout)
	for _, a := range res.Actions {
		if strings.Contains(a.Path, "..") {
			t.Fatalf("traversal path leaked into actions: %+v", a)
		}
	}
}

func TestApplyNDJSONStream(t *testing.T) {
	fx := setupFixture(t)

	stdout, stderr, code := runCmd(t, fx.wt, nil, testBinary, "apply", "--from", "auto", "--include", testIncludeFile, "--output", "ndjson", "--dry-run")
	if code != 0 {
		t.Fatalf("apply --output ndjson exit code = %d stderr=%s", code, stderr)
	}

	lines := splitNonEmptyLines(stdout)
	if len(lines) < 3 {
		t.Fatalf("expected meta + actions + summary records, got %d lines: %q", len(lines), stdout)
	}

	types := make([]string, 0, len(lines))
	for _, ln := range lines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(ln), &rec); err != nil {
			t.Fatalf("ndjson line not valid JSON: %v; line=%q", err, ln)
		}
		typ, _ := rec["type"].(string)
		if typ == "" {
			t.Fatalf("ndjson record missing type: %q", ln)
		}
		types = append(types, typ)
	}
	if types[0] != "meta" {
		t.Fatalf("first ndjson record should be meta, got %q", types[0])
	}
	if types[len(types)-1] != "summary" {
		t.Fatalf("last ndjson record should be summary, got %q", types[len(types)-1])
	}
}

func TestApplyFieldSelection(t *testing.T) {
	fx := setupFixture(t)

	stdout, stderr, code := runCmd(t, fx.wt, nil, testBinary, "apply", "--from", "auto", "--include", testIncludeFile, "--output", "json", "--fields", "path", "--dry-run")
	if code != 0 {
		t.Fatalf("apply --fields exit code = %d stderr=%s", code, stderr)
	}

	var raw struct {
		Actions []map[string]any `json:"actions"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &raw); err != nil {
		t.Fatalf("invalid JSON: %v; raw=%q", err, stdout)
	}
	if len(raw.Actions) == 0 {
		t.Fatalf("expected actions, got none")
	}
	for _, a := range raw.Actions {
		if _, ok := a["path"]; !ok {
			t.Fatalf("expected path field, got %+v", a)
		}
		if _, ok := a["op"]; ok {
			t.Fatalf("op should be omitted when --fields=path: %+v", a)
		}
		if _, ok := a["status"]; ok {
			t.Fatalf("status should be omitted when --fields=path: %+v", a)
		}
	}
}

func TestApplyRejectsUnknownField(t *testing.T) {
	fx := setupFixture(t)

	stdout, stderr, code := runCmd(t, fx.wt, nil, testBinary, "apply", "--from", "auto", "--include", testIncludeFile, "--output", "json", "--fields", "bogus")
	if code != 2 {
		t.Fatalf("expected exit code 2 for unknown field, got %d", code)
	}
	if strings.TrimSpace(stdout) != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "unknown field") {
		t.Fatalf("expected unknown-field error envelope, got %q", stderr)
	}
}

func TestApplyJSONFlagConflictsWithOutput(t *testing.T) {
	fx := setupFixture(t)

	_, stderr, code := runCmd(t, fx.wt, nil, testBinary, "apply", "--json", "--output", "ndjson")
	if code != 2 {
		t.Fatalf("expected exit code 2 for --json/--output conflict, got %d", code)
	}
	if !strings.Contains(stderr, "--json conflicts with --output") {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
}

func TestSchemaCommand(t *testing.T) {
	fx := setupFixture(t)

	stdout, stderr, code := runCmd(t, fx.wt, nil, testBinary, "schema")
	if code != 0 {
		t.Fatalf("schema exit code = %d stderr=%s", code, stderr)
	}

	var doc struct {
		Tool        string   `json:"tool"`
		OutputModes []string `json:"output_modes"`
		Commands    []struct {
			Name    string `json:"name"`
			Mutates bool   `json:"mutates"`
			Flags   []struct {
				Name string `json:"name"`
			} `json:"flags"`
			ExitCodes []struct {
				Code int `json:"code"`
			} `json:"exit_codes"`
		} `json:"commands"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("schema output not valid JSON: %v; raw=%q", err, stdout)
	}
	if doc.Tool != "git-worktreeinclude" {
		t.Fatalf("unexpected tool name: %q", doc.Tool)
	}

	var apply *struct {
		Name    string `json:"name"`
		Mutates bool   `json:"mutates"`
		Flags   []struct {
			Name string `json:"name"`
		} `json:"flags"`
		ExitCodes []struct {
			Code int `json:"code"`
		} `json:"exit_codes"`
	}
	for i := range doc.Commands {
		if doc.Commands[i].Name == "apply" {
			apply = &doc.Commands[i]
		}
	}
	if apply == nil {
		t.Fatalf("schema missing apply command")
	}
	if !apply.Mutates {
		t.Fatalf("apply should be marked as mutating")
	}
	wantFlags := map[string]bool{"from": false, "include": false, "output": false, "fields": false, "dry-run": false}
	for _, f := range apply.Flags {
		if _, ok := wantFlags[f.Name]; ok {
			wantFlags[f.Name] = true
		}
	}
	for name, seen := range wantFlags {
		if !seen {
			t.Fatalf("schema apply missing flag %q", name)
		}
	}
	if len(apply.ExitCodes) == 0 {
		t.Fatalf("schema apply should document exit codes")
	}
}

func splitNonEmptyLines(s string) []string {
	out := make([]string, 0)
	for ln := range strings.SplitSeq(s, "\n") {
		if strings.TrimSpace(ln) != "" {
			out = append(out, ln)
		}
	}
	return out
}

// runCmdStdin runs the binary with the given stdin payload, returning stdout,
// stderr, and the exit code.
func runCmdStdin(t *testing.T, dir, stdin, name string, args ...string) (stdoutStr string, stderrStr string, exitCode int) {
	t.Helper()
	return runCmdCore(t, dir, nil, stdin, name, args...)
}
