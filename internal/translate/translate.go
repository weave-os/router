package translate

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"weave-os/router/internal/translate/toolcheck"
	"weave-os/router/internal/usage"

	"github.com/tidwall/gjson"
)

func clientFacingModel(requestModel, upstreamModel string) string {
	if requestModel != "" {
		return requestModel
	}
	return upstreamModel
}

func AnthropicToOpenAIResponse(body []byte, requestModel string) ([]byte, error) {
	translated, _, err := anthropicToOpenAIResponse(body, requestModel, usage.ParseAnthropic(gjson.GetBytes(body, "usage")), NewToolCallLedger())
	return translated, err
}

func anthropicToOpenAIResponse(body []byte, requestModel string, facts usage.Facts, ledger *ToolCallLedger) ([]byte, []toolcheck.Issue, error) {
	if !gjson.ValidBytes(body) {
		return nil, nil, fmt.Errorf("unmarshal anthropic response: invalid JSON")
	}
	msgID := gjson.GetBytes(body, "id").String()
	model := clientFacingModel(requestModel, gjson.GetBytes(body, "model").String())
	stopReason := mapStopReason(gjson.GetBytes(body, "stop_reason").String())

	jw := newJSONWriter()
	jw.Obj()
	jw.Key("id")
	jw.Str(msgID)
	jw.Key("object")
	jw.Str("chat.completion")
	jw.Key("created")
	jw.Int(time.Now().Unix())
	jw.Key("model")
	jw.Str(model)
	jw.Key("choices")
	jw.Arr()
	jw.Obj()
	jw.Key("index")
	jw.Int(0)
	jw.Key("message")
	acceptedCount, issues := writeOpenAIMessageFromAnthropic(jw, gjson.GetBytes(body, "content"), ledger)
	stopReason = reconciledChatToolFinish(stopReason, acceptedCount)
	jw.Key("finish_reason")
	jw.Str(stopReason)
	jw.EndObj()
	jw.EndArr()
	jw.Key("usage")
	writeChatUsage(jw, facts)
	jw.EndObj()
	return jw.Bytes(), issues, nil
}

func writeOpenAIMessageFromAnthropic(jw *jsonWriter, content gjson.Result, ledger *ToolCallLedger) (int, []toolcheck.Issue) {
	jw.Obj()
	jw.Key("role")
	jw.Str("assistant")

	var textParts []string
	var thinkingParts []string
	var toolCallBlocks []AcceptedToolCall
	var issues []toolcheck.Issue

	content.ForEach(func(index, block gjson.Result) bool {
		switch block.Get("type").String() {
		case "text":
			if t := block.Get("text").String(); t != "" {
				textParts = append(textParts, t)
			}
		case "thinking":
			if t := block.Get("thinking").String(); t != "" {
				thinkingParts = append(thinkingParts, t)
			}
		case "tool_use":
			sourceIndex := int(index.Int())
			call := ledger.Close(sourceIndex, block.Get("id").String(), block.Get("name").String(), block.Get("input").Raw).Accept(nil)
			if call.Issue != nil {
				issues = append(issues, *call.Issue)
			}
			if call.Suppression == ToolCallNotSuppressed {
				call.ID = ledger.ProjectID(sourceIndex, clampOpenAIToolCallID)
				toolCallBlocks = append(toolCallBlocks, call)
			}
		}
		return true
	})

	jw.Key("content")
	if len(textParts) > 0 {
		jw.Str(strings.Join(textParts, "\n"))
	} else {
		jw.Null()
	}
	if len(thinkingParts) > 0 {
		jw.Key("reasoning_content")
		jw.Str(strings.Join(thinkingParts, "\n"))
	}

	if len(toolCallBlocks) > 0 {
		jw.Key("tool_calls")
		jw.Arr()
		for _, block := range toolCallBlocks {
			jw.Obj()
			jw.Key("id")
			jw.Str(block.ID)
			jw.Key("type")
			jw.Str("function")
			jw.Key("function")
			jw.Obj()
			jw.Key("name")
			jw.Str(block.Name)

			jw.Key("arguments")
			jw.Str(block.Arguments)
			jw.EndObj()
			jw.EndObj()
		}
		jw.EndArr()
	}

	jw.EndObj()
	return len(toolCallBlocks), issues
}

func mapStopReason(reason any) string {
	s, _ := reason.(string)
	switch s {
	case "end_turn":
		return "stop"
	case "max_tokens":
		return "length"
	case "stop_sequence":
		return "stop"
	case "tool_use":
		return "tool_calls"
	case "refusal":

		return "content_filter"
	default:
		return "stop"
	}
}

