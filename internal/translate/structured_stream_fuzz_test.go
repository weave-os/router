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

func FuzzStructuredOpenAIChatStream(f *testing.F) {
	f.Add([]byte{0, 1, 2, 0, 5, 0, 7}, uint8(0))
	f.Add([]byte{1, 0, 2, 0, 3, 1, 5, 2, 7}, uint8(2))
	f.Add([]byte{2, 0, 2, 1, 0, 2, 5, 1, 7}, uint8(1))
	f.Add([]byte{4, 0, 0, 1, 5, 0, 7}, uint8(3))
	f.Add([]byte{1, 1, 5, 1}, uint8(1))

	chunkSizes := [...]int{0, 1, 7, 31}

	f.Fuzz(func(t *testing.T, ops []byte, chunkSeed uint8) {
		if len(ops) == 0 || len(ops) > 64 {
			return
		}
		stream := buildStructuredChatSSE(ops)
		step := chunkSizes[int(chunkSeed)%len(chunkSizes)]

		recAnth := httptest.NewRecorder()
		wAnth := translate.NewAnthropicSSETranslator(recAnth, "gpt-5.6-sol", nil)
		wAnth.Header().Set("Content-Type", "text/event-stream")
		wAnth.WriteHeader(http.StatusOK)
		writeChunked(wAnth, stream, step)
		wAnth.Flush()
		_ = wAnth.Finalize()
		assertEmittedSSEValidJSON(t, "AnthropicSSETranslator", recAnth.Body.Bytes())
		assertAnthropicLifecycleValid(t, "AnthropicSSETranslator", recAnth.Body.Bytes(), stream)

		recResp := httptest.NewRecorder()
		wResp := translate.NewResponsesWriter(recResp, "gpt-5.6-sol")
		wResp.Header().Set("Content-Type", "text/event-stream")
		wResp.WriteHeader(http.StatusOK)
		writeChunked(wResp, stream, step)
		wResp.Flush()
		_ = wResp.Finalize()
		assertEmittedSSEValidJSON(t, "ResponsesWriter", recResp.Body.Bytes())
		assertResponsesLifecycleValid(t, "ResponsesWriter", recResp.Body.Bytes(), stream)

		recGem := httptest.NewRecorder()
		wGem := translate.NewOpenAIChatToGeminiWriter(recGem, "gemini-3.1-pro")
		wGem.Header().Set("Content-Type", "text/event-stream")
		wGem.WriteHeader(http.StatusOK)
		writeChunked(wGem, stream, step)
		wGem.Flush()
		_ = wGem.Finalize()
		assertEmittedSSEValidJSON(t, "OpenAIChatToGeminiWriter", recGem.Body.Bytes())
	})
}

func FuzzStructuredResponsesStream(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 6}, uint8(0))
	f.Add([]byte{0, 4, 5, 3, 7}, uint8(1))
	f.Add([]byte{0, 1, 4, 5, 2, 6}, uint8(2))
	f.Add([]byte{0, 4, 8}, uint8(1))

	chunkSizes := [...]int{0, 1, 7, 31}

	f.Fuzz(func(t *testing.T, ops []byte, chunkSeed uint8) {
		if len(ops) == 0 || len(ops) > 64 {
			return
		}
		stream := buildStructuredResponsesSSE(ops)
		step := chunkSizes[int(chunkSeed)%len(chunkSizes)]

		recAnth := httptest.NewRecorder()
		wAnth := translate.NewResponsesToAnthropicWriter(recAnth, "claude-sonnet-5", nil)
		_ = wAnth.Prelude(true)
		writeChunked(wAnth, stream, step)
		wAnth.Flush()
		_ = wAnth.Finalize()
		assertEmittedSSEValidJSON(t, "ResponsesToAnthropicWriter", recAnth.Body.Bytes())
		assertAnthropicLifecycleValid(t, "ResponsesToAnthropicWriter", recAnth.Body.Bytes(), stream)

		recChat := httptest.NewRecorder()
		wChat := translate.NewResponsesToOpenAIChatWriter(recChat, "gpt-5.6-sol", nil)
		_ = wChat.Prelude(true)
		writeChunked(wChat, stream, step)
		wChat.Flush()
		_ = wChat.Finalize()
		assertEmittedSSEValidJSON(t, "ResponsesToOpenAIChatWriter", recChat.Body.Bytes())
		assertOpenAIChatLifecycleValid(t, "ResponsesToOpenAIChatWriter", recChat.Body.Bytes(), stream, false)
	})
}

