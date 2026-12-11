package translate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"weave-os/router/internal/sse"
	"weave-os/router/internal/usage"

	"github.com/tidwall/gjson"
)

type OpenAIChatToGeminiWriter struct {
	inner   http.ResponseWriter
	flusher http.Flusher
	bw      *bufio.Writer
	model   string

	streaming  bool
	statusCode int
	buf        bytes.Buffer
	scanner    sse.Scanner

	toolCalls      map[int]*geminiPendingCall
	finishReason   string
	usageMetadata  map[string]any
	outputBasis    usage.OutputBasis
	finished       bool
	upstreamFailed bool
	sawOutput      bool
	emptyStream    bool
}

type geminiPendingCall struct {
	id        string
	name      string
	arguments strings.Builder
}

func NewOpenAIChatToGeminiWriter(w http.ResponseWriter, model string) *OpenAIChatToGeminiWriter {
	flusher, _ := w.(http.Flusher)
	return &OpenAIChatToGeminiWriter{
		inner:      w,
		flusher:    flusher,
		bw:         bufio.NewWriterSize(w, 8192),
		model:      model,
		statusCode: http.StatusOK,
		toolCalls:  make(map[int]*geminiPendingCall),
	}
}

func (t *OpenAIChatToGeminiWriter) SetUsageOutputBasis(basis usage.OutputBasis) {
	t.outputBasis = basis
}

func (t *OpenAIChatToGeminiWriter) Header() http.Header { return t.inner.Header() }

func (t *OpenAIChatToGeminiWriter) WriteHeader(code int) {
	t.statusCode = code
	t.streaming = strings.Contains(t.inner.Header().Get("Content-Type"), "text/event-stream") && code < 400
	t.inner.Header().Del("Content-Length")
	t.inner.Header().Del("Content-Encoding")
	if t.streaming {
		t.inner.Header().Set("Content-Type", "text/event-stream")
		t.inner.WriteHeader(code)
	}
}

func (t *OpenAIChatToGeminiWriter) Write(data []byte) (int, error) {
	t.buf.Write(data)
	if !t.streaming {
		return len(data), nil
	}
	return len(data), t.processSSEBuffer()
}

func (t *OpenAIChatToGeminiWriter) Flush() {
	if t.streaming && t.flusher != nil {
		t.flusher.Flush()
	}
}

func (t *OpenAIChatToGeminiWriter) Finalize() error {
	if t.streaming {
		if t.buf.Len() > 0 {
			event := append([]byte(nil), t.buf.Bytes()...)
			t.buf.Reset()
			if err := t.translateEvent(event); err != nil {
				return err
			}
		}
		if t.finishReason != "" && !t.finished {
			if err := t.emitFinal(); err != nil {
				return err
			}
		}
		switch {
		case t.emptyStream:
			return ErrStreamEmpty
		case t.upstreamFailed || !t.finished:
			return ErrStreamIncomplete
		}
		return nil
	}
	t.inner.Header().Set("Content-Type", "application/json")
	if t.statusCode >= 400 {
		t.inner.WriteHeader(t.statusCode)
		_, err := t.inner.Write(geminiErrorFromOpenAI(t.statusCode, t.buf.Bytes()))
		return err
	}
	translated, err := geminiResponseFromOpenAIChat(t.buf.Bytes(), t.model, t.outputBasis)
	if err != nil {
		t.inner.WriteHeader(http.StatusBadGateway)
		_, _ = t.inner.Write(geminiErrorFromOpenAI(http.StatusBadGateway, nil))
		return err
	}
	t.inner.WriteHeader(t.statusCode)
	_, err = t.inner.Write(translated)
	return err
}

func (t *OpenAIChatToGeminiWriter) processSSEBuffer() error {
	for {
		event, n := t.scanner.Next(t.buf.Bytes())
		if n == 0 {
			return nil
		}
		err := t.translateEvent(event)
		t.buf.Next(n)
		if err != nil {
			return err
		}
	}
}

func (t *OpenAIChatToGeminiWriter) translateEvent(raw []byte) error {
	_, data := sse.ParseEvent(raw)
	if len(data) == 0 || t.finished {
		return nil
	}
	if string(bytes.TrimSpace(data)) == "[DONE]" {
		if t.finishReason == "" {
			t.finishReason = "stop"
		}
		return t.emitFinal()
	}
	chunk := gjson.ParseBytes(data)
	if upstreamErr := chunk.Get("error"); upstreamErr.Exists() {
		t.finished = true
		t.upstreamFailed = true
		return t.writeEvent(geminiErrorFromOpenAI(http.StatusBadGateway, data))
	}
	if u := chunk.Get("usage"); u.IsObject() {
		t.usageMetadata = geminiUsageFromOpenAI(u, t.outputBasis)
	}
	choice := chunk.Get("choices.0")
	delta := choice.Get("delta")
	reasoning := delta.Get("reasoning_content").String()
	if reasoning == "" {
		reasoning = delta.Get("reasoning").String()
	}
	if reasoning != "" {
		if err := t.emitParts([]any{map[string]any{"text": reasoning, "thought": true}}); err != nil {
			return err
		}
	}
	if text := delta.Get("content").String(); text != "" {
		if err := t.emitParts([]any{map[string]any{"text": text}}); err != nil {
			return err
		}
	}
	delta.Get("tool_calls").ForEach(func(_, call gjson.Result) bool {
		idx := int(call.Get("index").Int())
		pending, ok := t.toolCalls[idx]
		if !ok {
			pending = &geminiPendingCall{}
			t.toolCalls[idx] = pending
		}
		if id := call.Get("id").String(); id != "" {
			pending.id = id
		}
		if name := call.Get("function.name").String(); name != "" {
			pending.name = name
		}
		pending.arguments.WriteString(call.Get("function.arguments").String())
		return true
	})
	if reason := choice.Get("finish_reason").String(); reason != "" {
		t.finishReason = reason
	}
	return nil
}

