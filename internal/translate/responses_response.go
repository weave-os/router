package translate

import (
	"fmt"
	"strings"

	"weave-os/router/internal/translate/toolcheck"
	"weave-os/router/internal/usage"

	"github.com/tidwall/gjson"
)

func ResponsesToAnthropicResponse(body []byte, requestModel, reasoningScope string) ([]byte, error) {
	out, _, err := responsesToAnthropicResponse(body, requestModel, reasoningScope, nil, usage.ParseOpenAI(gjson.GetBytes(body, "usage")), 1)
	return out, err
}

func responsesToAnthropicResponse(body []byte, requestModel, reasoningScope string, toolValidator *toolcheck.Validator, facts usage.Facts, clientInputScale float64) ([]byte, []toolcheck.Issue, error) {
	if !gjson.ValidBytes(body) {
		return nil, nil, fmt.Errorf("unmarshal responses response: invalid JSON")
	}
	root := gjson.ParseBytes(body)
	if root.Get("status").String() == "incomplete" && root.Get("incomplete_details.reason").String() != "max_output_tokens" {
		return nil, nil, fmt.Errorf("responses response incomplete: %s", root.Get("incomplete_details.reason").String())
	}

	id := root.Get("id").String()
	if id == "" {
		id = "msg_" + newResponsesID("resp")
	}
	model := clientFacingModel(requestModel, root.Get("model").String())

	ledger := NewToolCallLedger()
	output := outputItems(root.Get("output"))
	accepted, issues, hasToolCall := acceptOutputCalls(output, ledger, toolValidator)

	stopReason := "end_turn"
	if hasToolCall {
		stopReason = "tool_use"
	} else if root.Get("incomplete_details.reason").String() == "max_output_tokens" {
		stopReason = "max_tokens"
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
	jw.Arr()
	pendingReasoningSignature := ""
	for index, item := range output {
		switch item.Get("type").String() {
		case "reasoning":
			text := joinReasoningSummary(item.Get("summary"))
			sig := encodeOpenAIReasoningSignature(item.Get("id").String(), item.Get("encrypted_content").String(), reasoningScope)
			if sig != "" {
				pendingReasoningSignature = sig
			}
			if text == "" && sig == "" {
				continue
			}
			jw.Obj()
			jw.Key("type")
			jw.Str("thinking")
			jw.Key("thinking")
			jw.Str(text)
			if sig != "" {
				jw.Key("signature")
				jw.Str(sig)
			}
			jw.EndObj()
		case "message":
			item.Get("content").ForEach(func(_, part gjson.Result) bool {
				if part.Get("type").String() == "output_text" {
					if t := part.Get("text").String(); t != "" {
						jw.Obj()
						jw.Key("type")
						jw.Str("text")
						jw.Key("text")
						jw.Str(t)
						jw.EndObj()
					}
				}
				return true
			})
		case "function_call":
			call := accepted[index]
			if call.Suppression != ToolCallNotSuppressed {
				continue
			}
			jw.Obj()
			jw.Key("type")
			jw.Str("tool_use")
			jw.Key("id")
			id := ledger.ProjectID(index, sanitizeToolUseID)
			if pendingReasoningSignature != "" {
				id = embedOpenAIReasoningSignatureInID(id, pendingReasoningSignature)
				pendingReasoningSignature = ""
			}
			jw.Str(id)
			jw.Key("name")
			name := call.Name
			jw.Str(name)
			jw.Key("input")
			jw.Raw(call.Arguments)
			jw.EndObj()
		}
	}
	jw.EndArr()

	jw.Key("stop_reason")
	jw.Str(stopReason)
	jw.Key("stop_sequence")
	jw.Null()

	jw.Key("usage")
	writeAnthropicUsageScaled(jw, facts, clientInputScale)

	jw.EndObj()
	return jw.Bytes(), issues, nil
}

func acceptOutputCalls(output []gjson.Result, ledger *ToolCallLedger, toolValidator *toolcheck.Validator) (accepted map[int]AcceptedToolCall, issues []toolcheck.Issue, hasToolCall bool) {
	accepted = make(map[int]AcceptedToolCall)
	for index, item := range output {
		if responsesItemType(item.Get("type").String()) != responsesFunctionCallItem {
			continue
		}
		call := ledger.Close(index, item.Get("call_id").String(), item.Get("name").String(), item.Get("arguments").String()).Accept(toolValidator)
		accepted[index] = call
		if call.Issue != nil {
			issues = append(issues, *call.Issue)
		}
		hasToolCall = hasToolCall || call.Suppression == ToolCallNotSuppressed
	}
	return accepted, issues, hasToolCall
}

func outputItems(output gjson.Result) (items []gjson.Result) {
	output.ForEach(func(_, item gjson.Result) bool {
		items = append(items, item)
		return true
	})
	return items
}

func joinReasoningSummary(summary gjson.Result) string {
	if !summary.Exists() || !summary.IsArray() {
		return ""
	}
	var parts []string
	summary.ForEach(func(_, s gjson.Result) bool {
		if t := s.Get("text").String(); t != "" {
			parts = append(parts, t)
		}
		return true
	})
	return strings.Join(parts, "\n")
}

func ResponsesToAnthropicError(body []byte) []byte {
	errType := gjson.GetBytes(body, "error.type").String()
	errMsg := gjson.GetBytes(body, "error.message").String()
	if errMsg == "" {
		errMsg = gjson.GetBytes(body, "error").String()
	}
	if errType == "" {
		errType = "api_error"
	}
	jw := newJSONWriter()
	jw.Obj()
	jw.Key("type")
	jw.Str("error")
	jw.Key("error")
	jw.Obj()
	jw.Key("type")
	jw.Str(errType)
	jw.Key("message")
	jw.Str(errMsg)
	jw.EndObj()
	jw.EndObj()
	return jw.Bytes()
}
