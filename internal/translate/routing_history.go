package translate

import (
	"bytes"
	"strings"

	"weave-os/router/internal/jsonpath"
)

type RoutingHistoryProfile uint8

const (
	RoutingHistoryDefault RoutingHistoryProfile = iota
	RoutingHistoryClaudeCode
	RoutingHistoryOpenCode
)

func (e *RequestEnvelope) routingMessages(profile RoutingHistoryProfile) ([]ConversationMessage, bool) {
	if profile == RoutingHistoryClaudeCode {
		return e.ClaudeCodeRoutingMessages()
	}
	messages := e.ConversationMessages()
	projected := profile == RoutingHistoryOpenCode && projectOpenCodeBackgroundCompletions(messages)
	return messages, projected
}

func (e *RequestEnvelope) RoutingInput(profile RoutingHistoryProfile, promptText string) (string, []ConversationMessage) {
	messages, projected := e.routingMessages(profile)
	if projected {
		var userText []string
		for _, message := range messages {
			if message.Role == string(EscalationRoleUser) && message.Text != "" {
				userText = append(userText, message.Text)
			}
		}
		promptText = strings.Join(userText, "\n")
	}
	return promptText, messages
}

func (e *RequestEnvelope) RoutingEndsWithUserPrompt(profile RoutingHistoryProfile) bool {
	if profile == RoutingHistoryOpenCode {
		messages, projected := e.routingMessages(profile)
		if projected {
			for index := len(messages) - 1; index >= 0; index-- {
				last := messages[index]
				if last.Role == string(EscalationRoleSystem) || last.Role == string(EscalationRoleDeveloper) {
					continue
				}
				if _, completion := openCodeBackgroundCompletion(last.Text); last.Role == string(EscalationRoleAssistant) && completion {
					return false
				}
				break
			}
		}
	}
	return e.EndsWithUserPrompt()
}

func (e *RequestEnvelope) WithoutDevinSkillsCatalogs() *RequestEnvelope {
	if e == nil || e.format != FormatOpenAI || !bytes.Contains(e.body, []byte("available_skills")) {
		return e
	}
	var kept []string
	removed := 0
	jsonpath.GetBytes(e.body, "messages").ForEach(func(_, msg jsonpath.Result) bool {
		if msg.Get("role").String() == "user" && !msg.Get("tool_calls").Exists() &&
			isDevinSkillsCatalog(msg.Get("content")) {
			removed++
		} else {
			kept = append(kept, msg.Raw)
		}
		return true
	})
	if removed == 0 {
		return e
	}
	projected := e.Clone()
	projected.setMessages(kept, removed)
	return projected
}

func isDevinSkillsCatalog(content jsonpath.Result) bool {
	const open, closeTag = "<available_skills>", "</available_skills>"
	text := trimmedTextOnly(content)
	return strings.HasPrefix(text, open) && strings.HasSuffix(text, closeTag) &&
		strings.Count(text, open) == 1 && strings.Count(text, closeTag) == 1
}
