package translate

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

var escapeNormalizeToolNames = map[string]struct{}{
	"edit":      {},
	"write":     {},
	"multiedit": {},
}

var editEscapableFields = map[string]struct{}{
	"old_string": {},
	"new_string": {},
	"content":    {},
}

func isEditToolName(name string) bool {
	_, ok := escapeNormalizeToolNames[strings.ToLower(name)]
	return ok
}

func normalizeEditArgumentsJSON(enabled bool, toolName, arguments string) string {
	if !enabled || !isEditToolName(toolName) || !strings.ContainsRune(arguments, '\\') {
		return arguments
	}
	dec := json.NewDecoder(strings.NewReader(arguments))
	dec.UseNumber()
	var input map[string]any
	if err := dec.Decode(&input); err != nil || input == nil {
		return arguments
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return arguments
	}
	if !normalizeEditEscapes(enabled, toolName, input) {
		return arguments
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(input); err != nil {
		return arguments
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func normalizeEditEscapes(enabled bool, toolName string, input any) bool {
	if !enabled || !isEditToolName(toolName) {
		return false
	}
	m, ok := input.(map[string]any)
	if !ok {
		return false
	}
	changed := rewriteAllowlistedFields(m)
	if edits, ok := m["edits"].([]any); ok {
		for _, e := range edits {
			entry, ok := e.(map[string]any)
			if !ok {
				continue
			}
			if rewriteAllowlistedFields(entry) {
				changed = true
			}
		}
	}
	return changed
}

func rewriteAllowlistedFields(m map[string]any) bool {
	changed := false
	for key, raw := range m {
		if _, allowed := editEscapableFields[key]; !allowed {
			continue
		}
		s, ok := raw.(string)
		if !ok {
			continue
		}
		updated := unescapeBackslashLiterals(s)
		if updated != s {
			m[key] = updated
			changed = true
		}
	}
	return changed
}

func unescapeBackslashLiterals(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	r := strings.NewReplacer(
		`\n`, "\n",
		`\t`, "\t",
		`\r`, "\r",
	)
	return r.Replace(s)
}
