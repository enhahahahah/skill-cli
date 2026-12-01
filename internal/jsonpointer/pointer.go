// Package jsonpointer resolves explicit bounded RFC6901 pointers without
// expressions, wildcard expansion, filesystem access or coercing scalar values.
package jsonpointer

import (
	"errors"
	"strconv"
	"strings"
)

func Validate(path string) error {
	if len(path) > 512 || strings.Count(path, "/") > 32 {
		return errors.New("JSON pointer exceeds limits")
	}
	if path == "" {
		return nil
	}
	if path[0] != '/' {
		return errors.New("JSON pointer must start with /")
	}
	for i := 0; i < len(path); i++ {
		if path[i] == '~' {
			if i+1 >= len(path) || (path[i+1] != '0' && path[i+1] != '1') {
				return errors.New("invalid JSON pointer escape")
			}
			i++
		}
	}
	return nil
}
func Lookup(value any, path string) (any, bool) {
	if Validate(path) != nil {
		return nil, false
	}
	if path == "" {
		return value, true
	}
	for _, part := range strings.Split(path[1:], "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch node := value.(type) {
		case map[string]any:
			var ok bool
			value, ok = node[part]
			if !ok {
				return nil, false
			}
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(node) || strconv.Itoa(i) != part {
				return nil, false
			}
			value = node[i]
		default:
			return nil, false
		}
	}
	return value, true
}
