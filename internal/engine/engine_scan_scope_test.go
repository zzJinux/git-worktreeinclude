package engine

// Tests in this file lock down that scoping the SRC enumeration to the
// include patterns' literal prefixes is invisible except for speed: for every
// fixture, `apply` with scoping produces the same exit code, eligible set,
// JSON report, and DST file tree as a forced full scan.

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/satococoa/git-worktreeinclude/internal/exitcode"
	"github.com/satococoa/git-worktreeinclude/internal/gitexec"
)

// scopeCase describes one equivalence fixture. setup populates a fresh
// SRC/DST pair and returns the apply options to use; it runs once per mode so
// that both runs start from identical, unmutated trees.
type scopeCase struct {
	setup func(t *testing.T, fx dstFixture) ApplyOptions

	// wantPrefixes is the scan scope the scoped run must report; nil means
	// the scoped run must fall back to a full scan.
	wantPrefixes []string
	// wantPaths is the expected eligible set (action paths, in order),
	// stated independently of either run.
	wantPaths []string
	wantCode  int
}

type scopeRun struct {
	result Result
	code   int
	err    error
	json   string
	tree   map[string]string
}

func runScopeCase(t *testing.T, tc scopeCase, fullScan bool) scopeRun {
	t.Helper()
	fx := setupDSTFixture(t)
	opts := tc.setup(t, fx)
	opts.From = fx.src
	if opts.Include == "" && !opts.IncludeStdin {
		opts.Include = ".worktreeinclude"
	}
	eng := &Engine{git: gitexec.NewRunner(), forceFullScan: fullScan}
	res, code, err := eng.Apply(context.Background(), fx.dst, opts)

	raw, mErr := json.Marshal(res)
	if mErr != nil {
		t.Fatalf("marshal result: %v", mErr)
	}
	return scopeRun{
		result: res,
		code:   code,
		err:    err,
		json:   normalizeRoots(t, string(raw), fx),
		tree:   snapshotTree(t, fx.dst),
	}
}

// normalizeRoots replaces the fixture's temp roots so reports from two
// different fixtures compare equal.
func normalizeRoots(t *testing.T, s string, fx dstFixture) string {
	t.Helper()
	for _, pair := range [][2]string{{fx.dst, "<DST>"}, {fx.src, "<SRC>"}} {
		if real, err := filepath.EvalSymlinks(pair[0]); err == nil {
			s = strings.ReplaceAll(s, real, pair[1])
		}
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}

// snapshotTree returns every regular file under root (excluding the .git
// file of the worktree) mapped to its content.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if rel == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

func actionPaths(actions []Action) []string {
	out := make([]string, 0, len(actions))
	for _, a := range actions {
		out = append(out, a.Path)
	}
	return out
}

// assertScopedMatchesFullScan runs tc with scoping and with a forced full
// scan on identical fixtures and requires identical outcomes.
func assertScopedMatchesFullScan(t *testing.T, tc scopeCase) {
	t.Helper()
	scoped := runScopeCase(t, tc, false)
	full := runScopeCase(t, tc, true)

	if scoped.err != nil || full.err != nil {
		t.Fatalf("Apply error: scoped=%v full=%v", scoped.err, full.err)
	}

	// The forced run must really be a full scan, and the scoped run must
	// use exactly the expected scope; otherwise equality is vacuous.
	if full.result.ScanScoped {
		t.Fatalf("forced full scan reported scoped prefixes %q", full.result.ScanPrefixes)
	}
	if tc.wantPrefixes == nil {
		if scoped.result.ScanScoped {
			t.Fatalf("scoped run used prefixes %q, want full scan", scoped.result.ScanPrefixes)
		}
	} else {
		if !scoped.result.ScanScoped {
			t.Fatalf("scoped run did a full scan, want prefixes %q", tc.wantPrefixes)
		}
		if !reflect.DeepEqual(scoped.result.ScanPrefixes, tc.wantPrefixes) {
			t.Fatalf("scoped prefixes = %q, want %q", scoped.result.ScanPrefixes, tc.wantPrefixes)
		}
	}

	if scoped.code != full.code {
		t.Fatalf("exit code: scoped=%d full=%d", scoped.code, full.code)
	}
	if scoped.code != tc.wantCode {
		t.Fatalf("exit code = %d, want %d (actions=%+v)", scoped.code, tc.wantCode, scoped.result.Actions)
	}
	gotPaths := actionPaths(scoped.result.Actions)
	if !reflect.DeepEqual(gotPaths, actionPaths(full.result.Actions)) {
		t.Fatalf("eligible set: scoped=%q full=%q", gotPaths, actionPaths(full.result.Actions))
	}
	if !reflect.DeepEqual(gotPaths, tc.wantPaths) {
		t.Fatalf("eligible set = %q, want %q", gotPaths, tc.wantPaths)
	}
	if scoped.json != full.json {
		t.Fatalf("JSON report differs:\nscoped=%s\nfull=  %s", scoped.json, full.json)
	}
	if !reflect.DeepEqual(scoped.tree, full.tree) {
		t.Fatalf("DST tree differs:\nscoped=%v\nfull=  %v", scoped.tree, full.tree)
	}
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
		}
		writeFile(t, p, content)
	}
}

