package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
)

type clientWrapperPolicy int

const (
	dropClientWrapperBlocks clientWrapperPolicy = iota
	stripLeadingClientWrappers
	keepTextAfterLeadingClientWrappers
)

func userPromptTextGJSON(content jsonpath.Result) string {
	return userPromptTextWithPolicy(content, dropClientWrapperBlocks)
}

func userPromptTextWithClientWrappers(content jsonpath.Result, normalizeKnownWrappers bool) string {
	policy := dropClientWrapperBlocks
	if normalizeKnownWrappers {
		policy = stripLeadingClientWrappers
	}
	return userPromptTextWithPolicy(content, policy)
}

func userPromptTextWithPolicy(content jsonpath.Result, policy clientWrapperPolicy) string {
	if !content.Exists() {
		return ""
	}
	if content.Type == jsonpath.String {
		if policy == stripLeadingClientWrappers {
			return WithoutLeadingClientInjectedText(content.String())
		}
		return content.String()
	}
	if !content.IsArray() {
		return ""
	}
	var b strings.Builder
	content.ForEach(func(_, block jsonpath.Result) bool {
		if block.Get("type").String() == "tool_result" {
			return true
		}
		text := block.Get("text").String()
		if text == "" {
			return true
		}
		if isClaudeCodeInjectedBlock(text) {
			switch policy {
			case dropClientWrapperBlocks:
				return true
			case keepTextAfterLeadingClientWrappers:
				text = WithoutLeadingClientInjectedText(text)
				if text == "" || isClaudeCodeInjectedBlock(text) {
					return true
				}
			default:
				text = WithoutLeadingClientInjectedText(text)
				if text == "" {
					return true
				}
			}
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
		return true
	})
	return b.String()
}
