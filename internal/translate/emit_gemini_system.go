package translate

import "weave-os/router/internal/jsonpath"

func openAISystemTextParts(msgs jsonpath.Result) []string {
	var sysParts []string
	msgs.ForEach(func(_, msg jsonpath.Result) bool {
		if role := msg.Get("role").String(); role != "system" && role != "developer" {
			return true
		}
		content := msg.Get("content")
		switch content.Type {
		case jsonpath.String:
			if s := content.String(); s != "" {
				sysParts = append(sysParts, s)
			}
		case jsonpath.JSON:
			content.ForEach(func(_, part jsonpath.Result) bool {
				if part.Get("type").String() == "text" {
					if s := part.Get("text").String(); s != "" {
						sysParts = append(sysParts, s)
					}
				}
				return true
			})
		default:
		}
		return true
	})
	return sysParts
}
