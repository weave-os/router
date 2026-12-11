package translate_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/require"
)

const nearWindowModel = "inclusionai/ling-3.2-flash"

func nearWindowPrompt(t *testing.T) []byte {
	t.Helper()
	m, ok := catalog.ByID(nearWindowModel)
	require.True(t, ok)
	filler := strings.Repeat("a", (m.ContextWindow-m.MaxOutputTokens/2)*3)
	return []byte(fmt.Sprintf(`{"model":"auto","messages":[{"role":"user","content":%q}]}`, filler))
}

func requireDefaultFitsWindow(t *testing.T, body, out []byte) {
	t.Helper()
	var parsed map[string]any
	require.NoError(t, json.Unmarshal(out, &parsed))
	limit, ok := parsed["max_tokens"].(float64)
	if !ok {
		limit, ok = parsed["max_completion_tokens"].(float64)
	}
	require.True(t, ok, "outbound body has no output limit")
	m, _ := catalog.ByID(nearWindowModel)
	require.LessOrEqual(t, int(limit)+len(body)/3, m.ContextWindow)
	require.GreaterOrEqual(t, int(limit), 8192)
}

func TestOpenAIDefaultOutputLimitFitsContextWindow(t *testing.T) {
	body := nearWindowPrompt(t)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: nearWindowModel, Capabilities: router.Lookup(nearWindowModel)})
	require.NoError(t, err)
	requireDefaultFitsWindow(t, body, prep.Body)
}

func TestAnthropicToOpenAIDefaultOutputLimitFitsContextWindow(t *testing.T) {
	body := nearWindowPrompt(t)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: nearWindowModel, Capabilities: router.Lookup(nearWindowModel)})
	require.NoError(t, err)
	requireDefaultFitsWindow(t, body, prep.Body)
}

func TestAnthropicToOpenAIReasoningFloorStaysInsideContextWindow(t *testing.T) {
	m, ok := catalog.ByID(nearWindowModel)
	require.True(t, ok)
	filler := strings.Repeat("a", (m.ContextWindow-10_000)*3)
	body := []byte(fmt.Sprintf(`{"model":"auto","messages":[{"role":"user","content":%q}]}`, filler))
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	spec := router.NewSpec(router.CapReasoning)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: nearWindowModel, Capabilities: spec})
	require.NoError(t, err)
	requireDefaultFitsWindow(t, body, prep.Body)
}

func TestAnthropicToOpenAIReasoningFloorKeepsExplicitBudgetInsideContextWindow(t *testing.T) {
	m, ok := catalog.ByID(nearWindowModel)
	require.True(t, ok)
	filler := strings.Repeat("a", (m.ContextWindow-10_000)*3)
	body := []byte(fmt.Sprintf(`{"model":"auto","max_tokens":1000,"messages":[{"role":"user","content":%q}]}`, filler))
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: nearWindowModel, Capabilities: router.NewSpec(router.CapReasoning)})
	require.NoError(t, err)
	requireDefaultFitsWindow(t, body, prep.Body)
}

func TestAnthropicToOpenAIReasoningFloorIgnoresImageBytes(t *testing.T) {
	m, ok := catalog.ByID(nearWindowModel)
	require.True(t, ok)
	image := strings.Repeat("A", m.ContextWindow*3)
	body := []byte(fmt.Sprintf(`{"model":"auto","max_tokens":1000,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":%q}},{"type":"text","text":"describe"}]}]}`, image))
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: nearWindowModel, Capabilities: router.NewSpec(router.CapReasoning)})
	require.NoError(t, err)
	var parsed map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &parsed))
	require.InDelta(t, 16000, parsed["max_completion_tokens"], 1e-9)
}
