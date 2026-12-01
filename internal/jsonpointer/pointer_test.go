package jsonpointer

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPointerEscapesRootNumbersAndAbsence(t *testing.T) {
	value := map[string]any{"": true, "a/b": map[string]any{"~1": []any{json.Number("9007199254740993"), nil}}, "01": "literal"}
	for _, tc := range []struct {
		path string
		want any
	}{{"/", true}, {"/01", "literal"}, {"/a~1b/~01/0", json.Number("9007199254740993")}, {"/a~1b/~01/1", nil}} {
		got, ok := Lookup(value, tc.path)
		if !ok || got != tc.want {
			t.Fatal(tc.path, got, ok)
		}
	}
	for _, bad := range []string{"/missing", "/a~1b/~01/01", "/a~1b/~01/+1", "/a~1b/~01/-1", "/a~1b/~01/-", "/bad~2", "relative", strings.Repeat("/x", 33)} {
		if _, ok := Lookup(value, bad); ok {
			t.Fatal("invalid/missing pointer resolved", bad)
		}
	}
	if got, ok := Lookup(value, ""); !ok || len(got.(map[string]any)) != 3 {
		t.Fatal("root pointer")
	}
}
