package translate_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"
)

type streamFuzzTarget struct {
	name string
	make func(w http.ResponseWriter) http.ResponseWriter
}

func streamFuzzTargets() []streamFuzzTarget {
	return []streamFuzzTarget{
		{name: "SSETranslator", make: func(w http.ResponseWriter) http.ResponseWriter {
			return translate.NewSSETranslator(w, "claude-sonnet-5", nil)
		}},
		{name: "AnthropicSSETranslator", make: func(w http.ResponseWriter) http.ResponseWriter {
			return translate.NewAnthropicSSETranslator(w, "gpt-5.6-sol", nil)
		}},
		{name: "ResponsesWriter", make: func(w http.ResponseWriter) http.ResponseWriter {
			return translate.NewResponsesWriter(w, "gpt-5.6-sol")
		}},
		{name: "ResponsesToAnthropicWriter", make: func(w http.ResponseWriter) http.ResponseWriter {
			return translate.NewResponsesToAnthropicWriter(w, "claude-sonnet-5", nil)
		}},
		{name: "ResponsesToOpenAIChatWriter", make: func(w http.ResponseWriter) http.ResponseWriter {
			return translate.NewResponsesToOpenAIChatWriter(w, "gpt-5.6-sol", nil)
		}},
		{name: "GeminiToOpenAISSETranslator", make: func(w http.ResponseWriter) http.ResponseWriter {
			return translate.NewGeminiToOpenAISSETranslator(w, "gemini-3.1-pro", nil)
		}},
		{name: "OpenAIChatToGeminiWriter", make: func(w http.ResponseWriter) http.ResponseWriter {
			return translate.NewOpenAIChatToGeminiWriter(w, "gemini-3.1-pro")
		}},
	}
}

func FuzzStreamTranslators(f *testing.F) {
	seeds := [][]byte{
		[]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"model\":\"claude-sonnet-5\",\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\nevent: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\nevent: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"),
		[]byte("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hi\"}}]}\n\ndata: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"path\\\":\\\"a.go\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"),
		[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\",\"output\":[]}}\n\nevent: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\"output_index\":0,\"content_index\":0,\"delta\":\"ok\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"id\":\"msg_1\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}]}}\n\n"),
		[]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hello\"},{\"functionCall\":{\"name\":\"Bash\",\"args\":{\"cmd\":\"ls\"}},\"thoughtSignature\":\"sig1\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":5,\"candidatesTokenCount\":3}}\n\n"),
		[]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"hmm\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n"),
		[]byte("data: {bad json\n\ndata: \n\n"),
	}
	for _, seed := range seeds {
		f.Add(seed, uint8(0))
		f.Add(seed, uint8(1))
	}

	targets := streamFuzzTargets()
	chunkSizes := [...]int{0, 1, 3, 7, 31, 128}

	f.Fuzz(func(t *testing.T, payload []byte, chunkSeed uint8) {
		if len(payload) > 32*1024 {
			return
		}
		step := chunkSizes[int(chunkSeed)%len(chunkSizes)]
		for _, target := range targets {
			rec := httptest.NewRecorder()
			w := target.make(rec)
			if p, ok := w.(interface{ Prelude(bool) error }); ok {
				_ = p.Prelude(true)
			} else {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
			}
			writeChunked(w, payload, step)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			if fin, ok := w.(interface{ Finalize() error }); ok {
				_ = fin.Finalize()
			}
			assertEmittedSSEValidJSON(t, target.name, rec.Body.Bytes())
		}
	})
}

func writeChunked(w http.ResponseWriter, payload []byte, step int) {
	if step <= 0 || step >= len(payload) {
		_, _ = w.Write(payload)
		return
	}
	for off := 0; off < len(payload); off += step {
		end := min(off+step, len(payload))
		_, _ = w.Write(payload[off:end])
	}
}

func assertEmittedSSEValidJSON(t *testing.T, translatorName string, body []byte) {
	t.Helper()
	for line := range bytes.SplitSeq(body, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
			continue
		}
		if !json.Valid(data) {
			t.Fatalf("%s emitted invalid JSON SSE data line: %q", translatorName, string(data))
		}
	}
}