func buildStructuredChatSSE(ops []byte) []byte {
	var sb strings.Builder
	finishReasons := [...]string{"stop", "length", "tool_calls", "content_filter"}
	texts := [...]string{"hello", " world", "", `{"a":1}`, "line1\nline2"}
	toolNames := [...]string{"Read", "Edit", "Bash"}
	for i := 0; i < len(ops); i += 2 {
		op := ops[i] % 8
		arg := byte(0)
		if i+1 < len(ops) {
			arg = ops[i+1]
		}
		switch op {
		case 0:
			sb.WriteString(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":`)
			sb.WriteString(strconv.Quote(texts[int(arg)%len(texts)]))
			sb.WriteString("}}]}\n\n")
		case 1:
			field := "reasoning_content"
			if arg&1 == 1 {
				field = "reasoning"
			}
			sb.WriteString(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"`)
			sb.WriteString(field)
			sb.WriteString(`":`)
			sb.WriteString(strconv.Quote(texts[int(arg>>1)%len(texts)]))
			sb.WriteString("}}]}\n\n")
		case 2:
			idx := int(arg & 3)
			sb.WriteString(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":`)
			sb.WriteString(strconv.Itoa(idx))
			if arg&4 == 0 {
				sb.WriteString(`,"id":"call_`)
				sb.WriteString(strconv.Itoa(idx))
				sb.WriteString(`","type":"function","function":{"name":"`)
				sb.WriteString(toolNames[idx%len(toolNames)])
				sb.WriteString(`","arguments":"{\"x\":1}"}`)
			} else {
				sb.WriteString(`,"function":{"arguments":"}"}`)
			}
			sb.WriteString("}]}}]}\n\n")
		case 3:
			idx := int(arg & 3)
			sb.WriteString(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_noidx_`)
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(`","type":"function","function":{"name":"`)
			sb.WriteString(toolNames[idx%len(toolNames)])
			sb.WriteString(`","arguments":"{}"}}]}}]}` + "\n\n")
		case 4:
			sb.WriteString(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"refusal":`)
			sb.WriteString(strconv.Quote(texts[int(arg)%len(texts)]))
			sb.WriteString("}}]}\n\n")
		case 5:
			sb.WriteString(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"`)
			sb.WriteString(finishReasons[int(arg)%len(finishReasons)])
			sb.WriteString(`"}]}`)
			sb.WriteString("\n\n")
		case 6:
			sb.WriteString(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
			sb.WriteString("\n\n")
		case 7:
			sb.WriteString("data: [DONE]\n\n")
		}
	}
	return []byte(sb.String())
}

func buildStructuredResponsesSSE(ops []byte) []byte {
	var sb strings.Builder
	for i := 0; i < len(ops); i += 2 {
		op := ops[i] % 9
		arg := byte(0)
		if i+1 < len(ops) {
			arg = ops[i+1]
		}
		idx := int(arg & 3)
		switch op {
		case 0:
			sb.WriteString("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\",\"output\":[]}}\n\n")
		case 1:
			sb.WriteString("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"item\":{\"type\":\"message\",\"id\":\"msg_")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString("\",\"role\":\"assistant\",\"content\":[]}}\n\n")
		case 2:
			sb.WriteString("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString("\",\"output_index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"content_index\":0,\"delta\":\"hi\"}\n\n")
		case 3:
			sb.WriteString("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"item\":{\"type\":\"message\",\"id\":\"msg_")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString("\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}}\n\n")
		case 4:
			sb.WriteString("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"item\":{\"type\":\"function_call\",\"id\":\"fc_")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString("\",\"call_id\":\"call_")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString("\",\"name\":\"Read\",\"arguments\":\"\"}}\n\n")
		case 5:
			sb.WriteString("event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"fc_")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString("\",\"output_index\":")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(",\"delta\":\"{\\\"a\\\":1}\"}\n\n")
		case 6:
			sb.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n")
		case 7:
			sb.WriteString("event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"resp_1\",\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"},\"output\":[]}}\n\n")
		case 8:
			sb.WriteString("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_1\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"boom\"},\"output\":[]}}\n\n")
		}
	}
	return []byte(sb.String())
}

type anthropicLifecycleChecker struct {
	name           string
	input          []byte
	emitted        []byte
	openBlocks     map[int]bool
	seenBlocks     map[int]bool
	messageStarted bool
	messageStopped bool
}

func (c *anthropicLifecycleChecker) check(t *testing.T, evType string, data []byte) {
	t.Helper()
	switch evType {
	case "message_start":
		if c.messageStarted || c.messageStopped {
			t.Fatalf("%s emitted invalid message_start (started=%v stopped=%v)\ninput:\n%s\nemitted:\n%s", c.name, c.messageStarted, c.messageStopped, c.input, c.emitted)
		}
		c.messageStarted = true
	case "content_block_start":
		idx := int(gjson.GetBytes(data, "index").Int())
		if !c.messageStarted || c.messageStopped || c.seenBlocks[idx] {
			t.Fatalf("%s emitted invalid content_block_start index=%d (started=%v stopped=%v)\ninput:\n%s\nemitted:\n%s", c.name, idx, c.messageStarted, c.messageStopped, c.input, c.emitted)
		}
		c.seenBlocks[idx] = true
		c.openBlocks[idx] = true
	case "content_block_delta":
		idx := int(gjson.GetBytes(data, "index").Int())
		if c.messageStopped || !c.openBlocks[idx] {
			t.Fatalf("%s emitted content_block_delta for non-open index %d (stopped=%v)\ninput:\n%s\nemitted:\n%s", c.name, idx, c.messageStopped, c.input, c.emitted)
		}
	case "content_block_stop":
		idx := int(gjson.GetBytes(data, "index").Int())
		if c.messageStopped || !c.openBlocks[idx] {
			t.Fatalf("%s emitted content_block_stop for non-open index %d (stopped=%v)\ninput:\n%s\nemitted:\n%s", c.name, idx, c.messageStopped, c.input, c.emitted)
		}
		delete(c.openBlocks, idx)
	case "message_delta":
		if c.messageStopped {
			t.Fatalf("%s emitted message_delta after message_stop\ninput:\n%s\nemitted:\n%s", c.name, c.input, c.emitted)
		}
	case "message_stop":
		if len(c.openBlocks) > 0 || c.messageStopped {
			t.Fatalf("%s emitted invalid message_stop (open=%v stopped=%v)\ninput:\n%s\nemitted:\n%s", c.name, c.openBlocks, c.messageStopped, c.input, c.emitted)
		}
		c.messageStopped = true
	}
}

func assertAnthropicLifecycleValid(t *testing.T, name string, emitted, input []byte) {
	t.Helper()
	checker := anthropicLifecycleChecker{
		name:       name,
		input:      input,
		emitted:    emitted,
		openBlocks: map[int]bool{},
		seenBlocks: map[int]bool{},
	}
	for line := range bytes.SplitSeq(emitted, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(data) == 0 || !json.Valid(data) {
			continue
		}
		checker.check(t, gjson.GetBytes(data, "type").Str, data)
	}
}

func TestResponsesWriter_IgnoresChunksAfterCompleted(t *testing.T) {
	stream := []byte(
		"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_0\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"x\\\":1}\"}}]}}]}\n\n" +
			"data: [DONE]\n\n" +
			"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"trailing\"}}]}\n\n",
	)
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-sol")
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(stream)
	if err != nil {
		t.Fatal(err)
	}
	w.Flush()
	assertEmittedSSEValidJSON(t, "ResponsesWriter", rec.Body.Bytes())
	assertResponsesLifecycleValid(t, "ResponsesWriter", rec.Body.Bytes(), stream)
}

func TestResponsesWriter_IgnoresDeltasAfterFinishReason(t *testing.T) {
	stream := []byte(
		"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello\"}}]}\n\n" +
			"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"late\"}}]}\n\n" +
			"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\n" +
			"data: [DONE]\n\n",
	)
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-sol")
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(stream)
	if err != nil {
		t.Fatal(err)
	}
	w.Flush()
	assertEmittedSSEValidJSON(t, "ResponsesWriter", rec.Body.Bytes())
	assertResponsesLifecycleValid(t, "ResponsesWriter", rec.Body.Bytes(), stream)
	if bytes.Contains(rec.Body.Bytes(), []byte(`"late"`)) {
		t.Fatalf("late delta after finish_reason leaked into stream:\n%s", rec.Body.String())
	}
}

func TestSSETranslator_SuppressesDuplicateFinishReasonAndPostStopToolBlock(t *testing.T) {
	stream := []byte(
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-5\",\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_0\",\"name\":\"Read\",\"input\":{}}}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":4}}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
	)
	rec := httptest.NewRecorder()
	w := translate.NewSSETranslator(rec, "claude-sonnet-5", nil)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(stream)
	if err != nil {
		t.Fatal(err)
	}
	w.Flush()
	assertEmittedSSEValidJSON(t, "SSETranslator", rec.Body.Bytes())
	assertOpenAIChatLifecycleValid(t, "SSETranslator", rec.Body.Bytes(), stream, true)
}

func TestSSETranslator_UsageOnlyDeltaBeforeStopReason(t *testing.T) {
	stream := []byte(
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-5\",\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{},\"usage\":{\"output_tokens\":2}}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":4}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	)
	rec := httptest.NewRecorder()
	w := translate.NewSSETranslator(rec, "claude-sonnet-5", nil)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(stream); err != nil {
		t.Fatal(err)
	}
	w.Flush()
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	assertEmittedSSEValidJSON(t, "SSETranslator", rec.Body.Bytes())
	assertOpenAIChatLifecycleValid(t, "SSETranslator", rec.Body.Bytes(), stream, true)
}

func TestSSETranslator_IgnoresToolBlockStopAfterMessageStop(t *testing.T) {
	stream := []byte(
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-5\",\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_0\",\"name\":\"Read\",\"input\":{}}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
	)
	rec := httptest.NewRecorder()
	w := translate.NewSSETranslator(rec, "claude-sonnet-5", nil)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(stream); err != nil {
		t.Fatal(err)
	}
	w.Flush()
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	assertEmittedSSEValidJSON(t, "SSETranslator", rec.Body.Bytes())
	assertOpenAIChatLifecycleValid(t, "SSETranslator", rec.Body.Bytes(), stream, true)
}

func TestResponsesToAnthropicWriter_NoOrphanBlockStopAfterCompleted(t *testing.T) {
	stream := []byte(
		"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"type\":\"function_call\",\"id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":\"Read\",\"arguments\":\"\"}}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_2\",\"output_index\":2,\"content_index\":0,\"delta\":\"hi\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n" +
			"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"id\":\"fc_0\",\"call_id\":\"call_0\",\"name\":\"Read\",\"arguments\":\"\"}}\n\n",
	)
	rec := httptest.NewRecorder()
	w := translate.NewResponsesToAnthropicWriter(rec, "claude-sonnet-5", nil)
	if err := w.Prelude(true); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(stream); err == nil {
		t.Fatal("expected error when function_call arrives after response.completed")
	}
	w.Flush()
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	assertEmittedSSEValidJSON(t, "ResponsesToAnthropicWriter", rec.Body.Bytes())
	assertAnthropicLifecycleValid(t, "ResponsesToAnthropicWriter", rec.Body.Bytes(), stream)
	if !bytes.Contains(rec.Body.Bytes(), []byte("event: message_stop")) {
		t.Fatalf("expected message_stop in finalized stream:\n%s", rec.Body.String())
	}
}

func assertResponsesLifecycleValid(t *testing.T, name string, emitted, input []byte) {
	t.Helper()
	terminalCount := 0
	openItems := map[int]bool{}
	seenItems := map[int]bool{}
	for line := range bytes.SplitSeq(emitted, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(data) == 0 || !json.Valid(data) {
			continue
		}
		evType := gjson.GetBytes(data, "type").Str
		if terminalCount > 0 {
			t.Fatalf("%s emitted %s after terminal response event\ninput:\n%s\nemitted:\n%s", name, evType, input, emitted)
		}
		switch evType {
		case "response.output_item.added":
			idx := int(gjson.GetBytes(data, "output_index").Int())
			if seenItems[idx] {
				t.Fatalf("%s emitted duplicate response.output_item.added for output_index %d\ninput:\n%s\nemitted:\n%s", name, idx, input, emitted)
			}
			seenItems[idx] = true
			openItems[idx] = true
		case "response.output_text.delta", "response.function_call_arguments.delta":
			idx := int(gjson.GetBytes(data, "output_index").Int())
			if !openItems[idx] {
				t.Fatalf("%s emitted %s for non-open output_index %d\ninput:\n%s\nemitted:\n%s", name, evType, idx, input, emitted)
			}
		case "response.output_item.done":
			idx := int(gjson.GetBytes(data, "output_index").Int())
			if !openItems[idx] {
				t.Fatalf("%s emitted response.output_item.done for non-open output_index %d\ninput:\n%s\nemitted:\n%s", name, idx, input, emitted)
			}
			delete(openItems, idx)
		case "response.completed", "response.incomplete", "response.failed":
			if len(openItems) > 0 {
				t.Fatalf("%s emitted %s with unclosed output items %v\ninput:\n%s\nemitted:\n%s", name, evType, openItems, input, emitted)
			}
			terminalCount++
		}
	}
}
