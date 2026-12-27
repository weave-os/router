package dispatch

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepairAnthropicRejection(t *testing.T) {
	signatureRejection := &providers.UpstreamErrorResponse{
		Status: http.StatusBadRequest,
		Body:   []byte("{\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"message\":\"messages.1.content.0: Invalid `signature` in `thinking` block\"}}"),
	}
	opts := translate.EmitOptions{TargetModel: "claude-opus-4-7", TargetProvider: providers.ProviderAnthropic, ModelSwitched: true}

	repaired, _, ok := repairAnthropicRejection(signatureRejection, opts)
	require.True(t, ok, "a kept thinking history that Anthropic rejects must re-emit without it")
	assert.True(t, repaired.StripThinkingHistory)
	assert.True(t, repaired.ModelSwitched)

	_, _, ok = repairAnthropicRejection(signatureRejection, repaired)
	assert.False(t, ok, "a body already stripped of thinking cannot be repaired by stripping again")

	gatewayOpts := translate.EmitOptions{TargetModel: "claude-opus-4-7", TargetProvider: providers.ProviderAnthropicGateway, ModelSwitched: true}
	_, _, ok = repairAnthropicRejection(signatureRejection, gatewayOpts)
	assert.False(t, ok, "a switch onto a platform-bound binding already stripped thinking, so a re-send cannot change the outcome")

	formatRejection := &providers.UpstreamErrorResponse{
		Status: http.StatusBadRequest,
		Body:   []byte(`{"message":"output_config.format: Extra inputs are not permitted"}`),
	}
	repaired, _, ok = repairAnthropicRejection(formatRejection, opts)
	require.True(t, ok)
	assert.True(t, repaired.StripOutputConfigFormat)
	assert.False(t, repaired.StripThinkingHistory)

	_, _, ok = repairAnthropicRejection(&providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"message":"max_tokens too large"}`)}, opts)
	assert.False(t, ok)
}

func TestAnthropicRejectionRepair_RetryResendsOnceWithoutThinking(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-opus-4-7","max_tokens":1024,"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"thinking","thinking":"thought","signature":"sig-from-other-claude-model"},{"type":"text","text":"reply"}]},{"role":"user","content":"next"}]}`))
	require.NoError(t, err)
	signatureRejection := &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte("Invalid `signature` in `thinking` block")}
	opts := translate.EmitOptions{TargetModel: "claude-opus-4-7", TargetProvider: providers.ProviderAnthropic, ModelSwitched: true}
	newRepair := func(buffer *PreludeBuffer) AnthropicRejectionRepair {
		return AnthropicRejectionRepair{Log: slog.New(slog.DiscardHandler), Buffer: buffer, Env: env, Headers: http.Header{}}
	}

	var sent [][]byte
	send := func(prep providers.PreparedRequest) error {
		sent = append(sent, prep.Body)
		return nil
	}
	require.NoError(t, newRepair(NewPreludeBuffer(httptest.NewRecorder())).Retry(signatureRejection, opts, send))
	require.Len(t, sent, 1)
	assert.NotContains(t, string(sent[0]), "sig-from-other-claude-model")
	assert.Contains(t, string(sent[0]), "reply")

	sent = nil
	committed := NewPreludeBuffer(httptest.NewRecorder())
	committed.Seal()
	_, err = committed.Write([]byte(`{}`))
	require.NoError(t, err)
	require.True(t, committed.Committed())
	require.ErrorIs(t, newRepair(committed).Retry(signatureRejection, opts, send), signatureRejection)
	unrelated := errors.New("connection reset")
	require.ErrorIs(t, newRepair(nil).Retry(unrelated, opts, send), unrelated)
	assert.Empty(t, sent, "a committed stream or an unrelated error must not re-send")
}
