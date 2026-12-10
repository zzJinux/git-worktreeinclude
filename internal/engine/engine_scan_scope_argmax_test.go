package engine

import (
	"fmt"
	"strings"
	"testing"
)

// Every literal prefix becomes one argv pathspec of the SRC ls-files call, so
// an include file with enough distinct anchored directories would push argv
// past ARG_MAX (1 MiB on macOS) and fail the scoped run with exit 4, while
// the full scan copies the file. Above maxScopedPathspecBytes the engine
// scans the whole tree instead, so both runs agree.
func TestScanScope_ManyPrefixesExceedArgMax(t *testing.T) {
	const dir = "generated_directory_name_padding_padding_padding"
	var include strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&include, "%s/d%d/*.env\n", dir, i)
	}
	tc := scopeCase{setup: setupWith(include.String(), map[string]string{
		dir + "/d0/x.env": "A\n",
	})}
	scoped := runScopeCase(t, tc, false)
	full := runScopeCase(t, tc, true)
	if full.err != nil {
		t.Fatalf("full scan failed: %v", full.err)
	}
	if scoped.result.ScanScoped {
		t.Fatalf("scoped run kept %d prefixes, want a full scan", len(scoped.result.ScanPrefixes))
	}
	if scoped.err != nil || scoped.code != full.code || scoped.json != full.json {
		t.Fatalf("scoped: code=%d err=%.200v\nfull: code=%d\nscoped=%s\nfull=  %s",
			scoped.code, scoped.err, full.code, scoped.json, full.json)
	}
}
