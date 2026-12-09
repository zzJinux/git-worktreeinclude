package engine

import (
	"reflect"
	"strings"
	"testing"
)

func TestScanPrefixesFromInclude(t *testing.T) {
	tests := []struct {
		name string
		body string
		want []string // nil means "full scan"
	}{
		{"empty body scans nothing extra", "", []string{}},
		{"comments and blanks only", "# c\n\n", []string{}},
		{"anchored file under dir", "src/conf.d/local.yaml\n", []string{"src/conf.d"}},
		{"leading slash stripped", "/src/buf/gen.py\n", []string{"src/buf"}},
		{"glob in last segment", "src/buf/*.py\n", []string{"src/buf"}},
		{"glob in middle segment stops prefix", "src/*/gen/x.py\n", []string{"src"}},
		{"double star in middle", "src/**/x\n", []string{"src"}},
		{"trailing slash with inner slash", "src/sendbird/gen/\n", []string{"src/sendbird"}},
		{"nested prefixes collapse", "src/buf/a\nsrc/buf/deep/b\nsrc/c\n", []string{"src"}},
		{"sibling prefixes kept sorted", "tests/x/a\nsrc/buf/b\n", []string{"src/buf", "tests/x"}},
		{"similar names do not collapse", "src/bu/a\nsrc/buf/b\n", []string{"src/bu", "src/buf"}},
		{"duplicates removed", "src/a/x\nsrc/a/y\n", []string{"src/a"}},
		{"negation neither widens nor narrows", "src/buf/*\n!*.tmp\n!src/buf/x\n", []string{"src/buf"}},
		{"crlf line endings", "src/buf/a\r\ntests/b/c\r\n", []string{"src/buf", "tests/b"}},
		{"unanchored pattern forces full scan", "src/buf/a\n*.env\n", nil},
		{"unanchored literal forces full scan", ".env\n", nil},
		{"directory-only pattern forces full scan", "foo/\n", nil},
		{"double star prefix forces full scan", "**/x\n", nil},
		{"glob in first segment forces full scan", "sr*/buf/a\n", nil},
		{"char class in first segment forces full scan", "[st]rc/buf/a\n", nil},
		{"backslash in first segment forces full scan", "\\#src/a\n", nil},
		{"escaped negation forces full scan", "\\!src/a\n", nil},
		{"anchored root file forces full scan", "/.env\n", nil},
		{"anchored root dir forces full scan", "/foo/\n", nil},
		{"dot segment forces full scan", "./src/a\n", nil},
		{"dotdot segment forces full scan", "../x/y\n", nil},
		{"empty segment forces full scan", "src//a\n", nil},
		{"leading whitespace forces full scan", " src/a/b\n", nil},
		{"trailing whitespace forces full scan", "src/a/b \n", nil},
		{"trailing tab forces full scan", "src/a/b\t\n", nil},
		{"bom forces full scan", "\ufeffsrc/a/b\n", nil},
		{"backslash later stops prefix", "src/a\\ b/c\n", []string{"src"}},
		{"comment with trailing space is skipped", "# note \nsrc/a/b\n", []string{"src/a"}},
		{"negation with trailing space is skipped", "!x \nsrc/a/b\n", []string{"src/a"}},
		{"indented hash is a pattern, not a comment", "  # x\nsrc/a/b\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := scanPrefixes([]byte(tt.body))
			if tt.want == nil {
				if ok {
					t.Fatalf("scanPrefixes(%q) = %q, want full scan", tt.body, got)
				}
				return
			}
			if !ok {
				t.Fatalf("scanPrefixes(%q) = full scan, want %q", tt.body, tt.want)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("scanPrefixes(%q) = %q, want %q", tt.body, got, tt.want)
			}
		})
	}
}

func TestScanPrefixesOverlongLineForcesFullScan(t *testing.T) {
	body := "src/a/b\n" + strings.Repeat("x", 2*1024*1024) + "\n"
	if got, ok := scanPrefixes([]byte(body)); ok {
		t.Fatalf("scanPrefixes(overlong) = %q, want full scan", got)
	}
}