func FuzzCrossFormatRequestTranslation(f *testing.F) {
	seeds := [][]byte{
		[]byte(`{"model":"claude-sonnet-5","max_tokens":1024,"system":"be concise","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"text","text":"let me check"},{"type":"tool_use","id":"toolu_1","name":"Read","input":{"path":"a.go"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok","is_error":true}]}],"tools":[{"name":"Read","description":"read file","input_schema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}],"tool_choice":{"type":"tool","name":"Read"}}`),
		[]byte(`{"model":"gpt-5.6-sol","messages":[{"role":"system","content":"sys"},{"role":"user","content":"hi"},{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}}]},{"role":"tool","tool_call_id":"call_1","content":"ok"}],"tools":[{"type":"function","function":{"name":"Bash","parameters":{"type":"object","properties":{"cmd":{"type":"string"}}}}}],"tool_choice":"required"}`),
		[]byte(`{"model":"gpt-5.6-sol","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"function_call","call_id":"call_1","name":"Read","arguments":"{\"path\":\"a.go\"}"},{"type":"function_call_output","call_id":"call_1","output":"file contents"}],"tools":[{"type":"function","name":"Read","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}]}`),
		[]byte(`{"model":"gemini-3.1-pro","contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"functionCall":{"name":"Read","args":{"path":"a.go"}}}]},{"role":"user","parts":[{"functionResponse":{"name":"Read","response":{"result":"ok"}}}]}]}`),
		[]byte(`{}`),
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	anthropicOpts := translate.EmitOptions{TargetModel: "claude-sonnet-5", TargetProvider: providers.ProviderAnthropic}
	openaiOpts := translate.EmitOptions{TargetModel: "deepseek/deepseek-v4-pro", TargetProvider: providers.ProviderOpenRouter}
	responsesOpts := translate.EmitOptions{TargetModel: "gpt-5.6-sol", TargetProvider: providers.ProviderOpenAI}
	geminiOpts := translate.EmitOptions{TargetModel: "gemini-3.1-pro-preview", TargetProvider: providers.ProviderGoogle}

	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 32*1024 {
			return
		}
		if env, err := translate.ParseAnthropic(body); err == nil {
			checkPreparedValidJSON(t, "Anthropic->Anthropic", env.PrepareAnthropic, anthropicOpts)
			checkPreparedValidJSON(t, "Anthropic->OpenAI", env.PrepareOpenAI, openaiOpts)
			checkPreparedValidJSON(t, "Anthropic->Responses", env.PrepareOpenAIResponses, responsesOpts)
			checkPreparedValidJSON(t, "Anthropic->Gemini", env.PrepareGemini, geminiOpts)
		}
		if env, err := translate.ParseOpenAI(body); err == nil {
			checkPreparedValidJSON(t, "OpenAI->Anthropic", env.PrepareAnthropic, anthropicOpts)
			checkPreparedValidJSON(t, "OpenAI->OpenAI", env.PrepareOpenAI, openaiOpts)
			checkPreparedValidJSON(t, "OpenAI->Responses", env.PrepareOpenAIResponses, responsesOpts)
			checkPreparedValidJSON(t, "OpenAI->Gemini", env.PrepareGemini, geminiOpts)
		}
		if env, err := translate.ParseGemini(body); err == nil {
			checkPreparedValidJSON(t, "Gemini->Anthropic", env.PrepareAnthropic, anthropicOpts)
			checkPreparedValidJSON(t, "Gemini->OpenAI", env.PrepareOpenAI, openaiOpts)
			checkPreparedValidJSON(t, "Gemini->Responses", env.PrepareOpenAIResponses, responsesOpts)
			checkPreparedValidJSON(t, "Gemini->Gemini", env.PrepareGemini, geminiOpts)
		}
		if conv, err := translate.ConvertResponsesToChatCompletionsWithOptions(body, translate.ResponsesConversionOptions{PortableCodex: true}); err == nil && len(conv.Body) > 0 {
			if !json.Valid(conv.Body) {
				t.Fatalf("Responses->Chat(PortableCodex) emitted invalid JSON: %q", string(conv.Body))
			}
		}
		if conv, err := translate.ConvertResponsesToChatCompletionsWithOptions(body, translate.ResponsesConversionOptions{PortableCodex: true, LossyRescue: true}); err == nil && len(conv.Body) > 0 {
			if !json.Valid(conv.Body) {
				t.Fatalf("Responses->Chat(LossyRescue) emitted invalid JSON: %q", string(conv.Body))
			}
		}
	})
}

func checkPreparedValidJSON(t *testing.T, label string, prepare func(http.Header, translate.EmitOptions) (providers.PreparedRequest, error), opts translate.EmitOptions) {
	t.Helper()
	prep, err := prepare(http.Header{}, opts)
	if err != nil || len(prep.Body) == 0 {
		return
	}
	if !json.Valid(prep.Body) {
		t.Fatalf("%s emitted invalid JSON: %q", label, string(prep.Body))
	}
}
