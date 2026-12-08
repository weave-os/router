package autoreview

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/sse"
)

const stopReasonMaxTokens = "max_tokens"

type streamedToolUse struct {
	id          string
	name        string
	startInput  json.RawMessage
	partialJSON strings.Builder
}

func (u *streamedToolUse) pending(cutOff bool) PendingToolUse {
	use := PendingToolUse{ToolUse: ToolUse{ID: u.id, Name: u.name, Input: u.startInput}}
	if cutOff {
		use.Truncated = true
		return use
	}
	if u.partialJSON.Len() == 0 {
		return use
	}
	if streamed := u.partialJSON.String(); json.Valid([]byte(streamed)) {
		use.Input = json.RawMessage(streamed)
		return use
	}
	use.Truncated = true
	return use
}

type stamper struct {
	inner              http.ResponseWriter
	ctx                context.Context
	turn               *Turn
	outputLimitReached func() bool
	status             int
	streaming          bool
	buffering          bool
	pending            []byte
	body               bytes.Buffer
	toolUses           map[int64]*streamedToolUse
	order              []int64
	lastIndex          int64
	settled            bool
}

func (t *Turn) Wrap(ctx context.Context, w http.ResponseWriter, outputLimitReached func() bool) (http.ResponseWriter, func() error) {
	if t == nil {
		return w, func() error { return nil }
	}
	s := &stamper{inner: w, ctx: ctx, turn: t, outputLimitReached: outputLimitReached, toolUses: map[int64]*streamedToolUse{}, lastIndex: -1}
	return s, s.finish
}

func (s *stamper) Header() http.Header { return s.inner.Header() }

func (s *stamper) Unwrap() http.ResponseWriter { return s.inner }

func (s *stamper) WriteHeader(code int) {
	if s.status != 0 {
		s.inner.WriteHeader(code)
		return
	}
	s.status = code
	success := code >= http.StatusOK && code < http.StatusMultipleChoices
	s.streaming = success && strings.Contains(s.inner.Header().Get("Content-Type"), "text/event-stream")
	s.buffering = success && !s.streaming
	s.inner.WriteHeader(code)
}

func (s *stamper) Write(data []byte) (int, error) {
	if s.status == 0 {
		s.WriteHeader(http.StatusOK)
	}
	if s.buffering {
		return s.body.Write(data)
	}
	if !s.streaming || s.settled {
		if len(s.pending) > 0 {
			if _, err := s.inner.Write(s.pending); err != nil {
				return 0, err
			}
			s.pending = nil
		}
		return s.inner.Write(data)
	}
	s.pending = append(s.pending, data...)
	for {
		event, consumed := sse.SplitNext(s.pending)
		if consumed == 0 {
			return len(data), nil
		}
		out := s.pending[:consumed]
		if stamped, changed := s.observe(event); changed {
			out = stamped
		}
		if _, err := s.inner.Write(out); err != nil {
			return 0, err
		}
		s.pending = s.pending[consumed:]
	}
}

func (s *stamper) Flush() {
	if flusher, ok := s.inner.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (s *stamper) finish() error {
	if s.buffering {
		s.buffering = false
		_, err := s.inner.Write(s.stampedBody(s.body.Bytes()))
		return err
	}
	if len(s.pending) == 0 {
		return nil
	}
	_, err := s.inner.Write(s.pending)
	s.pending = nil
	return err
}

func (s *stamper) observe(event []byte) ([]byte, bool) {
	eventType, data := sse.ParseEvent(event)
	if len(data) == 0 || !gjson.ValidBytes(data) {
		return nil, false
	}
	payload := gjson.ParseBytes(data)
	switch payload.Get("type").Str {
	case "content_block_start":
		s.startBlock(payload)
	case "content_block_delta":
		s.growBlock(payload)
	case "message_delta":
		return s.stampDelta(eventType, data, payload)
	}
	return nil, false
}

func (s *stamper) startBlock(payload gjson.Result) {
	index := payload.Get("index")
	if index.Type != gjson.Number {
		return
	}
	s.lastIndex = index.Int()
	block := payload.Get("content_block")
	if block.Get("type").Str != "tool_use" {
		return
	}
	use := &streamedToolUse{id: block.Get("id").Str, name: block.Get("name").Str}
	if input := block.Get("input"); input.Exists() {
		use.startInput = json.RawMessage(input.Raw)
	}
	if _, seen := s.toolUses[index.Int()]; !seen {
		s.order = append(s.order, index.Int())
	}
	s.toolUses[index.Int()] = use
}

func (s *stamper) growBlock(payload gjson.Result) {
	use, ok := s.toolUses[payload.Get("index").Int()]
	if !ok || payload.Get("delta.type").Str != "input_json_delta" {
		return
	}
	use.partialJSON.WriteString(payload.Get("delta.partial_json").Str)
}

func (s *stamper) stampDelta(eventType, data []byte, payload gjson.Result) ([]byte, bool) {
	delta := payload.Get("delta")
	if delta.Get("safeguard_results").Exists() {
		s.settled = true
		return nil, false
	}
	stopReason := delta.Get("stop_reason")
	if stopReason.Type != gjson.String {
		return nil, false
	}
	s.settled = true
	pending := make([]PendingToolUse, 0, len(s.order))
	for _, index := range s.order {
		pending = append(pending, s.toolUses[index].pending(s.cutOff(stopReason.Str) && index == s.lastIndex))
	}
	stamped, err := sjson.SetRawBytes(append([]byte(nil), data...), "delta.safeguard_results", s.turn.Results(s.ctx, pending))
	if err != nil {
		s.turn.log.Error("Failed to add auto-mode verdicts to the final message_delta; sending it without safeguard_results", "err", err, "tool_uses", len(pending))
		return nil, false
	}
	var out bytes.Buffer
	if len(eventType) > 0 {
		out.WriteString("event: ")
		out.Write(eventType)
		out.WriteByte('\n')
	}
	out.WriteString("data: ")
	out.Write(stamped)
	out.WriteString("\n\n")
	return out.Bytes(), true
}

func (s *stamper) stampedBody(body []byte) []byte {
	if !gjson.ValidBytes(body) {
		return body
	}
	response := gjson.ParseBytes(body)
	if response.Get("type").Str != "message" || response.Get("safeguard_results").Exists() {
		return body
	}
	blocks := response.Get("content").Array()
	cutOff := -1
	if s.cutOff(response.Get("stop_reason").Str) {
		cutOff = len(blocks) - 1
	}
	var pending []PendingToolUse
	for index, block := range blocks {
		if block.Get("type").Str != "tool_use" {
			continue
		}
		use := PendingToolUse{ToolUse: ToolUse{ID: block.Get("id").Str, Name: block.Get("name").Str}, Truncated: index == cutOff}
		if input := block.Get("input"); input.Exists() {
			use.Input = json.RawMessage(input.Raw)
		}
		pending = append(pending, use)
	}
	stamped, err := sjson.SetRawBytes(body, "safeguard_results", s.turn.Results(s.ctx, pending))
	if err != nil {
		s.turn.log.Error("Failed to add auto-mode verdicts to the response body; sending it without safeguard_results", "err", err, "tool_uses", len(pending))
		return body
	}
	return stamped
}

func (s *stamper) cutOff(stopReason string) bool {
	return stopReason == stopReasonMaxTokens || (s.outputLimitReached != nil && s.outputLimitReached())
}
