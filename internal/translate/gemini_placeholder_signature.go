package translate

import (
	"encoding/json"
	"fmt"

	"github.com/tidwall/gjson"
)

const GeminiPlaceholderThoughtSignature = "skip_thought_signature_validator"

func (e *RequestEnvelope) withGeminiEmitPrelude(opts EmitOptions) (*RequestEnvelope, error) {
	e, err := e.withSignedToolHistoryFor(opts)
	if err != nil {
		return nil, err
	}
	e, err = e.withWorkspaceSystemAppended(opts)
	if err != nil {
		return nil, err
	}
	return e.withUnambiguousReadPrefixes()
}

func (e *RequestEnvelope) withSignedToolHistoryFor(opts EmitOptions) (*RequestEnvelope, error) {
	if !usesGemini3Contract(opts.TargetModel) || !e.HasUnsignedToolCallHistory() {
		return e, nil
	}
	if !opts.PlaceholderUnsignedToolSignatures {
		return nil, fmt.Errorf("%w: %s requires a thoughtSignature on every historical function call", ErrGeminiUnsignedToolHistory, opts.TargetModel)
	}
	body, err := placeholderSignedBody(e.body, whollyUnsignedTurnSignatureEdits(e))
	if err != nil {
		return nil, err
	}
	return &RequestEnvelope{body: body, format: e.format}, nil
}

func whollyUnsignedTurnSignatureEdits(e *RequestEnvelope) []unsignedCallEdit {
	spec := unsignedToolCallSpec{list: "messages", role: "assistant", calls: "content", signature: "thought_signature"}
	switch e.format {
	case FormatAnthropic:
		spec.isCall = func(block gjson.Result) bool { return block.Get("type").String() == "tool_use" }
		spec.signed = func(block gjson.Result) bool { return extractThoughtSignature(block) != "" }
	case FormatOpenAI:
		spec.calls = "tool_calls"
		spec.turnSigned = func(msg gjson.Result) bool { return msg.Get("thought_signature").String() != "" }
		spec.isCall = func(gjson.Result) bool { return true }
		spec.signed = func(call gjson.Result) bool { return extractThoughtSignature(call) != "" }
	case FormatGemini:
		spec = unsignedToolCallSpec{list: "contents", role: "model", calls: "parts", signature: "thoughtSignature"}
		spec.isCall = func(part gjson.Result) bool { return part.Get("functionCall").Exists() }
		spec.signed = func(part gjson.Result) bool { return part.Get("thoughtSignature").String() != "" }
	default:
		return nil
	}
	return spec.edits(e.body)
}

type unsignedToolCallSpec struct {
	list, role, calls, signature string
	turnSigned                   func(turn gjson.Result) bool
	isCall, signed               func(call gjson.Result) bool
}

type unsignedCallEdit struct {
	call gjson.Result
	key  string
}

func (s unsignedToolCallSpec) edits(body []byte) []unsignedCallEdit {
	var edits []unsignedCallEdit
	gjson.GetBytes(body, s.list).ForEach(func(_, turn gjson.Result) bool {
		if turn.Get("role").String() != s.role || (s.turnSigned != nil && s.turnSigned(turn)) {
			return true
		}
		var calls []unsignedCallEdit
		signed := false
		turn.Get(s.calls).ForEach(func(_, call gjson.Result) bool {
			if s.signed(call) {
				signed = true
				return false
			}
			if s.isCall(call) {
				calls = append(calls, unsignedCallEdit{call: call, key: s.signature})
			}
			return true
		})
		if !signed {
			edits = append(edits, calls...)
		}
		return true
	})
	return edits
}

func placeholderSignedBody(body []byte, edits []unsignedCallEdit) ([]byte, error) {
	value, err := json.Marshal(GeminiPlaceholderThoughtSignature)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(body)+len(edits)*(len(value)+32))
	last := 0
	for _, edit := range edits {
		start, end, insert, err := edit.span(value)
		if err != nil {
			return nil, err
		}
		out = append(append(out, body[last:start]...), insert...)
		last = end
	}
	return append(out, body[last:]...), nil
}

func (e unsignedCallEdit) span(value []byte) (start, end int, insert []byte, err error) {
	if e.call.Index <= 0 || !e.call.IsObject() {
		return 0, 0, nil, fmt.Errorf("set placeholder thought signature: tool call %d is not a located JSON object", e.call.Index)
	}
	if existing := e.call.Get(e.key); existing.Exists() {
		return existing.Index, existing.Index + len(existing.Raw), value, nil
	}
	key, err := json.Marshal(e.key)
	if err != nil {
		return 0, 0, nil, err
	}
	field := append(append(key, ':'), value...)
	if len(e.call.Map()) > 0 {
		field = append(field, ',')
	}
	open := e.call.Index + 1
	return open, open, field, nil
}
