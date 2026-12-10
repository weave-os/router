package translate_test

import (
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAssistantToolCallSignatures_Gemini(t *testing.T) {
	body := mustMarshalJSON(t, map[string]any{
		"model": "gemini-2.5-pro",
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "do stuff"}}},
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"name": "ls", "args": map[string]any{"path": "/tmp", "all": true}}},
			}},
			map[string]any{"role": "user", "parts": []any{
				map[string]any{"functionResponse": map[string]any{"name": "ls", "response": map[string]any{"output": "a"}}},
			}},
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"function_call": map[string]any{"name": "ls", "args": map[string]any{"all": true, "path": "/tmp"}}},
				map[string]any{"text": "ignore me"},
				map[string]any{"functionCall": map[string]any{"name": "read", "args": map[string]any{"path": "/etc/hosts"}}},
			}},
		},
	})
	env, err := translate.ParseGemini(body)
	require.NoError(t, err)

	sigs := env.AssistantToolCallSignatures()
	require.Len(t, sigs, 3)
	assert.Equal(t, "ls", sigs[0].Name)
	assert.Equal(t, "ls", sigs[1].Name)
	assert.Equal(t, "read", sigs[2].Name)
	assert.Equal(t, sigs[0].InputHash, sigs[1].InputHash, "identical args with different key order must produce identical hash")
	assert.NotEqual(t, sigs[1].InputHash, sigs[2].InputHash, "different tool args must produce different hash")

	preview := env.AssistantToolCallArgsPreview(1, 200)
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
