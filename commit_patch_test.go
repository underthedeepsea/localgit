package main

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestPatchLineNumbersAndMetadata(t *testing.T) {
	data := strings.Join([]string{
		"diff --git a/main.go b/main.go",
		"--- a/main.go",
		"+++ b/main.go",
		"@@ -24,3 +30,4 @@ func example() {",
		" context",
		"---old value",
		"+++new value",
		"+extra value",
		" last",
		"\\ No newline at end of file",
		"@@ -90,0 +99 @@",
		"+inserted",
	}, "\n")
	patch, err := parseGitPatch(data)
	if err != nil {
		t.Fatal(err)
	}
	if patch.Added != 3 || patch.Removed != 1 || len(patch.Hunks) != 2 {
		t.Fatalf("unexpected patch totals: %+v", patch)
	}
	want := []patchLine{
		{Before: 24, After: 30, Text: "context"},
		{Before: 25, Marker: "−", Kind: "removed", Text: "--old value"},
		{After: 31, Marker: "+", Kind: "added", Text: "++new value"},
		{After: 32, Marker: "+", Kind: "added", Text: "extra value"},
		{Before: 26, After: 33, Text: "last"},
		{Kind: "note", Text: "文件末尾没有换行符"},
	}
	if len(patch.Hunks[0].Lines) != len(want) || len(patch.Hunks[1].Lines) != 1 {
		t.Fatalf("unexpected hunk sizes: %+v", patch)
	}
	for i, row := range patch.Hunks[0].Lines {
		if row != want[i] {
			t.Fatalf("row %d: got %+v, want %+v", i, row, want[i])
		}
	}
	if row := patch.Hunks[1].Lines[0]; row.Before != 0 || row.After != 99 {
		t.Fatalf("pure addition row: %+v", row)
	}

	limitedPatch := "@@ -0,0 +1," + strconv.Itoa(diffLineLimit+1) + " @@\n" + strings.Repeat("+line\n", diffLineLimit+1)
	if _, err := parseGitPatch(limitedPatch); !errors.Is(err, errObjectLimit) {
		t.Fatalf("expected line limit, got %v", err)
	}
}
