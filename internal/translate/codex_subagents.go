package translate

import "strings"

func parseWeaveSubagents(text string) (action string, found bool, stripped string) {
	prefixEnd := leadingInjectedPrefixEnd(text)
	body := strings.TrimSpace(text[prefixEnd:])
	if !strings.HasPrefix(body, "$weave-subagents") && !strings.HasPrefix(body, "/weave-subagents") {
		return "", false, text
	}
	fields := strings.Fields(body)
	if fields[0] != "$weave-subagents" && fields[0] != "/weave-subagents" {
		return "", false, text
	}
	if len(fields) != 2 {
		return "", true, text[:prefixEnd]
	}
	return fields[1], true, text[:prefixEnd]
}

func (e *RequestEnvelope) ExtractWeaveSubagents() (string, bool) {
	var action string
	found, _ := e.extractLeadingCommandWithSource(func(text string, tool bool) (bool, string) {
		if tool {
			return false, text
		}
		var ok bool
		var stripped string
		action, ok, stripped = parseWeaveSubagents(text)
		return ok, stripped
	})
	return action, found
}
