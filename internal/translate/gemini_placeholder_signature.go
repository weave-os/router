package translate

import (
	"fmt"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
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
	paths := whollyUnsignedTurnSignaturePaths(e)
	body := e.body
	for _, path := range paths {
		var err error
		body, err = sjson.SetBytes(body, path, GeminiPlaceholderThoughtSignature)
		if err != nil {
			return nil, fmt.Errorf("set placeholder thought signature: %w", err)
		}
	}
	return &RequestEnvelope{body: body, format: e.format}, nil
}

func whollyUnsignedTurnSignaturePaths(e *RequestEnvelope) []string {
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
	return spec.paths(e.body)
}

type unsignedToolCallSpec struct {
	list, role, calls, signature string
	turnSigned                   func(turn gjson.Result) bool
	isCall, signed               func(call gjson.Result) bool
}

func (s unsignedToolCallSpec) paths(body []byte) []string {
	var paths []string
	gjson.GetBytes(body, s.list).ForEach(func(turnIndex, turn gjson.Result) bool {
		if turn.Get("role").String() != s.role || (s.turnSigned != nil && s.turnSigned(turn)) {
			return true
		}
		var calls []string
		signed := false
		turn.Get(s.calls).ForEach(func(callIndex, call gjson.Result) bool {
			if s.signed(call) {
				signed = true
				return false
			}
			if s.isCall(call) {
				calls = append(calls, fmt.Sprintf("%s.%d.%s.%d.%s", s.list, turnIndex.Int(), s.calls, callIndex.Int(), s.signature))
			}
			return true
		})
		if !signed {
			paths = append(paths, calls...)
		}
		return true
	})
	return paths
}