// setupWith returns a setup that writes DST's .gitignore and include file and
// SRC's files. The DST .gitignore ignores everything the fixtures place, so
// eligibility is driven by the include patterns.
func setupWith(include string, src map[string]string) func(*testing.T, dstFixture) ApplyOptions {
	return func(t *testing.T, fx dstFixture) ApplyOptions {
		writeFile(t, filepath.Join(fx.dst, ".gitignore"), "*\n!.gitignore\n!README.md\n")
		writeFile(t, filepath.Join(fx.dst, ".worktreeinclude"), include)
		writeTree(t, fx.src, src)
		return ApplyOptions{}
	}
}

// bigIgnoredTree stands in for a large ignored tree (e.g. a virtualenv) that
// no pattern can match.
var bigIgnoredTree = map[string]string{
	".venv/lib/site/a.py": "A\n",
	".venv/lib/site/b.py": "B\n",
}

func merge(maps ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range maps {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func TestScanScope_AnchoredOnlyIsScoped(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: func(t *testing.T, fx dstFixture) ApplyOptions {
			opts := setupWith("src/buf/*.py\n/tests/conf/local.yaml\n", merge(bigIgnoredTree, map[string]string{
				"src/buf/gen.py":        "GEN\n",
				"src/buf/sub/deep.py":   "DEEP\n",
				"other/buf/gen.py":      "OTHER\n",
				"tests/conf/local.yaml": "SRC\n",
			}))(t, fx)
			// A differing DST copy must still be reported as a conflict.
			writeTree(t, fx.dst, map[string]string{"tests/conf/local.yaml": "DST\n"})
			return opts
		},
		wantPrefixes: []string{"src/buf", "tests/conf"},
		// "*" does not cross "/", so src/buf/sub/deep.py is not eligible.
		wantPaths: []string{"src/buf/gen.py", "tests/conf/local.yaml"},
		wantCode:  exitcode.Conflict,
	})
}

func TestScanScope_OneUnanchoredPatternForcesFullScan(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("src/buf/*.py\n*.env\n", merge(bigIgnoredTree, map[string]string{
			"src/buf/gen.py": "GEN\n",
			"other/x.env":    "X\n",
		})),
		wantPaths: []string{"other/x.env", "src/buf/gen.py"},
		wantCode:  exitcode.OK,
	})
}

func TestScanScope_DirectoryOnlyPatternForcesFullScan(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("foo/\n", map[string]string{
			"foo/b":      "B\n",
			"deep/foo/a": "A\n",
		}),
		wantPaths: []string{"deep/foo/a", "foo/b"},
		wantCode:  exitcode.OK,
	})
}

func TestScanScope_LeadingDoubleStarForcesFullScan(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("**/x\n", map[string]string{
			"x":      "ROOT\n",
			"deep/x": "DEEP\n",
		}),
		wantPaths: []string{"deep/x", "x"},
		wantCode:  exitcode.OK,
	})
}

func TestScanScope_GlobInFirstSegmentForcesFullScan(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("s*/a.txt\n", map[string]string{
			"src/a.txt": "SRC\n",
			"sx/a.txt":  "SX\n",
			"q/a.txt":   "Q\n",
		}),
		wantPaths: []string{"src/a.txt", "sx/a.txt"},
		wantCode:  exitcode.OK,
	})
}

func TestScanScope_BackslashInFirstSegmentForcesFullScan(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("\\#src/a.txt\n", map[string]string{
			"#src/a.txt": "HASH\n",
		}),
		wantPaths: []string{"#src/a.txt"},
		wantCode:  exitcode.OK,
	})
}

func TestScanScope_NegationsOnlySubtract(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("src/buf/*\n!src/buf/keep.txt\n!*.tmp\n!other/a.txt\n", map[string]string{
			"src/buf/a.txt":    "A\n",
			"src/buf/keep.txt": "KEEP\n",
			"src/buf/b.tmp":    "TMP\n",
			"other/a.txt":      "OTHER\n",
		}),
		wantPrefixes: []string{"src/buf"},
		wantPaths:    []string{"src/buf/a.txt"},
		wantCode:     exitcode.OK,
	})
}

func TestScanScope_LiteralMissingAtSRCStillReported(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("src/conf.d/local.yaml\nsrc/conf.d/absent.yaml\n", map[string]string{
			"src/conf.d/local.yaml": "L\n",
		}),
		wantPrefixes: []string{"src/conf.d"},
		wantPaths:    []string{"src/conf.d/absent.yaml", "src/conf.d/local.yaml"},
		wantCode:     exitcode.OK,
	})
}

