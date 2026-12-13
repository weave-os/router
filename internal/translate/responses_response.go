package translate

import (
	"fmt"

	"weave-os/router/internal/translate/toolcheck"
	"weave-os/router/internal/usage"

	"github.com/tidwall/gjson"
)

func ResponsesToAnthropicResponse(body []byte, requestModel, reasoningScope string) ([]byte, error) {
	out, _, err := responsesToAnthropicResponse(body, requestModel, reasoningScope, nil, nil, usage.ParseOpenAI(gjson.GetBytes(body, "usage")), 1)
	return out, err
}

func responsesToAnthropicResponse(body []byte, requestModel, reasoningScope string, toolValidator *toolcheck.Validator, stopSequences []string, facts usage.Facts, clientInputScale float64) ([]byte, []toolcheck.Issue, error) {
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
	summary := writeResponsesOutputItems(jw, root.Get("output"), toolValidator, ledger, reasoningScope, stopSequences)
	jw.EndArr()

	stopReason := "end_turn"
	stopSeq := ""
	switch {
	case summary.emittedToolUse:
		stopReason = "tool_use"
	case summary.matchedStop != "":
		stopReason = "stop_sequence"
		stopSeq = summary.matchedStop
	case root.Get("incomplete_details.reason").String() == "max_output_tokens":
		stopReason = "max_tokens"
	}

	jw.Key("stop_reason")
	jw.Str(stopReason)
	writeStopSequenceJSONField(jw, stopSeq)

	jw.Key("usage")
	writeAnthropicUsageScaled(jw, facts, clientInputScale)

	jw.EndObj()
	return jw.Bytes(), summary.issues, nil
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
	return joinNonEmpty(parts)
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
