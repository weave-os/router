package translate

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (e *RequestEnvelope) rewriteGeminiForHandover(summary string) int {
	contents := gjson.GetBytes(e.body, "contents")
	if !contents.IsArray() {
		return 0
	}
	all := contents.Array()
	if len(all) == 0 {
		return 0
	}

	var latestUser gjson.Result
	for i := len(all) - 1; i >= 0; i-- {
		if role := all[i].Get("role").String(); role == "user" || role == "" {
			latestUser = all[i]
			break
		}
	}

	tagged := HandoverSummaryTag + summary
	summaryEntry := map[string]any{
		"role":  "model",
		"parts": []any{map[string]any{"text": tagged}},
	}
	summaryRaw, err := json.Marshal(summaryEntry)
	if err != nil {
		return 0
	}

	rebuilt := make([]string, 0, 2)
	rebuilt = append(rebuilt, string(summaryRaw))
	preserved := 0
	if latestUser.Exists() {
		if cleaned, keep := withoutGeminiFunctionResponses(latestUser); keep {
			rebuilt = append(rebuilt, cleaned)
			preserved = 1
		}
	}

	elided := max(len(all)-preserved, 0)

	newContents := "[" + strings.Join(rebuilt, ",") + "]"
	out, err := sjson.SetRawBytes(e.body, "contents", []byte(newContents))
	if err != nil {
		return 0
	}
	e.body = out
	return elided
}

func (e *RequestEnvelope) trimGeminiLastN(limit int) int {
	contents := gjson.GetBytes(e.body, "contents")
	if !contents.IsArray() {
		return 0
	}
	all := contents.Array()
	if len(all) <= limit {
		return 0
	}
	keep, boundaryPulledBack := recentMessagesWithUserTextBoundary(all, limit, FormatGemini)
	var rebuilt []string
	if boundaryPulledBack {
		rebuilt = append([]string{keep[0].Raw}, stripLeadingGeminiOrphanFunctionResponses(keep[1:])...)
	} else {
		rebuilt = stripLeadingGeminiOrphanFunctionResponses(keep)
	}
	newContents := "[" + strings.Join(rebuilt, ",") + "]"
	out, err := sjson.SetRawBytes(e.body, "contents", []byte(newContents))
	if err != nil {
		return 0
	}
	e.body = out
	return len(all) - len(rebuilt)
}

func stripLeadingGeminiOrphanFunctionResponses(kept []gjson.Result) []string {
	out := make([]string, 0, len(kept))
	for i, content := range kept {
		if i > 0 {
			out = append(out, content.Raw)
			continue
		}
		if cleaned, keep := withoutGeminiFunctionResponses(content); keep {
			out = append(out, cleaned)
		}
	}
	return out
}

func withoutGeminiFunctionResponses(content gjson.Result) (string, bool) {
	parts := content.Get("parts")
	if !parts.IsArray() {
		return content.Raw, true
	}
	keptParts := make([]string, 0, len(parts.Array()))
	dropped := false
	parts.ForEach(func(_, part gjson.Result) bool {
		if part.Get("functionResponse").Exists() || part.Get("function_response").Exists() {
			dropped = true
			return true
		}
		keptParts = append(keptParts, part.Raw)
		return true
	})
	if !dropped {
		return content.Raw, true
	}
	if len(keptParts) == 0 {
		return "", false
	}
	updated, err := sjson.SetRawBytes([]byte(content.Raw), "parts", []byte("["+strings.Join(keptParts, ",")+"]"))
	if err != nil {
		return content.Raw, true
	}
	return string(updated), true
}
