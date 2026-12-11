package translate_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"
)

// hotPathAnthropicRequest is an agentic Anthropic Messages turn: a system
// prompt, tool definitions and a completed tool call, the shape coding
// clients send on most turns.
var hotPathAnthropicRequest = []byte(`{
	"model": "claude-sonnet-4-5",
	"max_tokens": 8192,
	"stream": true,
	"system": [{"type": "text", "text": "You are a coding assistant working in a Go repository."}],
	"tools": [
		{"name": "read_file", "description": "Read a file from the workspace.", "input_schema": {"type": "object", "properties": {"path": {"type": "string"}}, "required": ["path"]}},
		{"name": "run_command", "description": "Run a shell command.", "input_schema": {"type": "object", "properties": {"command": {"type": "string"}, "timeout_ms": {"type": "integer"}}, "required": ["command"]}}
	],
	"messages": [
		{"role": "user", "content": [{"type": "text", "text": "Why does the build fail? Read main.go first."}]},
		{"role": "assistant", "content": [
			{"type": "text", "text": "I will read main.go."},
			{"type": "tool_use", "id": "toolu_bench_1", "name": "read_file", "input": {"path": "main.go"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_bench_1", "content": "package main\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n"}
		]},
		{"role": "assistant", "content": [{"type": "text", "text": "main.go uses fmt without importing it."}]},
		{"role": "user", "content": [{"type": "text", "text": "Fix it and run the tests."}]}
	]
}`)

func benchJSONString(v any) string {
	enc, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(enc)
}

// benchFileBody is a short snippet repeated to ~2 KB to build a tool_result of
// the size a read_file call returns.
const benchFileBody = "package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n\n// build wires the command entry point.\nfunc build() error {\n\treturn nil\n}\n"

