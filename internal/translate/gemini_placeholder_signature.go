package translate

import (
	"fmt"
	"strconv"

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
	path string
	call gjson.Result
	key  string
}

func (s unsignedToolCallSpec) edits(body []byte) []unsignedCallEdit {
	var edits []unsignedCallEdit
	gjson.GetBytes(body, s.list).ForEach(func(turnIndex, turn gjson.Result) bool {
		if turn.Get("role").String() != s.role || (s.turnSigned != nil && s.turnSigned(turn)) {
			return true
		}
		var calls []unsignedCallEdit
		signed := false
		turn.Get(s.calls).ForEach(func(callIndex, call gjson.Result) bool {
			if s.signed(call) {
				signed = true
				return false
			}
			if s.isCall(call) {
				calls = append(calls, unsignedCallEdit{path: fmt.Sprintf("%s.%d.%s.%d.%s", s.list, turnIndex.Int(), s.calls, callIndex.Int(), s.signature), call: call, key: s.signature})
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
	out := make([]byte, 0, len(body)+len(edits)*(len(GeminiPlaceholderThoughtSignature)+32))
	quoted := strconv.Quote(GeminiPlaceholderThoughtSignature)
	last := 0
	for _, edit := range edits {
		start, end, insert, ok := edit.span(body, quoted)
		if !ok || start < last {
			return sjsonPlaceholderSignedBody(body, edits)
		}
		out = append(append(out, body[last:start]...), insert...)
		last = end
	}
	return append(out, body[last:]...), nil
}

func (e unsignedCallEdit) span(body []byte, quoted string) (start, end int, insert string, ok bool) {
	call := e.call
	if call.Index <= 0 || call.Index+len(call.Raw) > len(body) || string(body[call.Index:call.Index+len(call.Raw)]) != call.Raw || !call.IsObject() {
		return 0, 0, "", false
	}
	if existing := call.Get(e.key); existing.Exists() {
		at := existing.Index
		if at <= call.Index || at+len(existing.Raw) > len(body) || string(body[at:at+len(existing.Raw)]) != existing.Raw {
			return 0, 0, "", false
		}
		return at, at + len(existing.Raw), quoted, true
	}
	open := call.Index + 1
	field := strconv.Quote(e.key) + ":" + quoted
	if len(call.Map()) > 0 {
		field += ","
	}
	return open, open, field, true
}

func sjsonPlaceholderSignedBody(body []byte, edits []unsignedCallEdit) ([]byte, error) {
	for _, edit := range edits {
		var err error
		body, err = sjson.SetBytes(body, edit.path, GeminiPlaceholderThoughtSignature)
		if err != nil {
			return nil, fmt.Errorf("set placeholder thought signature: %w", err)
		}
	}
	return body, nil
}