func AnthropicToOpenAIError(body []byte) []byte {
	errType := gjson.GetBytes(body, "error.type").String()
	errMsg := gjson.GetBytes(body, "error.message").String()
	if errType == "" && errMsg == "" {
		return body
	}
	jw := newJSONWriter()
	jw.Obj()
	jw.Key("error")
	jw.Obj()
	jw.Key("message")
	jw.Str(errMsg)
	jw.Key("type")
	jw.Str(errType)
	jw.Key("param")
	jw.Null()
	jw.Key("code")
	jw.Null()
	jw.EndObj()
	jw.EndObj()
	return jw.Bytes()
}

func OpenAIToAnthropicResponse(body []byte, requestModel string) ([]byte, error) {
	out, _, err := openAIToAnthropicResponse(body, requestModel, nil, false, false, nil, usage.ParseOpenAI(gjson.GetBytes(body, "usage")), 1)
	return out, err
}

func openAIToAnthropicResponse(body []byte, requestModel string, toolValidator *toolcheck.Validator, thinkTagReasoning, escapeNormalize bool, seedToolNames map[string]string, facts usage.Facts, clientInputScale float64) ([]byte, []toolcheck.Issue, error) {
	if !gjson.ValidBytes(body) {
		return nil, nil, fmt.Errorf("unmarshal openai response: invalid JSON")
	}
	id := gjson.GetBytes(body, "id").String()
	if id == "" {

		id = "msg_translated_" + randomHex(8)
	}

	toolIDNonce := randomHex(6)
	model := clientFacingModel(requestModel, gjson.GetBytes(body, "model").String())

	firstChoice := gjson.GetBytes(body, "choices.0")
	message := firstChoice.Get("message")
	finishReason := firstChoice.Get("finish_reason").String()
	calls, issues := acceptedChatToolCalls(message.Get("tool_calls"), toolValidator, escapeNormalize)
	reasoning, text := anthropicReasoningAndText(message, thinkTagReasoning)
	if len(calls) == 0 && len(seedToolNames) > 0 && !message.Get("tool_calls.0").Exists() && leadsWithSeedToolCall(text) {
		if seedCalls, ok := parseSeedToolCalls(text, seedToolNames); ok {
			calls, issues = acceptedSeedToolCalls(seedCalls, toolValidator)
			text = ""
		}
	}
	if len(calls) > 0 {
		finishReason = "tool_calls"
	} else if finishReason == "tool_calls" {
		finishReason = "stop"
	}

	jw := newJSONWriter()
	jw.Obj()
	jw.Key("id")
	jw.Str(id)
	jw.Key("type")
	jw.Str("message")
	jw.Key("role")
	jw.Str("assistant")
	jw.Key("model")
	jw.Str(model)
	jw.Key("content")
	writeAnthropicContentFromOpenAI(jw, reasoning, text, calls, toolIDNonce)
	jw.Key("stop_reason")
	jw.Str(openAIFinishToAnthropicStopReason(finishReason))
	jw.Key("stop_sequence")
	jw.Null()
	jw.Key("usage")
	writeAnthropicUsageScaled(jw, facts, clientInputScale)
	jw.EndObj()
	return jw.Bytes(), issues, nil
}

func writeAnthropicThinkingBlock(jw *jsonWriter, thinking string) {
	jw.Obj()
	jw.Key("type")
	jw.Str("thinking")
	jw.Key("thinking")
	jw.Str(thinking)
	jw.EndObj()
}

func anthropicReasoningAndText(message gjson.Result, thinkTagReasoning bool) (string, string) {
	reasoning := message.Get("reasoning_content").String()
	if reasoning == "" {
		reasoning = message.Get("reasoning").String()
	}
	text := message.Get("content").String()
	if thinkTagReasoning && text != "" {

		var splitter thinkTagSplitter
		segs := append(splitter.Feed(text), splitter.Flush()...)
		var think, prose strings.Builder
		for _, seg := range segs {
			if seg.kind == segThinking {
				think.WriteString(seg.text)
			} else {
				prose.WriteString(seg.text)
			}
		}

		reasoning += think.String()
		text = prose.String()
	}
	return reasoning, text
}

func writeAnthropicContentFromOpenAI(jw *jsonWriter, reasoning, text string, calls []AcceptedToolCall, toolIDNonce string) {
	jw.Arr()
	if reasoning != "" {
		writeAnthropicThinkingBlock(jw, reasoning)
	}
	if text != "" {
		jw.Obj()
		jw.Key("type")
		jw.Str("text")
		jw.Key("text")
		jw.Str(text)
		jw.EndObj()
	}
	wireIDs := NewToolCallLedger()
	for index, call := range calls {
		wireIDs.Upsert(index, call.ID, call.Name)
		id := wireIDs.ProjectID(index, func(id string) string { return uniqueToolUseIDWithNonce(id, toolIDNonce) })

		jw.Obj()
		jw.Key("type")
		jw.Str("tool_use")
		jw.Key("id")
		jw.Str(id)
		jw.Key("name")
		jw.Str(call.Name)
		jw.Key("input")
		jw.Raw(call.Arguments)
		jw.EndObj()
	}
	jw.EndArr()
}

