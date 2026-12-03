package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestAssignmentsTypesAndLiteralStrings(t *testing.T) {
	got, err := parseAssignments([]string{"a=2", "b=-3.5", "large=9007199254740993", "ok=true", "empty=", "nothing=null", "q=login issue", "expr=a=b", "items=[1,true]", "body={\"name\":\"Mochi\"}"}, []string{"id=42", "enabled=false"}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if got["a"] != json.Number("2") || got["large"] != json.Number("9007199254740993") || got["ok"] != true || got["nothing"] != nil || got["q"] != "login issue" || got["expr"] != "a=b" || got["id"] != "42" || got["enabled"] != "false" || got["empty"] != "" {
		t.Fatal(got)
	}
	if len(got["items"].([]any)) != 2 || got["body"].(map[string]any)["name"] != "Mochi" {
		t.Fatal(got)
	}
}
func TestInvalidAssignments(t *testing.T) {
	for _, fields := range [][]string{{"a"}, {"=x"}, {" a=x"}, {"a=1", "a=2"}, {"body={oops"}, {"items=[1"}} {
		if _, err := parseAssignments(fields, nil, 1024); err == nil {
			t.Fatal("accepted", fields)
		}
	}
	if _, err := parseAssignments([]string{"a=1"}, []string{"a=2"}, 1024); err == nil {
		t.Fatal("duplicate string field")
	}
	if _, err := parseAssignments([]string{"long=" + strings.Repeat("x", 50)}, nil, 20); err == nil {
		t.Fatal("input size ignored")
	}
	if _, err := parseAssignments([]string{"a=1"}, nil, 3); err == nil {
		t.Fatal("encoded size ignored")
	}
}
func TestAssignmentModeConflictsFailBeforeConfig(t *testing.T) {
	for _, dry := range []bool{false, true} {
		cmd := NewCommand()
		var out bytes.Buffer
		cmd.SetOut(&out)
		args := []string{"--config", "missing-config.json", "call", "demo.add", "a=2", "--args", "{}"}
		if dry {
			args = append(args, "--dry-run")
		}
		cmd.SetArgs(args)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "cannot be combined") {
			t.Fatal(err, out.String())
		}
	}
}
