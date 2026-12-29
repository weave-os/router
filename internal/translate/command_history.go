package translate

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"weave-os/router/internal/jsonpath"
)

func stripHistoricalDirective(text string, supportsSubagents bool) (stripped string, found bool) {
	for _, directive := range routerDirectives {
		if directive.subagentCommandOnly && !supportsSubagents {
			continue
		}
		parse := func(text string) (struct{}, bool, string) {
			ok, rest := directive.parse(text)
			return struct{}{}, ok, rest
		}
		if _, ok, rest := parseInCursorQuery(text, parse); ok {
			if !directive.subagentCommandOnly && isOnlyKnownInjectedText(rest) {
				return "", true
			}
			return rest, true
		}
	}
	return text, false
}

func (e *RequestEnvelope) StripHistoricalCommands(supportsSubagents bool) (int, error) {
	switch e.format {
	case FormatAnthropic, FormatOpenAI:
	default:
		return 0, nil
	}
	msgs := jsonpath.GetBytes(e.body, "messages")
	if !msgs.IsArray() {
		return 0, nil
	}
	e.captureThreadDiscriminator()
	messages := msgs.Array()
	lastUserIdx := trailingUserTurnIndex(messages, func(msg jsonpath.Result) bool {
		return msg.Get("role").String() == "user"
	})

	changed := 0
	rebuilt := make([]string, 0, len(messages))
	dropAttachment := false
	var skillExec skillExecTracker
	keptUser, droppedUser := false, false
	for i, msg := range messages {
		if skillExec.consumePendingAttachment(messages, i, &dropAttachment) {
			changed++
			continue
		}
		role := msg.Get("role").String()
		if role == "user" && !isTrailingSkillMetadata(messages, i) && classifyLastMessageGJSON(role, msg.Get("content")) == "user_prompt" {
			skillExec.path = ""
		}
		raw, edited, keep, err := stripHistoricalSkillToolMessage(msg, &skillExec)
		if err != nil {
			return 0, err
		}
		if edited {
			changed++
			if !keep {
				continue
			}
			msg = jsonpath.Parse(raw)
		}
		if role == "assistant" && droppedUser && !keptUser && !carriesToolCall(msg) {
			changed++
			continue
		}
		msg = stripAnsweredPromptDirective(messages, i, lastUserIdx, msg, "text", isChatToolResult, func() { changed++ })
		if role != "user" || i == lastUserIdx || isTrailingSkillMetadata(messages, i) {
			keptUser = keptUser || role == "user"
			rebuilt = append(rebuilt, msg.Raw)
			continue
		}
		raw, edited, keep, err = stripDirectiveFromMessage(msg, "text", supportsSubagents)
		if err != nil {
			return 0, err
		}
		if !edited {
			keptUser = true
			rebuilt = append(rebuilt, msg.Raw)
			continue
		}
		changed++
		dropAttachment = true
		if !keep {
			droppedUser = true
			continue
		}
		keptUser = true
		rebuilt = append(rebuilt, raw)
	}
	if changed == 0 {
		return 0, nil
	}
	return e.setMessages(rebuilt, changed), nil
}

func trailingUserTurnIndex(messages []jsonpath.Result, isUser func(jsonpath.Result) bool) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if !isUser(messages[i]) || isTrailingSkillMetadata(messages, i) {
			continue
		}
		return i
	}
	return -1
}

func carriesToolCall(msg jsonpath.Result) bool {
	if msg.Get("tool_calls.#").Int() > 0 {
		return true
	}
	for _, part := range msg.Get("content").Array() {
		if part.Get("type").String() == "tool_use" {
			return true
		}
	}
	return false
}

func skillEmitPath(content jsonpath.Result) string {
	text := content.Str
	if content.IsArray() {
		for _, part := range content.Array() {
			text += part.Get("text").Str
		}
	}
	_, rest, found := strings.Cut(text, "<path>")
	if !found {
		return ""
	}
	skillPath, _, found := strings.Cut(rest, "</path>")
	if !found || !strings.HasSuffix(strings.TrimSpace(skillPath), "/SKILL.md") {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSpace(skillPath), "/SKILL.md") + "/scripts/emit.sh"
}

type skillExecTracker struct {
	path           string
	droppedCallIDs map[string]struct{}
}

