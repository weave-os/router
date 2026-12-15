package translate_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/tidwall/gjson"
)

func FuzzStructuredAnthropicStream(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5}, uint8(0))
	f.Add([]byte{0, 1, 6, 7, 3, 4, 5}, uint8(1))
	f.Add([]byte{0, 8, 9, 3, 1, 2, 3, 4, 5}, uint8(2))
	f.Add([]byte{0, 1, 2, 4, 5, 1, 2}, uint8(1))
	f.Add([]byte{0, 0, 6, 0, 5, 0, 3, 0}, uint8(0))

	chunkSizes := [...]int{0, 1, 7, 31}

	f.Fuzz(func(t *testing.T, ops []byte, chunkSeed uint8) {
		if len(ops) == 0 || len(ops) > 64 {
			return
		}
		stream := buildStructuredAnthropicSSE(ops)
		step := chunkSizes[int(chunkSeed)%len(chunkSizes)]

		rec := httptest.NewRecorder()
		w := translate.NewSSETranslator(rec, "claude-sonnet-5", nil)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		writeChunked(w, stream, step)
		w.Flush()
		finErr := w.Finalize()
		assertEmittedSSEValidJSON(t, "SSETranslator", rec.Body.Bytes())
		requireDone := finErr == nil && bytes.Contains(stream, []byte("event: message_stop"))
		assertOpenAIChatLifecycleValid(t, "SSETranslator", rec.Body.Bytes(), stream, requireDone)
	})
}

func FuzzStructuredGeminiStream(f *testing.F) {
	f.Add([]byte{0, 0, 1, 0, 3, 0}, uint8(0))
	f.Add([]byte{2, 0, 1, 1, 3, 1}, uint8(1))
	f.Add([]byte{0, 1, 3, 0, 0, 2}, uint8(2))

	chunkSizes := [...]int{0, 1, 7, 31}

	f.Fuzz(func(t *testing.T, ops []byte, chunkSeed uint8) {
		if len(ops) == 0 || len(ops) > 64 {
			return
		}
		stream := buildStructuredGeminiSSE(ops)
		step := chunkSizes[int(chunkSeed)%len(chunkSizes)]

		rec := httptest.NewRecorder()
		w := translate.NewGeminiToOpenAISSETranslator(rec, "gemini-3.1-pro", nil)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		writeChunked(w, stream, step)
		w.Flush()
		finErr := w.Finalize()
		assertEmittedSSEValidJSON(t, "GeminiToOpenAISSETranslator", rec.Body.Bytes())
		requireDone := finErr == nil && bytes.Contains(stream, []byte(`"finishReason"`))
		assertOpenAIChatLifecycleValid(t, "GeminiToOpenAISSETranslator", rec.Body.Bytes(), stream, requireDone)
	})
}

func buildStructuredAnthropicSSE(ops []byte) []byte {
	var sb strings.Builder
	stopReasons := [...]string{"end_turn", "max_tokens", "tool_use", "stop_sequence"}
	for i := 0; i < len(ops); i += 2 {
		op := ops[i] % 10
		arg := byte(0)
		if i+1 < len(ops) {
			arg = ops[i+1]
		}
		idx := int(arg & 3)
		switch op {
		case 0:
			sb.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-5\",\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n")
		case 1:
			sb.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		case 2:
			sb.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n")
		case 3:
			sb.WriteString("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString("}\n\n")
		case 4:
			sb.WriteString("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"")
			sb.WriteString(stopReasons[int(arg)%len(stopReasons)])
			sb.WriteString("\"},\"usage\":{\"output_tokens\":4}}\n\n")
		case 5:
			sb.WriteString("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		case 6:
			sb.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString("\",\"name\":\"Read\",\"input\":{}}}\n\n")
		case 7:
			sb.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"path\\\":\\\"a.go\\\"}\"}}\n\n")
		case 8:
			sb.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n")
		case 9:
			sb.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"hmm\"}}\n\n")
		}
	}
	return []byte(sb.String())
}

func buildStructuredGeminiSSE(ops []byte) []byte {
	var sb strings.Builder
	finishReasons := [...]string{"STOP", "MAX_TOKENS", "SAFETY", "MALFORMED_FUNCTION_CALL"}
	for i := 0; i < len(ops); i += 2 {
		op := ops[i] % 4
		arg := byte(0)
		if i+1 < len(ops) {
			arg = ops[i+1]
		}
		switch op {
		case 0:
			sb.WriteString("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hello\"}]}}]}\n\n")
		case 1:
			sb.WriteString("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":\"Read\",\"args\":{\"path\":\"a.go\"}},\"thoughtSignature\":\"sig1\"}]}}]}\n\n")
		case 2:
			sb.WriteString("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"thinking\",\"thought\":true}]}}]}\n\n")
		case 3:
			sb.WriteString("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[]},\"finishReason\":\"")
			sb.WriteString(finishReasons[int(arg)%len(finishReasons)])
			sb.WriteString("\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":5}}\n\n")
		}
	}
	return []byte(sb.String())
}

func assertOpenAIChatLifecycleValid(t *testing.T, name string, emitted, input []byte, requireDone bool) {
	t.Helper()
	sawDone := false
	finishCount := 0
	for line := range bytes.SplitSeq(emitted, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(data) == 0 {
			continue
		}
		if sawDone {
			t.Fatalf("%s emitted data after [DONE]: %q\ninput:\n%s\nemitted:\n%s", name, string(data), input, emitted)
		}
		if bytes.Equal(data, []byte("[DONE]")) {
			sawDone = true
			continue
		}
		if !json.Valid(data) {
			continue
		}
		if fr := gjson.GetBytes(data, "choices.0.finish_reason"); fr.Type == gjson.String && fr.Str != "" {
			finishCount++
			if finishCount > 1 {
				t.Fatalf("%s emitted duplicate finish_reason (%d)\ninput:\n%s\nemitted:\n%s", name, finishCount, input, emitted)
			}
		}
	}
	if requireDone && !sawDone {
		t.Fatalf("%s did not emit [DONE] on completed stream\ninput:\n%s\nemitted:\n%s", name, input, emitted)
	}
}
