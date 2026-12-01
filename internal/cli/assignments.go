package cli

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

// Sugar stays in the CLI: gateway and runtime receive the same argument object
// as JSON input, without an extra schema request or any automatic invocation.
func invocationArgs(c *cobra.Command, fields, stringFields []string, raw string, limit int64) (map[string]any, error) {
	if len(fields)+len(stringFields) == 0 {
		return readArgs(raw, c.InOrStdin(), limit)
	}
	if c.Flags().Changed("args") {
		return nil, capability.InvalidArgument("key=value/--string cannot be combined with --args; choose one input mode")
	}
	return parseAssignments(fields, stringFields, limit)
}

func parseAssignments(fields, stringFields []string, limit int64) (map[string]any, error) {
	out := map[string]any{}
	var inputBytes int64
	add := func(field string, literal bool) error {
		inputBytes += int64(len(field))
		if inputBytes > limit {
			return capability.InvalidArgument("arguments exceed max-bytes")
		}
		key, text, ok := strings.Cut(field, "=")
		if !ok || key == "" || strings.TrimSpace(key) != key {
			return capability.InvalidArgument("arguments must use key=value; quote values containing spaces")
		}
		if _, exists := out[key]; exists {
			return capability.InvalidArgument("duplicate argument key; supply each field once")
		}
		var value any = text
		if !literal {
			decoder := json.NewDecoder(strings.NewReader(text))
			decoder.UseNumber()
			var decoded any
			if err := decoder.Decode(&decoded); err == nil && decoder.Decode(new(any)) == io.EOF {
				value = decoded
			} else if strings.HasPrefix(strings.TrimSpace(text), "{") || strings.HasPrefix(strings.TrimSpace(text), "[") || strings.HasPrefix(strings.TrimSpace(text), "\"") {
				return capability.InvalidArgument("malformed JSON argument value; use --string key=value for literal text or --args @file for complex input")
			}
		}
		out[key] = value
		return nil
	}
	for _, field := range fields {
		if err := add(field, false); err != nil {
			return nil, err
		}
	}
	for _, field := range stringFields {
		if err := add(field, true); err != nil {
			return nil, err
		}
	}
	b, err := json.Marshal(out)
	if err != nil || int64(len(b)) > limit {
		return nil, capability.InvalidArgument("arguments exceed max-bytes")
	}
	return out, nil
}
