package translate

import (
	"bytes"
	"net/http"
	"strings"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/sse"
)

var (
	_ providers.OutputProgressArmer    = (*SeedToolCallChatWriter)(nil)
	_ providers.ReasoningProgressArmer = (*SeedToolCallChatWriter)(nil)
)

type SeedToolCallChatWriter struct {
	inner      http.ResponseWriter
	flusher    http.Flusher
	names      map[string]string
	outputMark func()

	status         int
	streaming      bool
	headersEmitted bool
	pending        bytes.Buffer
	scanner        sse.Scanner

	gate           seedToolCallGate
	sawToolCalls   bool
	resolved       bool
	lastChunk      []byte
	convertedCount int
}

func NewSeedToolCallChatWriter(inner http.ResponseWriter, names map[string]string) *SeedToolCallChatWriter {
	flusher, _ := inner.(http.Flusher)
	return &SeedToolCallChatWriter{inner: inner, flusher: flusher, names: names}
}

func (w *SeedToolCallChatWriter) ConvertedToolCalls() int { return w.convertedCount }

func (w *SeedToolCallChatWriter) Header() http.Header { return w.inner.Header() }

func (w *SeedToolCallChatWriter) WriteHeader(status int) {
	if w.headersEmitted {
		return
	}
	w.headersEmitted = true
	w.status = status
	w.streaming = strings.Contains(w.inner.Header().Get("Content-Type"), "text/event-stream")
	if w.active() {
		w.inner.Header().Del("Content-Length")
	}
	w.inner.WriteHeader(status)
}

func (w *SeedToolCallChatWriter) Flush() {
	if w.flusher != nil {
		w.flusher.Flush()
	}
}

func (w *SeedToolCallChatWriter) ArmOutputProgress(mark func()) bool {
	arm, ok := w.inner.(providers.OutputProgressArmer)
	if !ok || !arm.ArmOutputProgress(mark) {
		return false
	}
	w.outputMark = mark
	return true
}

func (w *SeedToolCallChatWriter) ArmReasoningProgress(mark func()) bool {
	arm, ok := w.inner.(providers.ReasoningProgressArmer)
	return ok && arm.ArmReasoningProgress(mark)
}

func (w *SeedToolCallChatWriter) active() bool {
	return len(w.names) > 0 && w.status < 400
}

func (w *SeedToolCallChatWriter) Write(chunk []byte) (int, error) {
	if !w.headersEmitted {
		w.WriteHeader(http.StatusOK)
	}
	if !w.active() || (w.streaming && w.pending.Len() == 0 && w.gate.state == seedGatePassthrough) {
		return w.inner.Write(chunk)
	}
	w.pending.Write(chunk)
	if !w.streaming {
		return len(chunk), nil
	}
	for {
		_, consumed := w.scanner.Next(w.pending.Bytes())
		if consumed == 0 {
			break
		}
		record := append([]byte(nil), w.pending.Bytes()[:consumed]...)
		w.pending.Next(consumed)
		if err := w.writeRecord(record); err != nil {
			return 0, err
		}
	}
	if w.gate.state == seedGatePassthrough && w.pending.Len() > 0 {
		rest := append([]byte(nil), w.pending.Bytes()...)
		w.pending.Reset()
		w.scanner.Reset()
		if _, err := w.inner.Write(rest); err != nil {
			return 0, err
		}
	}
	return len(chunk), nil
}

func (w *SeedToolCallChatWriter) Finalize() error {
	if !w.streaming {
		if w.pending.Len() == 0 {
			return nil
		}
		body := w.rewriteResponse(w.pending.Bytes())
		w.pending.Reset()
		_, err := w.inner.Write(body)
		return err
	}
	if w.pending.Len() > 0 {
		record := append([]byte(nil), w.pending.Bytes()...)
		w.pending.Reset()
		w.scanner.Reset()
		if err := w.writeRecord(record); err != nil {
			return err
		}
	}
	if w.resolved || w.gate.state == seedGatePassthrough {
		return nil
	}
	_, text, _ := w.gate.Resolve(nil)
	w.resolved = true
	if text == "" {
		return nil
	}
	return w.writeChunk(chatChunkWith(w.lastChunk, func(c []byte) []byte {
		c, _ = jsonpath.SetBytes(c, "choices.0.delta.content", text)
		return c
	}))
}

func (w *SeedToolCallChatWriter) writeRecord(record []byte) error {
	_, payload := sse.ParseJSONEvent(record)
	trimmed := bytes.TrimSpace(payload)
	if bytes.Equal(trimmed, []byte("[DONE]")) {
		if err := w.resolveStream(nil); err != nil {
			return err
		}
		_, err := w.inner.Write(record)
		return err
	}
	if w.resolved || len(trimmed) == 0 || !jsonpath.ValidBytes(trimmed) {
		_, err := w.inner.Write(record)
		return err
	}
	choice := jsonpath.GetBytes(trimmed, "choices.0")
	if !choice.Exists() {
		_, err := w.inner.Write(record)
		return err
	}
	w.lastChunk = append(w.lastChunk[:0], trimmed...)
	if len(choice.Get("delta.tool_calls").Array()) > 0 {
		w.sawToolCalls = true
	}
	rewritten := trimmed
	if content := choice.Get("delta.content"); content.Type == jsonpath.String && content.Str != "" {
		out := w.gate.Feed(content.Str)
		if out != content.Str {
			rewritten = setChatDeltaContent(rewritten, out)
		}
		if out == "" && w.outputMark != nil {
			w.outputMark()
		}
	}
	if choice.Get("finish_reason").String() != "" {
		return w.resolveStream(rewritten)
	}
	if bytes.Equal(rewritten, trimmed) {
		_, err := w.inner.Write(record)
		return err
	}
	return w.writeChunk(rewritten)
}