func (t *OpenAIChatToGeminiWriter) emitParts(parts []any) error {
	t.sawOutput = true
	return t.writeEvent(t.candidateJSON(parts, ""))
}

func (t *OpenAIChatToGeminiWriter) emitFinal() error {
	t.finished = true
	indexes := make([]int, 0, len(t.toolCalls))
	for idx := range t.toolCalls {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	parts := make([]any, 0, len(indexes))
	for _, idx := range indexes {
		call := t.toolCalls[idx]
		if call.name != "" {
			parts = append(parts, geminiFunctionCallPart(call.id, call.name, call.arguments.String()))
		}
	}
	finishReason := geminiFinishReasonFromOpenAI(t.finishReason)
	if len(parts) == 0 && !t.sawOutput && finishReason == "STOP" {
		t.emptyStream = true
		return nil
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	return t.writeEvent(t.candidateJSON(parts, finishReason))
}

func (t *OpenAIChatToGeminiWriter) candidateJSON(parts []any, finishReason string) []byte {
	candidate := map[string]any{"content": map[string]any{"role": "model", "parts": parts}, "index": 0}
	if finishReason != "" {
		candidate["finishReason"] = finishReason
	}
	event := map[string]any{"candidates": []any{candidate}, "modelVersion": t.model}
	if finishReason != "" && t.usageMetadata != nil {
		event["usageMetadata"] = t.usageMetadata
	}
	encoded, _ := json.Marshal(event)
	return encoded
}

func (t *OpenAIChatToGeminiWriter) writeEvent(payload []byte) error {
	t.bw.WriteString("data: ")
	t.bw.Write(payload)
	t.bw.WriteString("\n\n")
	return sse.FlushWriter(t.bw, t.flusher)
}

func geminiFunctionCallPart(id, name, arguments string) map[string]any {
	var args any = map[string]any{}
	if strings.TrimSpace(arguments) != "" {
		var parsed map[string]any
		if json.Unmarshal([]byte(arguments), &parsed) == nil && parsed != nil {
			args = parsed
		}
	}
	call := map[string]any{"name": name, "args": args}
	if id != "" {
		call["id"] = id
	}
	return map[string]any{"functionCall": call}
}

func geminiFinishReasonFromOpenAI(reason string) string {
	switch reason {
	case "length":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	default:
		return "STOP"
	}
}

func geminiUsageFromOpenAI(u gjson.Result, basis usage.OutputBasis) map[string]any {
	candidates := u.Get("completion_tokens").Int()
	thoughts := u.Get("completion_tokens_details.reasoning_tokens").Int()
	if thoughts > 0 && basis != usage.OutputExcludesReasoning {
		candidates = max(0, candidates-thoughts)
	}
	metadata := map[string]any{
		"promptTokenCount":     u.Get("prompt_tokens").Int(),
		"candidatesTokenCount": candidates,
		"totalTokenCount":      u.Get("total_tokens").Int(),
	}
	if cached := u.Get("prompt_tokens_details.cached_tokens").Int(); cached > 0 {
		metadata["cachedContentTokenCount"] = cached
	}
	if thoughts > 0 {
		metadata["thoughtsTokenCount"] = thoughts
	}
	return metadata
}

func geminiResponseFromOpenAIChat(body []byte, model string, basis usage.OutputBasis) ([]byte, error) {
	if !gjson.ValidBytes(body) {
		return nil, ErrNotJSONObject
	}
	message := gjson.GetBytes(body, "choices.0.message")
	var parts []any
	reasoning := message.Get("reasoning_content").String()
	if reasoning == "" {
		reasoning = message.Get("reasoning").String()
	}
	if reasoning != "" {
		parts = append(parts, map[string]any{"text": reasoning, "thought": true})
	}
	if text := message.Get("content").String(); text != "" {
		parts = append(parts, map[string]any{"text": text})
	}
	message.Get("tool_calls").ForEach(func(_, call gjson.Result) bool {
		parts = append(parts, geminiFunctionCallPart(call.Get("id").String(), call.Get("function.name").String(), call.Get("function.arguments").String()))
		return true
	})
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	response := map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": parts},
			"finishReason": geminiFinishReasonFromOpenAI(gjson.GetBytes(body, "choices.0.finish_reason").String()),
			"index":        0,
		}},
		"modelVersion": model,
	}
	if u := gjson.GetBytes(body, "usage"); u.IsObject() {
		response["usageMetadata"] = geminiUsageFromOpenAI(u, basis)
	}
	return json.Marshal(response)
}

func geminiErrorFromOpenAI(status int, body []byte) []byte {
	message := gjson.GetBytes(body, "error.message").String()
	if message == "" {
		message = http.StatusText(status)
	}
	encoded, _ := json.Marshal(map[string]any{"error": map[string]any{"code": status, "message": message, "status": geminiErrorStatusFor(status)}})
	return encoded
}

func geminiErrorStatusFor(status int) string {
	switch {
	case status == http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case status == http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case status == http.StatusForbidden:
		return "PERMISSION_DENIED"
	case status >= 500:
		return "UNAVAILABLE"
	default:
		return "INVALID_ARGUMENT"
	}
}

var _ http.ResponseWriter = (*OpenAIChatToGeminiWriter)(nil)
var _ http.Flusher = (*OpenAIChatToGeminiWriter)(nil)