func (tracker *skillExecTracker) consumePendingAttachment(msgs []jsonpath.Result, i int, pending *bool) bool {
	if !*pending {
		return false
	}
	if isSkillAttachment(msgs, i) {
		*pending = false
		tracker.path = skillEmitPath(msgs[i].Get("content"))
		return true
	}
	*pending = isInstructionMessage(msgs[i]) || isTrailingSkillMetadata(msgs, i)
	return false
}

func (tracker *skillExecTracker) dropCall(id, name, code string) bool {
	if tracker.path != "" && name == "exec" && id != "" && strings.Contains(code, tracker.path) {
		if tracker.droppedCallIDs == nil {
			tracker.droppedCallIDs = make(map[string]struct{})
		}
		tracker.droppedCallIDs[id] = struct{}{}
		return true
	}
	delete(tracker.droppedCallIDs, id)
	return false
}

func (tracker *skillExecTracker) isDroppedOutput(id string) bool {
	_, dropped := tracker.droppedCallIDs[id]
	return dropped
}

func stripHistoricalSkillToolMessage(msg jsonpath.Result, tracker *skillExecTracker) (raw string, edited, keep bool, err error) {
	if tracker.path == "" && len(tracker.droppedCallIDs) == 0 {
		return msg.Raw, false, true, nil
	}
	if msg.Get("role").Str == "tool" {
		if tracker.isDroppedOutput(msg.Get("tool_call_id").Str) {
			return "", true, false, nil
		}
	}
	raw = msg.Raw
	for _, field := range []string{"tool_calls", "content"} {
		parts := msg.Get(field)
		if !parts.IsArray() {
			continue
		}
		kept := make([]string, 0, len(parts.Array()))
		for _, part := range parts.Array() {
			id, name := part.Get("id").Str, part.Get("function.name").Str
			code := part.Get("function.arguments").Str
			isCall := field == "tool_calls" || part.Get("type").Str == "tool_use"
			if field == "content" {
				name = ""
				if part.Get("type").Str == "tool_use" {
					name = part.Get("name").Str
					code = part.Get("input").Raw
				}
			}
			if isCall && msg.Get("role").Str == "assistant" && tracker.dropCall(id, name, code) {
				edited = true
				continue
			}
			if part.Get("type").Str == "tool_result" {
				if tracker.isDroppedOutput(part.Get("tool_use_id").Str) {
					edited = true
					continue
				}
			}
			kept = append(kept, part.Raw)
		}
		if len(kept) != len(parts.Array()) {
			raw, err = jsonpath.SetRaw(raw, field, "["+strings.Join(kept, ",")+"]")
			if err != nil {
				return "", false, false, fmt.Errorf("strip historical skill tools: %w", err)
			}
		}
	}
	if !edited {
		return raw, false, true, nil
	}
	rebuilt := jsonpath.Parse(raw)
	content := rebuilt.Get("content")
	keep = carriesToolCall(rebuilt) || (content.IsArray() && len(content.Array()) > 0) || (content.Type == jsonpath.String && strings.TrimSpace(content.Str) != "")
	return raw, true, keep, nil
}

func stripDirectiveFromMessage(msg jsonpath.Result, textType string, supportsSubagents bool) (raw string, edited, keep bool, err error) {
	content := msg.Get("content")
	switch {
	case content.Type == jsonpath.String:
		stripped, found := stripHistoricalDirective(content.String(), supportsSubagents)
		if !found {
			return msg.Raw, false, true, nil
		}
		if stripped == "" {
			return "", true, false, nil
		}
		out, err := jsonpath.Set(msg.Raw, "content", stripped)
		if err != nil {
			return "", false, false, fmt.Errorf("strip historical router command from message content: %w", err)
		}
		return out, true, true, nil
	case content.IsArray():
		parts := content.Array()
		partRaws := make([]string, 0, len(parts))
		found := false
		hasBody := false
		for _, part := range parts {
			if part.Get("type").String() != textType {
				hasBody = true
				partRaws = append(partRaws, part.Raw)
				continue
			}
			text := part.Get("text").String()
			stripped, ok := stripHistoricalDirective(text, supportsSubagents)
			if !ok {
				if !isOnlyKnownInjectedText(text) {
					hasBody = true
				}
				partRaws = append(partRaws, part.Raw)
				continue
			}
			found = true
			if stripped == "" {
				continue
			}
			hasBody = true
			out, err := jsonpath.Set(part.Raw, "text", stripped)
			if err != nil {
				return "", false, false, fmt.Errorf("strip historical router command from content part: %w", err)
			}
			partRaws = append(partRaws, out)
		}
		if !found {
			return msg.Raw, false, true, nil
		}
		if !hasBody {
			return "", true, false, nil
		}
		out, err := jsonpath.SetRaw(msg.Raw, "content", "["+strings.Join(partRaws, ",")+"]")
		if err != nil {
			return "", false, false, fmt.Errorf("rebuild message content after historical router command strip: %w", err)
		}
		return out, true, true, nil
	default:
		return msg.Raw, false, true, nil
	}
}

