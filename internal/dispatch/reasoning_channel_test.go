package dispatch_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

type inlineReasoningFixture struct {
	fakeUpstream
	reasoningField string
}

func (f *inlineReasoningFixture) Proxy(_ context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "application/json")
	_, err := io.WriteString(w, `{"choices":[{"message":{"content":"<think>inline</think>answer","`+f.reasoningField+`":"native "}}]}`)
	return err
}

func TestInlineThinkingNormalizationIsScopedToLing(t *testing.T) {
	for _, tc := range []struct {
		model, content, reasoning string
	}{
		{"inclusionai/ling-3.0-flash", "answer", "native inline"},
		{catalog.ModelMiMoV26Pro, "<think>inline</think>answer", "native "},
		{"xiaomi/mimo-v2.5-pro", "<think>inline</think>answer", "native "},
	} {
		t.Run(tc.model, func(t *testing.T) {
			ctx := t.Context()
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", nil)
			require.NoError(t, dispatch.ConvertInlineThinking(&inlineReasoningFixture{reasoningField: "reasoning_content"}).Proxy(ctx, router.Decision{Model: tc.model}, providers.PreparedRequest{}, w, r))
			msg := gjson.GetBytes(w.Body.Bytes(), "choices.0.message")
			assert.Equal(t, tc.content, msg.Get("content").String())
			assert.Equal(t, tc.reasoning, msg.Get("reasoning_content").String())
		})
	}
}

func TestInlineThinkingPreservesProviderReasoningAlias(t *testing.T) {
	ctx := t.Context()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", nil)
	client := dispatch.ConvertInlineThinking(&inlineReasoningFixture{reasoningField: "reasoning"})
	require.NoError(t, client.Proxy(ctx, router.Decision{Model: "inclusionai/ling-3.0-flash"}, providers.PreparedRequest{}, w, r))
	msg := gjson.GetBytes(w.Body.Bytes(), "choices.0.message")
	assert.Equal(t, "answer", msg.Get("content").String())
	assert.Equal(t, "native inline", msg.Get("reasoning_content").String())
}