func acceptedChatToolCalls(toolCalls gjson.Result, validator *toolcheck.Validator, escapeNormalize bool) ([]AcceptedToolCall, []toolcheck.Issue) {
	return acceptedChatToolCallsWithMappings(toolCalls, validator, escapeNormalize, nil)
}

func acceptedChatToolCallsWithMappings(
	toolCalls gjson.Result,
	validator *toolcheck.Validator,
	escapeNormalize bool,
	mappings map[string]ResponsesToolMapping,
) ([]AcceptedToolCall, []toolcheck.Issue) {
	ledger := NewToolCallLedger()
	var calls []AcceptedToolCall
	var issues []toolcheck.Issue
	for index, toolCall := range toolCalls.Array() {
		name := toolCall.Get("function.name").String()
		arguments := toolCall.Get("function.arguments").String()
		if escapeNormalize && isEditToolName(name) {
			var input map[string]any
			if json.Unmarshal([]byte(arguments), &input) == nil {
				normalizeEditEscapes(escapeNormalize, name, input)
				if encoded, err := json.Marshal(input); err == nil {
					arguments = string(encoded)
				}
			}
		}
		entry := ledger.Close(index, toolCall.Get("id").String(), name, arguments)
		var call AcceptedToolCall
		if mapping, mapped := mappings[name]; mapped && mapping.Custom {
			call = entry.acceptRaw()
		} else {
			call = entry.Accept(validator)
		}
		if call.Suppression != ToolCallNotSuppressed {
			continue
		}
		if call.Issue != nil {
			issues = append(issues, *call.Issue)
		}
		calls = append(calls, call)
	}
	return calls, issues
}

func acceptedSeedToolCalls(seedCalls []seedToolCall, validator *toolcheck.Validator) ([]AcceptedToolCall, []toolcheck.Issue) {
	ledger := NewToolCallLedger()
	calls := make([]AcceptedToolCall, 0, len(seedCalls))
	var issues []toolcheck.Issue
	for index, seedCall := range seedCalls {
		call := ledger.Close(index, "", seedCall.Name, seedCall.Arguments).Accept(validator)
		if call.Issue != nil {
			issues = append(issues, *call.Issue)
		}
		calls = append(calls, call)
	}
	return calls, issues
}

func isEditToolName(name string) bool {
	_, ok := escapeNormalizeToolNames[strings.ToLower(name)]
	return ok
}

func openAIFinishToAnthropicStopReason(s string) string {
	switch s {
	case "length":
		return "max_tokens"
	case "tool_calls":
		return "tool_use"
	case "stop", "":
		return "end_turn"
	default:
		return "end_turn"
	}
}

func OpenAIToAnthropicError(body []byte) []byte {
	errorObject := extractUpstreamErrorObject(body)
	if !errorObject.Exists() {
		return body
	}
	errType := errorObject.Get("type").String()
	errMsg := errorObject.Get("message").String()
	if errType != "" {
		if mapped, ok := canonicalAnthropicTypeForGeminiStatus(errType); ok {
			return writeAnthropicErrorJSON(mapped, errMsg)
		}
		return writeAnthropicErrorJSON(errType, errMsg)
	}
	status := trimmedStringField(errorObject, "status")
	codeResult := errorObject.Get("code")
	hasHTTPCode := codeResult.Type == gjson.Number && codeResult.Int() >= 400
	if status == "" && errMsg == "" && !hasHTTPCode {
		return body
	}
	if errMsg == "" {
		errMsg = status
	}
	return writeAnthropicErrorJSON(geminiErrorToAnthropicType(status, codeResult), errMsg)
}

func writeAnthropicErrorJSON(errorType, message string) []byte {
	writer := newJSONWriter()
	writer.Obj()
	writer.Key("type")
	writer.Str("error")
	writer.Key("error")
	writer.Obj()
	writer.Key("type")
	writer.Str(errorType)
	writer.Key("message")
	writer.Str(message)
	writer.EndObj()
	writer.EndObj()
	return writer.Bytes()
}

func AnthropicErrorAsOpenAI(body []byte) []byte {
	if gjson.GetBytes(body, "type").String() != "error" || gjson.GetBytes(body, "error.code").Exists() {
		return body
	}
	return AnthropicToOpenAIError(body)
}

type chatFinishReason string

const (
	chatFinishStop     chatFinishReason = "stop"
	chatFinishTools    chatFinishReason = "tool_calls"
	chatFinishLength   chatFinishReason = "length"
	chatFinishFiltered chatFinishReason = "content_filter"
)

func reconciledChatToolFinish(reason string, accepted int) string {
	switch chatFinishReason(reason) {
	case chatFinishLength, chatFinishFiltered:
		return reason
	case chatFinishStop, chatFinishTools:
	}
	if accepted > 0 {
		return string(chatFinishTools)
	}
	if chatFinishReason(reason) == chatFinishTools {
		return string(chatFinishStop)
	}
	return reason
}