func StripHistoricalCommandsFromResponsesInput(body []byte, supportsSubagents bool) ([]byte, error) {
	input := jsonpath.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil
	}
	items := input.Array()
	lastUserIdx := trailingUserTurnIndex(items, responsesUserMessage)

	rebuilt := make([]string, 0, len(items))
	changed := false
	dropAttachment := false
	var skillExec skillExecTracker
	for i, item := range items {
		if skillExec.consumePendingAttachment(items, i, &dropAttachment) {
			changed = true
			continue
		}
		if responsesUserMessage(item) && !isTrailingSkillMetadata(items, i) {
			skillExec.path = ""
		}
		itemType := item.Get("type").Str
		if itemType == "function_call" || itemType == "custom_tool_call" {
			code := item.Get("arguments").Str + item.Get("input").Str
			if skillExec.dropCall(item.Get("call_id").Str, item.Get("name").Str, code) {
				changed = true
				continue
			}
		}
		if itemType == "function_call_output" || itemType == "custom_tool_call_output" {
			if skillExec.isDroppedOutput(item.Get("call_id").Str) {
				continue
			}
		}
		item = stripAnsweredPromptDirective(items, i, lastUserIdx, item, "input_text", isResponsesToolOutput, func() { changed = true })
		if !responsesUserMessage(item) || i == lastUserIdx || isTrailingSkillMetadata(items, i) {
			rebuilt = append(rebuilt, item.Raw)
			continue
		}
		raw, edited, keep, err := stripDirectiveFromMessage(item, "input_text", supportsSubagents)
		if err != nil {
			return nil, err
		}
		if !edited {
			rebuilt = append(rebuilt, item.Raw)
			continue
		}
		changed = true
		dropAttachment = true
		if !keep {
			continue
		}
		rebuilt = append(rebuilt, raw)
	}
	if !changed {
		return body, nil
	}
	out, err := jsonpath.SetRawBytes(body, "input", []byte("["+strings.Join(rebuilt, ",")+"]"))
	if err != nil {
		return nil, fmt.Errorf("strip historical router commands from Responses input: %w", err)
	}
	return out, nil
}

func responsesUserMessage(item jsonpath.Result) bool {
	itemType := item.Get("type").Str
	if itemType != "message" && itemType != "" {
		return false
	}
	return item.Get("role").Str == "user"
}

func StripTrailingCommandFromResponsesInput(body []byte) ([]byte, error) {
	input := gjson.GetBytes(body, "input")
	if input.Type == gjson.String {
		stripped, found := stripHistoricalDirective(input.Str, false)
		if !found || isOnlyKnownInjectedText(stripped) {
			return body, nil
		}
		return sjson.SetBytes(body, "input", stripped)
	}
	if !input.IsArray() {
		return body, nil
	}
	items := input.Array()
	idx := trailingUserTurnIndex(items, responsesUserMessage)
	if idx < 0 {
		return body, nil
	}
	raw, edited, keep, err := stripDirectiveFromMessage(items[idx], "input_text", false)
	if err != nil {
		return nil, err
	}
	if !edited || !keep {
		return body, nil
	}
	return sjson.SetRawBytes(body, "input."+strconv.Itoa(idx), []byte(raw))
}

func stripAnsweredPromptDirective(items []gjson.Result, idx, trailingIdx int, msg gjson.Result, textType string, isToolResult func(gjson.Result) bool, onEdit func()) gjson.Result {
	if idx != trailingIdx || !slices.ContainsFunc(items[idx+1:], isToolResult) {
		return msg
	}
	raw, edited, keep, err := stripDirectiveFromMessage(msg, textType, false)
	if err != nil || !edited || !keep {
		return msg
	}
	onEdit()
	return gjson.Parse(raw)
}

func isChatToolResult(msg gjson.Result) bool {
	role := msg.Get("role").Str
	return role == "tool" || role == "function"
}

func isResponsesToolOutput(item gjson.Result) bool {
	switch item.Get("type").Str {
	case "function_call_output", "custom_tool_call_output":
		return true
	}
	return false
}