func (w *SeedToolCallChatWriter) resolveStream(finish []byte) error {
	if w.resolved {
		return nil
	}
	w.resolved = true
	calls, text, ok := w.gate.Resolve(w.names)
	template := finish
	if template == nil {
		template = w.lastChunk
	}
	if ok && !w.sawToolCalls {
		w.convertedCount = len(calls)
		if err := w.writeChunk(chatChunkWith(template, func(c []byte) []byte {
			delta := []byte(`{"role":"assistant"}`)
			delta, _ = jsonpath.SetRawBytes(delta, "tool_calls", seedChatToolCalls(calls, true))
			c, _ = jsonpath.SetRawBytes(c, "choices.0.delta", delta)
			c, _ = jsonpath.SetRawBytes(c, "choices.0.finish_reason", []byte("null"))
			return c
		})); err != nil {
			return err
		}
		if finish == nil {
			finish = chatChunkWith(template, func(c []byte) []byte { return c })
		}
		finish, _ = jsonpath.SetBytes(finish, "choices.0.finish_reason", "tool_calls")
		return w.writeChunk(finish)
	}
	if text != "" {
		if finish != nil {
			return w.writeChunk(setChatDeltaContent(finish, text+jsonpath.GetBytes(finish, "choices.0.delta.content").Str))
		}
		if err := w.writeChunk(chatChunkWith(template, func(c []byte) []byte {
			c, _ = jsonpath.SetBytes(c, "choices.0.delta.content", text)
			c, _ = jsonpath.SetRawBytes(c, "choices.0.finish_reason", []byte("null"))
			return c
		})); err != nil {
			return err
		}
	}
	if finish != nil {
		return w.writeChunk(finish)
	}
	return nil
}

func (w *SeedToolCallChatWriter) writeChunk(payload []byte) error {
	var b bytes.Buffer
	b.Grow(len(payload) + 8)
	b.WriteString("data: ")
	b.Write(sse.EncodeDataValue(payload))
	b.WriteString("\n\n")
	_, err := w.inner.Write(b.Bytes())
	return err
}

func (w *SeedToolCallChatWriter) rewriteResponse(body []byte) []byte {
	message := jsonpath.GetBytes(body, "choices.0.message")
	content := message.Get("content")
	if content.Type != jsonpath.String || !leadsWithSeedToolCall(content.Str) || message.Get("tool_calls.0").Exists() {
		return body
	}
	calls, ok := parseSeedToolCalls(content.Str, w.names)
	if !ok {
		return body
	}
	rewritten, err := jsonpath.SetRawBytes(body, "choices.0.message.content", []byte("null"))
	if err == nil {
		rewritten, err = jsonpath.SetRawBytes(rewritten, "choices.0.message.tool_calls", seedChatToolCalls(calls, false))
	}
	if err == nil {
		rewritten, err = jsonpath.SetBytes(rewritten, "choices.0.finish_reason", "tool_calls")
	}
	if err != nil {
		return body
	}
	w.convertedCount = len(calls)
	return rewritten
}

func chatChunkWith(template []byte, edit func([]byte) []byte) []byte {
	chunk := []byte(`{}`)
	for _, field := range []string{"id", "object", "created", "model", "system_fingerprint"} {
		if v := jsonpath.GetBytes(template, field); v.Exists() {
			chunk, _ = jsonpath.SetRawBytes(chunk, field, []byte(v.Raw))
		}
	}
	chunk, _ = jsonpath.SetRawBytes(chunk, "choices", []byte(`[{"index":0,"delta":{},"finish_reason":null}]`))
	return edit(chunk)
}

func setChatDeltaContent(chunk []byte, content string) []byte {
	var out []byte
	var err error
	if content == "" {
		out, err = jsonpath.DeleteBytes(chunk, "choices.0.delta.content")
	} else {
		out, err = jsonpath.SetBytes(chunk, "choices.0.delta.content", content)
	}
	if err != nil {
		return chunk
	}
	return out
}

func seedChatToolCalls(calls []seedToolCall, streaming bool) []byte {
	out := []byte(`[]`)
	for i, call := range calls {
		item := []byte(`{}`)
		if streaming {
			item, _ = jsonpath.SetBytes(item, "index", i)
		}
		item, _ = jsonpath.SetBytes(item, "id", "call_"+randomHex(12))
		item, _ = jsonpath.SetBytes(item, "type", "function")
		item, _ = jsonpath.SetBytes(item, "function.name", call.Name)
		item, _ = jsonpath.SetBytes(item, "function.arguments", call.Arguments)
		out, _ = jsonpath.SetRawBytes(out, "-1", item)
	}
	return out
}
