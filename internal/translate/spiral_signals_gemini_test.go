package translate_test

import (
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolResultErrors_Gemini(t *testing.T) {
	body := []byte(`{"model":"gemini-2.5-pro","contents":[` +
		`{"role":"user","parts":[{"functionResponse":{"name":"bash","response":{"error":null,"output":"ok"}}}]},` +
		`{"role":"function","parts":[{"functionResponse":{"name":"bash","response":{"error":{ },"output":"ok"}}}]},` +
		`{"parts":[{"functionResponse":{"name":"bash","response":{"error":"exit status 1"}}}]},` +
		`{"role":"user","parts":[{"function_response":{"name":"test","response":{"output":"Traceback (most recent call last): boom"}}}]},` +
		`{"role":"user","parts":[{"functionResponse":null},{"functionResponse":{}}]}` +
		`]}`)
	env, err := translate.ParseGemini(body)
	require.NoError(t, err)

	stats := env.ToolResultErrors()
	assert.Equal(t, translate.ToolResultErrorStats{Total: 4, Errored: 2, TrailingErrStreak: 2}, stats)
}

func TestAssistantToolCallOutcomes_GeminiPairsByIDAndNameFIFO(t *testing.T) {
	body := mustMarshalJSON(t, map[string]any{
		"model": "gemini-2.5-pro",
		"contents": []any{
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"id": "c1", "name": "Edit", "args": map[string]any{"file_path": "/a.go"}}},
				map[string]any{"functionCall": map[string]any{"name": "Edit", "args": map[string]any{"file_path": "/b.go"}}},
				map[string]any{"function_call": map[string]any{"name": "replace", "args": map[string]any{"file_path": "/c.go"}}},
				map[string]any{"functionCall": map[string]any{"name": "Bash", "args": map[string]any{"command": "go test"}}},
			}},
			map[string]any{"role": "user", "parts": []any{
				map[string]any{"functionResponse": map[string]any{"id": "unknown-id", "name": "Edit", "response": map[string]any{"error": "stale"}}},
				map[string]any{"functionResponse": map[string]any{"name": "Edit", "response": map[string]any{"ok": true}}},
				map[string]any{"functionResponse": map[string]any{"id": "c1", "name": "Edit", "response": map[string]any{"error": "conflict"}}},
				map[string]any{"functionResponse": map[string]any{"id": "c1", "name": "Edit", "response": map[string]any{"error": "duplicate"}}},
			}},
			map[string]any{"role": "function", "parts": []any{
				map[string]any{"function_response": map[string]any{"name": "replace", "response": map[string]any{"error": "patch failed"}}},
			}},
		},
	})
	env, err := translate.ParseGemini(body)
	require.NoError(t, err)

	outcomes := env.AssistantToolCallOutcomes()
	require.Equal(t, []translate.ToolCallOutcome{
		{Name: "Edit", Resolved: true, Errored: true},
		{Name: "Edit", Resolved: true, Errored: false},
		{Name: "replace", Resolved: true, Errored: true},
		{Name: "Bash", Resolved: false, Errored: false},
	}, outcomes)
}

func TestAssistantToolCallFilePaths_Gemini(t *testing.T) {
	body := mustMarshalJSON(t, map[string]any{
		"model": "gemini-2.5-pro",
		"contents": []any{
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"name": "Edit", "args": map[string]any{"file_path": "/a.go"}}},
				map[string]any{"function_call": map[string]any{"name": "NotebookEdit", "args": map[string]any{"notebook_path": "/nb.ipynb"}}},
				map[string]any{"function_call": map[string]any{"name": "replace", "arguments": `{"file_path":"/legacy.go"}`}},
				map[string]any{"functionCall": map[string]any{"name": "Grep", "args": map[string]any{"pattern": "x"}}},
			}},
		},
	})
	env, err := translate.ParseGemini(body)
	require.NoError(t, err)

	assert.Equal(t, []translate.ToolCallFilePath{
		{Name: "Edit", Path: "/a.go"},
		{Name: "NotebookEdit", Path: "/nb.ipynb"},
		{Name: "replace", Path: "/legacy.go"},
	}, env.AssistantToolCallFilePaths())
}

func TestTrailingAssistantMonologue_Gemini(t *testing.T) {
	body := mustMarshalJSON(t, map[string]any{
		"model": "gemini-2.5-pro",
		"contents": []any{
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"name": "Bash", "args": map[string]any{"command": "ls"}}},
			}},
			map[string]any{"parts": []any{
				map[string]any{"functionResponse": map[string]any{"name": "Bash", "response": map[string]any{"ok": true}}},
			}},
			map[string]any{"role": "model", "parts": []any{map[string]any{"text": "thinking 1"}, map[string]any{"functionCall": nil}}},
			map[string]any{"role": "model", "parts": []any{map[string]any{"text": "thinking 2"}, map[string]any{"functionCall": map[string]any{}}}},
		},
	})
	env, err := translate.ParseGemini(body)
	require.NoError(t, err)

	assert.Equal(t, 2, env.TrailingAssistantMonologue())
}
