package conversation

import (
	"encoding/json"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpiralSignals_GeminiDetectsRepetitionAndErrStreak(t *testing.T) {
	contents := []any{
		map[string]any{"role": "user", "parts": []any{map[string]any{"text": "fix the build"}}},
	}
	for i := range 20 {
		resp := map[string]any{"output": "ok"}
		if i >= 17 {
			resp = map[string]any{"error": "exit status 1"}
		}
		contents = append(contents,
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"name": "bash", "args": map[string]any{"command": "ls /tmp"}}},
			}},
			map[string]any{"role": "user", "parts": []any{
				map[string]any{"functionResponse": map[string]any{"name": "bash", "response": resp}},
			}},
		)
	}
	raw, err := json.Marshal(map[string]any{"model": "gemini-2.5-pro", "contents": contents})
	require.NoError(t, err)
	env, err := translate.ParseGemini(raw)
	require.NoError(t, err)

	signals := ComputeSpiralSignals(env, len(contents))
	assert.Equal(t, 20, signals.ToolCallCount)
	assert.Equal(t, 3, signals.ErrStats.TrailingErrStreak)
	assert.InDelta(t, 1.0, signals.RepeatFrac, 1e-9)

	reasons := SpiralReasons(signals)
	assert.Contains(t, reasons, SpiralReasonErrStreak)
	assert.Contains(t, reasons, spiralReasonRepetition)
}

func TestSpiralSignals_GeminiCLIEditToolsDetectSameFileThrash(t *testing.T) {
	contents := []any{
		map[string]any{"role": "user", "parts": []any{map[string]any{"text": "refactor main.go"}}},
	}
	for i := range 12 {
		toolName := "read_file"
		if i < 3 {
			toolName = "replace"
		} else if i < 6 {
			toolName = "write_file"
		}
		contents = append(contents,
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"name": toolName, "args": map[string]any{"file_path": "/repo/main.go"}}},
			}},
			map[string]any{"role": "user", "parts": []any{
				map[string]any{"functionResponse": map[string]any{"name": toolName, "response": map[string]any{"ok": true}}},
			}},
		)
	}
	raw, err := json.Marshal(map[string]any{"model": "gemini-2.5-pro", "contents": contents})
	require.NoError(t, err)
	env, err := translate.ParseGemini(raw)
	require.NoError(t, err)

	signals := ComputeSpiralSignals(env, len(contents))
	assert.Equal(t, 6, signals.MaxSameFileEdits)
	assert.True(t, signals.EditAttempted)
	assert.Contains(t, SpiralReasons(signals), spiralReasonSameFileThrash)
}