// hotPathAnthropicLongHistory builds the shape a long coding session sends on
// its later turns: a system prompt, ten tools, and a forty-message history of
// interleaved text, tool_use and tool_result blocks. It is generated in-test so
// the payload stays deterministic and no fixture file drifts out of date.
func hotPathAnthropicLongHistory() []byte {
	toolNames := []string{
		"read_file", "write_file", "list_dir", "search", "run_command",
		"apply_patch", "git_status", "git_diff", "fetch_url", "think",
	}
	var fileResult strings.Builder
	for fileResult.Len() < 2048 {
		fileResult.WriteString(benchFileBody)
	}

	var b strings.Builder
	b.WriteString(`{"model":"claude-sonnet-4-5","max_tokens":8192,"stream":true,`)
	b.WriteString(`"system":[{"type":"text","text":`)
	b.WriteString(benchJSONString("You are a coding assistant working in a Go repository. Read files before editing them."))
	b.WriteString(`}],"tools":[`)
	for i, name := range toolNames {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"name":`)
		b.WriteString(benchJSONString(name))
		b.WriteString(`,"description":`)
		b.WriteString(benchJSONString("Tool " + name + " used by the coding assistant."))
		b.WriteString(`,"input_schema":{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"},"query":{"type":"string"},"command":{"type":"string"},"timeout_ms":{"type":"integer"}},"required":["path"]}}`)
	}
	b.WriteString(`],"messages":[`)
	const turns = 40
	for i := 0; i < turns; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		if i%2 == 0 {
			b.WriteString(`{"role":"user","content":[`)
			if i > 0 {
				b.WriteString(`{"type":"tool_result","tool_use_id":`)
				b.WriteString(benchJSONString("toolu_bench_" + strconv.Itoa(i-1)))
				b.WriteString(`,"content":`)
				b.WriteString(benchJSONString(fileResult.String()))
				b.WriteString(`},`)
			}
			b.WriteString(`{"type":"text","text":`)
			b.WriteString(benchJSONString("Turn " + strconv.Itoa(i) + ": continue fixing the failing build and report what changed."))
			b.WriteString(`}]}`)
			continue
		}
		name := toolNames[(i/2)%len(toolNames)]
		b.WriteString(`{"role":"assistant","content":[{"type":"text","text":`)
		b.WriteString(benchJSONString("Turn " + strconv.Itoa(i) + ": I will inspect the code before making a change."))
		b.WriteString(`},{"type":"tool_use","id":`)
		b.WriteString(benchJSONString("toolu_bench_" + strconv.Itoa(i)))
		b.WriteString(`,"name":`)
		b.WriteString(benchJSONString(name))
		b.WriteString(`,"input":{"path":"internal/translate/emit_openai.go","command":"go build ./...","timeout_ms":30000}}]}`)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

type hotPathHop struct {
	name    string
	parse   func([]byte) (*translate.RequestEnvelope, error)
	prepare func(*translate.RequestEnvelope) (providers.PreparedRequest, error)
	// emittedCallNames lists the tool-call names the emitted body carries, so
	// the check proves the call survived instead of matching a substring that
	// is also present in the request's tool schemas.
	emittedCallNames func(body []byte) ([]string, error)
}

func decodeBody(body []byte) (map[string]any, error) {
	var v map[string]any
	err := json.Unmarshal(body, &v)
	return v, err
}

func objectList(v any) []map[string]any {
	list, _ := v.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// openAICallNames reads messages[].tool_calls[].function.name.
func openAICallNames(body []byte) ([]string, error) {
	v, err := decodeBody(body)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, msg := range objectList(v["messages"]) {
		for _, call := range objectList(msg["tool_calls"]) {
			if fn, ok := call["function"].(map[string]any); ok {
				if name, ok := fn["name"].(string); ok {
					names = append(names, name)
				}
			}
		}
	}
	return names, nil
}

// anthropicCallNames reads messages[].content[].name for tool_use blocks.
func anthropicCallNames(body []byte) ([]string, error) {
	v, err := decodeBody(body)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, msg := range objectList(v["messages"]) {
		for _, block := range objectList(msg["content"]) {
			if block["type"] == "tool_use" {
				if name, ok := block["name"].(string); ok {
					names = append(names, name)
				}
			}
		}
	}
	return names, nil
}

// geminiCallNames reads contents[].parts[].functionCall.name.
func geminiCallNames(body []byte) ([]string, error) {
	v, err := decodeBody(body)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, content := range objectList(v["contents"]) {
		for _, part := range objectList(content["parts"]) {
			if call, ok := part["functionCall"].(map[string]any); ok {
				if name, ok := call["name"].(string); ok {
					names = append(names, name)
				}
			}
		}
	}
	return names, nil
}

var (
	hopToOpenAI = hotPathHop{
		name:             "openai",
		parse:            translate.ParseOpenAI,
		emittedCallNames: openAICallNames,
		prepare: func(e *translate.RequestEnvelope) (providers.PreparedRequest, error) {
			return e.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: "gpt-4.1"})
		},
	}
	hopToGemini = hotPathHop{
		name:             "gemini",
		parse:            translate.ParseGemini,
		emittedCallNames: geminiCallNames,
		prepare: func(e *translate.RequestEnvelope) (providers.PreparedRequest, error) {
			return e.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-flash"})
		},
	}
	hopToAnthropic = hotPathHop{
		name:             "anthropic",
		parse:            translate.ParseAnthropic,
		emittedCallNames: anthropicCallNames,
		prepare: func(e *translate.RequestEnvelope) (providers.PreparedRequest, error) {
			return e.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-5"})
		},
	}
)

func translateChain(body []byte, chain []hotPathHop) ([]byte, error) {
	for i := 1; i < len(chain); i++ {
		envelope, err := chain[i-1].parse(body)
		if err != nil {
			return nil, err
		}
		prepared, err := chain[i].prepare(envelope)
		if err != nil {
			return nil, err
		}
		body = prepared.Body
	}
	return body, nil
}

// BenchmarkHotPathRequestTranslation measures parse + emit for each request
// hop the proxy runs, and an Anthropic → OpenAI → Anthropic → Gemini chain.
// Gemini ingress is only emitted back to Gemini, so it has no cross-format hop.
func BenchmarkHotPathRequestTranslation(b *testing.B) {
	toOpenAI, err := translateChain(hotPathAnthropicRequest, []hotPathHop{hopToAnthropic, hopToOpenAI})
	if err != nil {
		b.Fatal(err)
	}
	toGemini, err := translateChain(hotPathAnthropicRequest, []hotPathHop{hopToAnthropic, hopToGemini})
	if err != nil {
		b.Fatal(err)
	}
	large := largeHotPathAnthropicRequest()
	cases := []struct {
		name  string
		input []byte
		chain []hotPathHop
	}{
		{"anthropic-to-openai", hotPathAnthropicRequest, []hotPathHop{hopToAnthropic, hopToOpenAI}},
		{"anthropic-to-gemini", hotPathAnthropicRequest, []hotPathHop{hopToAnthropic, hopToGemini}},
		{"openai-to-anthropic", toOpenAI, []hotPathHop{hopToOpenAI, hopToAnthropic}},
		{"openai-to-gemini", toOpenAI, []hotPathHop{hopToOpenAI, hopToGemini}},
		{"gemini-to-gemini", toGemini, []hotPathHop{hopToGemini, hopToGemini}},
		{"round-trip", hotPathAnthropicRequest, []hotPathHop{hopToAnthropic, hopToOpenAI, hopToAnthropic, hopToGemini}},
		{"long-history-round-trip", hotPathAnthropicLongHistory(), []hotPathHop{hopToAnthropic, hopToOpenAI, hopToAnthropic, hopToGemini}},
		{"anthropic-500kb-to-openai", large, []hotPathHop{hopToAnthropic, hopToOpenAI}},
		{"anthropic-500kb-to-anthropic", large, []hotPathHop{hopToAnthropic, hopToAnthropic}},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			out, err := translateChain(tc.input, tc.chain)
			if err != nil {
				b.Fatal(err)
			}
			last := tc.chain[len(tc.chain)-1]
			names, err := last.emittedCallNames(out)
			if err != nil || !slices.Contains(names, "read_file") {
				b.Fatalf("%s output lost the read_file tool call (calls: %v, err: %v)", last.name, names, err)
			}
			b.SetBytes(int64(len(tc.input)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := translateChain(tc.input, tc.chain); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// largeHotPathAnthropicRequest is a ~500 KB agentic Anthropic turn: a long
// system prompt, a broad tool list, a completed tool call and a large
// tool_result, the shape a coding client sends on a big-context turn. It
// exercises the message-rewrite and top-level-field passes at scale.
func largeHotPathAnthropicRequest() []byte {
	var b strings.Builder
	b.WriteString(`{"model":"claude-sonnet-4-5","max_tokens":8192,"stream":true,`)
	b.WriteString(`"system":[{"type":"text","text":"You are a coding assistant working in a large Go repository with strict layering rules."}]`)
	b.WriteString(`,"tools":[`)
	for i := 0; i < 40; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		name := fmt.Sprintf("tool_%d", i)
		if i == 0 {
			name = "read_file"
		}
		fmt.Fprintf(&b, `{"name":%q,"description":"Tool %d for the benchmark suite.","input_schema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}`, name, i)
	}
	b.WriteString(`],"messages":[`)
	b.WriteString(`{"role":"user","content":[{"type":"text","text":"Why does the build fail? Read main.go and the rest of the package first."}]}`)
	b.WriteString(`,{"role":"assistant","content":[{"type":"text","text":"I will read main.go."},{"type":"tool_use","id":"toolu_bench_1","name":"read_file","input":{"path":"main.go"}}]}`)
	b.WriteString(`,{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_bench_1","content":"`)
	for i := 0; i < 12000; i++ {
		b.WriteString("line of source output for the benchmark\\n")
	}
	b.WriteString(`"}]}`)
	b.WriteString(`,{"role":"assistant","content":[{"type":"text","text":"main.go uses fmt without importing it."}]}`)
	b.WriteString(`,{"role":"user","content":[{"type":"text","text":"Fix it and run the tests."}]}]}`)
	return []byte(b.String())
}
