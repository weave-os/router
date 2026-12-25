package translate

import "strings"

func parseCodexSubagents(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "$weave-subagents") && !strings.HasPrefix(text, "/weave-subagents") {
		return "", false
	}
	fields := strings.Fields(text)
	if fields[0] != "$weave-subagents" && fields[0] != "/weave-subagents" {
		return "", false
	}
	if len(fields) != 2 {
		return "", true
	}
	return fields[1], true
}

func (e *RequestEnvelope) ExtractCodexSubagents() (string, bool) {
	var action string
	found, _ := e.extractLeadingCommandWithSource(func(text string, tool bool) (bool, string) {
		if tool {
			return false, text
		}
		var ok bool
		action, ok = parseCodexSubagents(text)
		return ok, ""
	})
	return action, found
}
