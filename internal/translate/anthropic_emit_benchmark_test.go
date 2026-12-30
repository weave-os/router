package translate_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func codingSessionBody(tb testing.TB, turns, messageBreakpoints, documentBytes int) []byte {
	tb.Helper()
	ephemeral := map[string]any{"type": "ephemeral"}
	tools := make([]any, 24)
	for i := range tools {
		properties := map[string]any{}
		for field := range 8 {
			properties[fmt.Sprintf("field_%d", field)] = map[string]any{"type": "string", "description": strings.Repeat("How <this> field & its default behave. ", 4)}
		}
		tools[i] = map[string]any{
			"name": fmt.Sprintf("Tool%02d", i), "description": strings.Repeat("Reads a file.\nUse \"absolute\" paths.\n", 20),
			"input_schema": map[string]any{"type": "object", "properties": properties, "required": []any{"field_0"}},
		}
	}
	code := strings.Repeat("func main() {\n\tif a < b && c > d {\n\t\tfmt.Println(\"hi\")\n\t}\n}\n", 40)
	messages := make([]any, 0, turns*2+1)
	for i := range turns {
		id := fmt.Sprintf("toolu_%04d", i)
		toolResult := map[string]any{"type": "tool_result", "tool_use_id": fmt.Sprintf("toolu_%04d", i-1), "content": code}
		if messageBreakpoints > 1 && i == turns-1 {
			toolResult["cache_control"] = ephemeral
		}
		messages = append(messages,
			map[string]any{"role": "user", "content": []any{toolResult, map[string]any{"type": "text", "text": "continue"}}},
			map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Reading the next file."}, map[string]any{"type": "tool_use", "id": id, "name": "Tool01", "input": map[string]any{"file_path": "/src/main.go", "limit": 200}}}},
		)
	}
	messages[0] = map[string]any{"role": "user", "content": "Fix the build"}
	if documentBytes > 0 {
		source := map[string]any{"type": "base64", "media_type": "application/pdf", "data": strings.Repeat("QUJD", documentBytes/4)}
		messages[0] = map[string]any{"role": "user", "content": []any{map[string]any{"type": "document", "source": source}}}
	}
	lastToolResult := map[string]any{"type": "tool_result", "tool_use_id": fmt.Sprintf("toolu_%04d", turns-1), "content": code}
	if messageBreakpoints > 0 {
		lastToolResult["cache_control"] = ephemeral
	}
	messages = append(messages, map[string]any{"role": "user", "content": []any{lastToolResult}})
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(map[string]any{
		"model": "claude-sonnet-4-5", "max_tokens": 32000, "stream": true, "tools": tools, "messages": messages,
		"system": []any{
			map[string]any{"type": "text", "text": "You are a coding agent.", "cache_control": ephemeral},
			map[string]any{"type": "text", "text": strings.Repeat("Follow the project's rules & conventions.\n", 400), "cache_control": ephemeral},
		},
		"metadata": map[string]any{"user_id": "synthetic"},
	})
	if err != nil {
		tb.Fatal(err)
	}
	return encoded.Bytes()
}

func BenchmarkPrepareAnthropicCodingSession(b *testing.B) {
	for _, size := range []struct {
		name                              string
		turns, breakpoints, documentBytes int
	}{
		{name: "0.1MB/router_adds_breakpoint", turns: 10, breakpoints: 1},
		{name: "0.1MB/client_uses_all_four", turns: 10, breakpoints: 2},
		{name: "0.8MB/router_adds_breakpoint", turns: 220, breakpoints: 1},
		{name: "0.8MB/client_uses_all_four", turns: 220, breakpoints: 2},
		{name: "6MB_document/router_adds_breakpoint", turns: 220, breakpoints: 1, documentBytes: 5_000_000},
	} {
		body := codingSessionBody(b, size.turns, size.breakpoints, size.documentBytes)
		b.Run(size.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				envelope, err := translate.ParseAnthropic(body)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := envelope.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-5", TargetProvider: providers.ProviderAnthropic, Capabilities: router.Lookup("claude-sonnet-4-5")}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
