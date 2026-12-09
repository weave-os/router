package proxy

import (
	"net/http"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnthropicRejectionRetryFor(t *testing.T) {
	signatureRejection := &providers.UpstreamErrorResponse{
		Status: http.StatusBadRequest,
		Body:   []byte("{\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"message\":\"messages.1.content.0: Invalid `signature` in `thinking` block\"}}"),
	}
	opts := translate.EmitOptions{TargetProvider: providers.ProviderAnthropic, ModelSwitched: true}

	retry, ok := anthropicRejectionRetryFor(signatureRejection, opts)
	require.True(t, ok, "a kept thinking history that Anthropic rejects must re-emit without it")
	assert.True(t, retry.opts.StripThinkingHistory)
	assert.True(t, retry.opts.ModelSwitched)

	_, ok = anthropicRejectionRetryFor(signatureRejection, retry.opts)
	assert.False(t, ok, "a body already stripped of thinking cannot be repaired by stripping again")

	formatRejection := &providers.UpstreamErrorResponse{
		Status: http.StatusBadRequest,
		Body:   []byte(`{"message":"output_config.format: Extra inputs are not permitted"}`),
	}
	retry, ok = anthropicRejectionRetryFor(formatRejection, opts)
	require.True(t, ok)
	assert.True(t, retry.opts.StripOutputConfigFormat)
	assert.False(t, retry.opts.StripThinkingHistory)

	_, ok = anthropicRejectionRetryFor(&providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"message":"max_tokens too large"}`)}, opts)
	assert.False(t, ok)
}
