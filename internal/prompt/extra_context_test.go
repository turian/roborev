package prompt

import (
	"strings"
	"testing"
)

func TestInsertContextSection_InsertsBeforeCurrentCommit(t *testing.T) {
	base := "header\n\n## Current Commit\nbody"
	out := InsertContextSection(base, "Augment", "hello")
	idxSection := indexOrFail(t, out, "## Augment")
	idxAnchor := indexOrFail(t, out, "## Current Commit")
	if idxSection > idxAnchor {
		t.Fatalf("expected inserted section before anchor; section=%d anchor=%d", idxSection, idxAnchor)
	}
}

func TestInsertContextSection_InsertsBeforeCommitRange(t *testing.T) {
	base := "header\n\n## Commit Range\nbody"
	out := InsertContextSection(base, "Augment", "hello")
	idxSection := indexOrFail(t, out, "## Augment")
	idxAnchor := indexOrFail(t, out, "## Commit Range")
	if idxSection > idxAnchor {
		t.Fatalf("expected inserted section before anchor; section=%d anchor=%d", idxSection, idxAnchor)
	}
}

func TestInsertContextSection_AppendsWhenNoAnchor(t *testing.T) {
	base := "header\n\nno anchors"
	out := InsertContextSection(base, "Augment", "hello")
	if out[:len(base)] != base {
		t.Fatalf("expected base prompt to remain prefix")
	}
	_ = indexOrFail(t, out, "## Augment")
}

func indexOrFail(t *testing.T, s, substr string) int {
	t.Helper()
	idx := strings.Index(s, substr)
	if idx == -1 {
		t.Fatalf("expected to find %q", substr)
	}
	return idx
}
