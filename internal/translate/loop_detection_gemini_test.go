package translate_test

import (
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAssistantToolCallSignatures_Gemini(t *testing.T) {
	body := []byte(`{"model":"gemini-2.5-pro","contents":[` +
		`{"role":"user","parts":[{"text":"do stuff"}]},` +
		`{"role":"model","parts":[{"functionCall":{"name":"ls","args":{"path":"/tmp","all":true}}}]},` +
		`{"role":"user","parts":[{"functionResponse":{"name":"ls","response":{"output":"a"}}}]},` +
		`{"role":"model","parts":[` +
		`{"function_call":{"name":"ls","args":{"all":true,"path":"/tmp"}}},` +
		`{"function_call":{"name":"ls","arguments":"{\"all\":true,\"path\":\"/tmp\"}"}},` +
		`{"text":"ignore me"},` +
		`{"functionCall":{"name":"read","args":{"path":"/etc/hosts"}}}` +
		`]}` +
		`]}`)
	env, err := translate.ParseGemini(body)
	require.NoError(t, err)

	sigs := env.AssistantToolCallSignatures()
	require.Len(t, sigs, 4)
	assert.Equal(t, "ls", sigs[0].Name)
	assert.Equal(t, "ls", sigs[1].Name)
	assert.Equal(t, "ls", sigs[2].Name)
	assert.Equal(t, "read", sigs[3].Name)
	assert.Equal(t, sigs[0].InputHash, sigs[1].InputHash, "identical args with different wire key order must produce identical hash")
	assert.Equal(t, sigs[0].InputHash, sigs[2].InputHash, "legacy function_call.arguments JSON string must hash identically")
	assert.NotEqual(t, sigs[2].InputHash, sigs[3].InputHash, "different tool args must produce different hash")

	preview := env.AssistantToolCallArgsPreview(2, 200)
	require.Len(t, preview, 2)
	assert.Contains(t, preview[0], "ls:")
	assert.Contains(t, preview[1], "read:")
}

func TestAssistantToolCallSignatures_GeminiSkipsEmptyNameAndArgs(t *testing.T) {
	body := mustMarshalJSON(t, map[string]any{
		"model": "gemini-2.5-pro",
		"contents": []any{
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"name": "Read", "args": map[string]any{"file_path": "/a"}}},
				map[string]any{"functionCall": map[string]any{"args": map[string]any{"file_path": "/b"}}},
				map[string]any{"functionCall": map[string]any{"name": "", "args": map[string]any{"file_path": "/c"}}},
				map[string]any{"functionCall": map[string]any{"name": "Read", "args": map[string]any{}}},
				map[string]any{"functionCall": map[string]any{"name": "Bash", "args": map[string]any{"command": "ls"}}},
			}},
		},
	})
	env, err := translate.ParseGemini(body)
	require.NoError(t, err)

	sigs := env.AssistantToolCallSignatures()
	require.Len(t, sigs, 2)
	assert.Equal(t, "Read", sigs[0].Name)
	assert.Equal(t, "Bash", sigs[1].Name)
}

func TestAssistantToolCallSignatures_GeminiUserTextResetsAndInjectedDoesNot(t *testing.T) {
	t.Run("explicit_and_roleless_user_text_resets_window", func(t *testing.T) {
		body := mustMarshalJSON(t, map[string]any{
			"model": "gemini-2.5-pro",
			"contents": []any{
				map[string]any{"role": "user", "parts": []any{map[string]any{"text": "start"}}},
				map[string]any{"role": "model", "parts": []any{
					map[string]any{"functionCall": map[string]any{"name": "ls", "args": map[string]any{"path": "/tmp"}}},
				}},
				map[string]any{"parts": []any{
					map[string]any{"functionResponse": map[string]any{"name": "ls", "response": map[string]any{"ok": true}}},
					map[string]any{"text": "now check hosts"},
				}},
				map[string]any{"role": "model", "parts": []any{
					map[string]any{"functionCall": map[string]any{"name": "read", "args": map[string]any{"path": "/etc/hosts"}}},
				}},
			},
		})
		env, err := translate.ParseGemini(body)
		require.NoError(t, err)

		sigs := env.AssistantToolCallSignatures()
		require.Len(t, sigs, 1)
		assert.Equal(t, "read", sigs[0].Name)
	})

	t.Run("null_functionResponse_field_does_not_mask_user_text_reset", func(t *testing.T) {
		body := mustMarshalJSON(t, map[string]any{
			"model": "gemini-2.5-pro",
			"contents": []any{
				map[string]any{"role": "model", "parts": []any{
					map[string]any{"functionCall": map[string]any{"name": "ls", "args": map[string]any{"path": "/tmp"}}},
				}},
				map[string]any{"role": "user", "parts": []any{
					map[string]any{"functionResponse": nil, "text": "switch task"},
				}},
				map[string]any{"role": "model", "parts": []any{
					map[string]any{"functionCall": map[string]any{"name": "read", "args": map[string]any{"path": "/etc/hosts"}}},
				}},
			},
		})
		env, err := translate.ParseGemini(body)
		require.NoError(t, err)

		sigs := env.AssistantToolCallSignatures()
		require.Len(t, sigs, 1)
		assert.Equal(t, "read", sigs[0].Name)
	})

	t.Run("injected_reminder_alongside_functionResponse_does_not_reset", func(t *testing.T) {
		contents := []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "start"}}},
		}
		for range 5 {
			contents = append(contents,
				map[string]any{"role": "model", "parts": []any{
					map[string]any{"functionCall": map[string]any{"name": "bash", "args": map[string]any{"command": "ls /tmp"}}},
				}},
				map[string]any{"role": "user", "parts": []any{
					map[string]any{"functionResponse": map[string]any{"name": "bash", "response": map[string]any{"result": "ok"}}},
					map[string]any{"text": "<system-reminder>stay on task</system-reminder>"},
				}},
			)
		}
		body := mustMarshalJSON(t, map[string]any{"model": "gemini-2.5-pro", "contents": contents})
		env, err := translate.ParseGemini(body)
		require.NoError(t, err)

		sigs := env.AssistantToolCallSignatures()
		require.Len(t, sigs, 5)
	})
}
