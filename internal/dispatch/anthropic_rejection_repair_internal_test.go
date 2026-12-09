package dispatch

import (
	"net/http"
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