func TestScanScope_PrefixDirectoryAbsentAtSRC(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("nope/dir/*.txt\nsrc/buf/*.py\n", map[string]string{
			"src/buf/gen.py": "GEN\n",
		}),
		wantPrefixes: []string{"nope/dir", "src/buf"},
		wantPaths:    []string{"src/buf/gen.py"},
		wantCode:     exitcode.OK,
	})
}

func TestScanScope_NoPositivePatternScansNothing(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("# only comments\n!src/a\n", map[string]string{
			"src/a": "A\n",
		}),
		wantPrefixes: []string{},
		wantPaths:    []string{},
		wantCode:     exitcode.OK,
	})
}

func TestScanScope_CustomIncludeFileDrivesScope(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: func(t *testing.T, fx dstFixture) ApplyOptions {
			setupWith("*\n", map[string]string{
				"conf/a.yaml":  "A\n",
				"other/b.yaml": "B\n",
			})(t, fx)
			writeFile(t, filepath.Join(fx.dst, ".alt-include"), "conf/*.yaml\n")
			return ApplyOptions{Include: ".alt-include"}
		},
		wantPrefixes: []string{"conf"},
		wantPaths:    []string{"conf/a.yaml"},
		wantCode:     exitcode.OK,
	})
}

func TestScanScope_StdinIncludeDrivesScope(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: func(t *testing.T, fx dstFixture) ApplyOptions {
			setupWith("*\n", map[string]string{
				"conf/a.yaml":  "A\n",
				"other/b.yaml": "B\n",
			})(t, fx)
			return ApplyOptions{Include: "-", IncludeStdin: true, IncludeReader: strings.NewReader("conf/*.yaml\n")}
		},
		wantPrefixes: []string{"conf"},
		wantPaths:    []string{"conf/a.yaml"},
		wantCode:     exitcode.OK,
	})
}

// caseInsensitiveFS reports whether dir's filesystem folds case.
func caseInsensitiveFS(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "CaseProbe")
	writeFile(t, probe, "")
	defer func() { _ = os.Remove(probe) }()
	_, err := os.Stat(filepath.Join(dir, "caseprobe"))
	return err == nil
}

// The include matcher folds case according to the filesystem it runs on, so
// the scoped scan must find case-differing directories whatever DST's
// core.ignorecase says. The concrete copy is only asserted where the
// filesystem folds case; equivalence is asserted everywhere.
func TestScanScope_IgnoreCaseFindsCaseDifferingDirectories(t *testing.T) {
	for _, ignorecase := range []string{"true", "false"} {
		t.Run("core.ignorecase="+ignorecase, func(t *testing.T) {
			want := []string{}
			if caseInsensitiveFS(t, os.TempDir()) {
				want = []string{"Src/Buf/gen.py"}
			}
			assertScopedMatchesFullScan(t, scopeCase{
				setup: func(t *testing.T, fx dstFixture) ApplyOptions {
					runGit(t, fx.dst, "config", "core.ignorecase", ignorecase)
					return setupWith("src/buf/*.py\n", map[string]string{
						"Src/Buf/gen.py": "GEN\n",
					})(t, fx)
				},
				wantPrefixes: []string{"src/buf"},
				wantPaths:    want,
				wantCode:     exitcode.OK,
			})
		})
	}
}

// Inherited pathspec-behaviour env vars must not make the scoped scan differ
// from the full scan. (Both currently fail in the include matcher's
// check-ignore, which rejects pathspec magic; the point is that the scoped
// scan must not turn that error into a silent empty result.)
func TestScanScope_InheritedPathspecEnvMatchesFullScan(t *testing.T) {
	for _, key := range []string{
		"GIT_LITERAL_PATHSPECS",
		"GIT_GLOB_PATHSPECS",
		"GIT_NOGLOB_PATHSPECS",
		"GIT_ICASE_PATHSPECS",
	} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "1")
			tc := scopeCase{setup: setupWith("src/buf/*.py\n", map[string]string{
				"src/buf/gen.py": "GEN\n",
			})}
			scoped := runScopeCase(t, tc, false)
			full := runScopeCase(t, tc, true)
			if scoped.code != full.code || (scoped.err == nil) != (full.err == nil) {
				t.Fatalf("scoped: code=%d err=%v; full: code=%d err=%v", scoped.code, scoped.err, full.code, full.err)
			}
			if scoped.json != full.json {
				t.Fatalf("JSON report differs:\nscoped=%s\nfull=  %s", scoped.json, full.json)
			}
		})
	}
}

func TestScanScope_CommentWithTrailingSpaceStaysScoped(t *testing.T) {
	assertScopedMatchesFullScan(t, scopeCase{
		setup: setupWith("# generated stubs \nsrc/buf/*.py\n!src/buf/skip.py \n", map[string]string{
			"src/buf/gen.py":  "GEN\n",
			"src/buf/skip.py": "SKIP\n",
		}),
		wantPrefixes: []string{"src/buf"},
		// Git strips the negation's unescaped trailing space, so it still
		// excludes skip.py.
		wantPaths: []string{"src/buf/gen.py"},
		wantCode:  exitcode.OK,
	})
}
