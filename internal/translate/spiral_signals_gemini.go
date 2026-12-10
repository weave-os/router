package translate

import (
	"strings"

	"github.com/tidwall/gjson"
)

func isGeminiUserRole(role string) bool {
	return role == "user" || role == ""
}

func isGeminiToolResponseRole(role string) bool {
	return role == "user" || role == "" || role == "function"
}

func geminiToolResultErrors(body []byte) ToolResultErrorStats {
	var stats ToolResultErrorStats
	contents := gjson.GetBytes(body, "contents")
	if !contents.IsArray() {
		return stats
	}
	contents.ForEach(func(_, content gjson.Result) bool {
		if !isGeminiToolResponseRole(content.Get("role").String()) {
			return true
		}
		parts := content.Get("parts")
		if !parts.IsArray() {
			return true
		}
		parts.ForEach(func(_, part gjson.Result) bool {
			fr := extractGeminiFunctionResponse(part)
			if !fr.Exists() {
				return true
			}
			stats.Total++
			if geminiFunctionResponseIsErrored(fr) {
				stats.Errored++
				stats.TrailingErrStreak++
			} else {
				stats.TrailingErrStreak = 0
			}
			return true
		})
		return true
	})
	return stats
}

func geminiFunctionResponseIsErrored(fr gjson.Result) bool {
	resp := fr.Get("response")
	if !resp.Exists() {
		return false
	}
	if resp.Get("is_error").Bool() || resp.Get("isError").Bool() {
		return true
	}
	if errField := resp.Get("error"); isTruthyGeminiErrorField(errField) {
		return true
	}
	var builder strings.Builder
	appendJSONStrings(&builder, resp, toolResultErrorScanLimit)
	text := builder.String()
	if len(text) > toolResultErrorScanLimit {
		text = text[:toolResultErrorScanLimit]
	}
	for _, marker := range toolResultErrorMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func isTruthyGeminiErrorField(field gjson.Result) bool {
	if !field.Exists() || field.Type == gjson.Null {
		return false
	}
	switch field.Type {
	case gjson.False:
		return false
	case gjson.True:
		return true
	case gjson.String:
		return strings.TrimSpace(field.String()) != ""
	case gjson.Number:
		return field.Float() != 0
	default:
		if field.IsObject() || field.IsArray() {
			nonEmpty := false
			field.ForEach(func(_, _ gjson.Result) bool {
				nonEmpty = true
				return false
			})
			return nonEmpty
		}
		return strings.TrimSpace(field.Raw) != ""
	}
}

func appendJSONStrings(builder *strings.Builder, value gjson.Result, limit int) {
	if builder.Len() >= limit {
		return
	}
	switch {
	case value.Type == gjson.String:
		if builder.Len() > 0 {
			builder.WriteByte('\n')
		}
		builder.WriteString(value.String())
	case value.IsObject() || value.IsArray():
		value.ForEach(func(_, child gjson.Result) bool {
			appendJSONStrings(builder, child, limit)
			return builder.Len() < limit
		})
	}
}

func geminiAssistantToolCallOutcomes(body []byte) []ToolCallOutcome {
	contents := gjson.GetBytes(body, "contents")
	if !contents.IsArray() {
		return nil
	}
	var out []ToolCallOutcome
	pendingByID := make(map[string]int)
	pendingByName := make(map[string][]int)
	contents.ForEach(func(_, content gjson.Result) bool {
		parts := content.Get("parts")
		if !parts.IsArray() {
			return true
		}
		role := content.Get("role").String()
		if role == "model" {
			recordGeminiModelCalls(parts, &out, pendingByID, pendingByName)
			return true
		}
		if isGeminiToolResponseRole(role) {
			resolveGeminiFunctionResponses(parts, out, pendingByID, pendingByName)
		}
		return true
	})
	return out
}

func recordGeminiModelCalls(parts gjson.Result, out *[]ToolCallOutcome, pendingByID map[string]int, pendingByName map[string][]int) {
	parts.ForEach(func(_, part gjson.Result) bool {
		fc := extractGeminiFunctionCall(part)
		if !fc.Exists() {
			return true
		}
		name := fc.Get("name").String()
		if name == "" {
			return true
		}
		idx := len(*out)
		*out = append(*out, ToolCallOutcome{Name: name})
		if id := fc.Get("id").String(); id != "" {
			pendingByID[id] = idx
		}
		pendingByName[name] = append(pendingByName[name], idx)
		return true
	})
}

func resolveGeminiFunctionResponses(parts gjson.Result, out []ToolCallOutcome, pendingByID map[string]int, pendingByName map[string][]int) {
	parts.ForEach(func(_, part gjson.Result) bool {
		fr := extractGeminiFunctionResponse(part)
		if !fr.Exists() {
			return true
		}
		idx, found := matchGeminiPendingCall(fr, out, pendingByID, pendingByName)
		if !found {
			return true
		}
		out[idx].Resolved = true
		out[idx].Errored = geminiFunctionResponseIsErrored(fr)
		return true
	})
}

func matchGeminiPendingCall(fr gjson.Result, out []ToolCallOutcome, pendingByID map[string]int, pendingByName map[string][]int) (int, bool) {
	if id := fr.Get("id").String(); id != "" {
		if idx, ok := pendingByID[id]; ok && !out[idx].Resolved {
			delete(pendingByID, id)
			return idx, true
		}
		return 0, false
	}
	name := fr.Get("name").String()
	queue := pendingByName[name]
	for len(queue) > 0 {
		idx := queue[0]
		queue = queue[1:]
		if !out[idx].Resolved {
			pendingByName[name] = queue
			return idx, true
		}
	}
	pendingByName[name] = queue
	return 0, false
}

func geminiAssistantToolCallFilePaths(body []byte) []ToolCallFilePath {
	contents := gjson.GetBytes(body, "contents")
	if !contents.IsArray() {
		return nil
	}
	var out []ToolCallFilePath
	contents.ForEach(func(_, content gjson.Result) bool {
		if content.Get("role").String() != "model" {
			return true
		}
		parts := content.Get("parts")
		if !parts.IsArray() {
			return true
		}
		parts.ForEach(func(_, part gjson.Result) bool {
			fc := extractGeminiFunctionCall(part)
			if !fc.Exists() {
				return true
			}
			name := fc.Get("name").String()
			if name == "" {
				return true
			}
			path := fc.Get("args.file_path").String()
			if path == "" {
				path = fc.Get("args.notebook_path").String()
			}
			if path == "" {
				return true
			}
			out = append(out, ToolCallFilePath{Name: name, Path: path})
			return true
		})
		return true
	})
	return out
}

func geminiTrailingAssistantMonologue(body []byte) int {
	contents := gjson.GetBytes(body, "contents")
	if !contents.IsArray() {
		return 0
	}
	all := contents.Array()
	streak := 0
	for i := len(all) - 1; i >= 0; i-- {
		content := all[i]
		switch content.Get("role").String() {
		case "model":
			if geminiHasFunctionCall(content) {
				return streak
			}
			streak++
		case "user", "", "function":
			if geminiUserHasNonFunctionResponsePart(content) {
				return streak
			}
		}
	}
	return streak
}

func geminiHasFunctionCall(content gjson.Result) bool {
	parts := content.Get("parts")
	if !parts.IsArray() {
		return false
	}
	has := false
	parts.ForEach(func(_, part gjson.Result) bool {
		if !extractGeminiFunctionCall(part).Exists() {
			return true
		}
		has = true
		return false
	})
	return has
}

func geminiUserHasNonFunctionResponsePart(content gjson.Result) bool {
	parts := content.Get("parts")
	if !parts.IsArray() {
		return false
	}
	has := false
	parts.ForEach(func(_, part gjson.Result) bool {
		if extractGeminiFunctionResponse(part).Exists() {
			return true
		}
		has = true
		return false
	})
	return has
}
