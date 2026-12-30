package proxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

const goldenPickedModelNotice = "not routing: " + goldenAnthropicModel + " was picked"

func TestGoldenPickedModelPastContextEstimate(t *testing.T) {
	// Repetitive text exceeds the byte estimate for Haiku while a wider model fits.
	body := strings.Replace(goldenPickedModelBody("", true), "Fix the synthetic parser", strings.Repeat("x", 900_000), 1)
	for _, tc := range []struct {
		name string
		step goldenStep
		want string
	}{
		{"accepted", anthropicOK(true, "found it"), "found it"},
		{"overflow", goldenUpstreamError(http.StatusBadRequest, goldenOverflowBody), "prompt is too long"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := goldenScenario{name: tc.name, ingress: ingressAnthropic, decisions: []router.Decision{goldenRescueDecision},
				upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {tc.step}}}
			h := newGoldenHarness(t, sc)
			h.svc = h.svc.WithAvailableModels(map[string]struct{}{goldenAnthropicModel: {}, goldenSiblingModel: {}})
			trace := h.serve(t, sc.ingress, goldenRequest{body: body, decorateContext: goldenPickedModelCtx})
			require.Len(t, trace.Attempts, 1)
			require.Equal(t, goldenAnthropicModel, trace.Attempts[0].Model)
			response, err := json.Marshal([]any{trace.Response, trace.DispatchError})
			require.NoError(t, err)
			require.Contains(t, string(response), tc.want)
		})
	}
}

func goldenPickedModelBody(history string, tools bool) string {
	toolsField := ""
	if tools {
		toolsField = `"tools":[{"name":"read_file","description":"Read a file","input_schema":{"type":"object","properties":{}}}],`
	}
	return fmt.Sprintf(`{"model":"%s","max_tokens":4096,"stream":true,%s"messages":[%s{"role":"user","content":"Fix the synthetic parser"}]}`,
		goldenAnthropicModel, toolsField, history)
}

func goldenPickedModelCtx(ctx context.Context) context.Context {
	return auth.WithClientModelPassthrough(goldenClaudeCodeCtx(ctx))
}

func goldenPickedModelExperimentCtx(ctx context.Context) context.Context {
	return context.WithValue(goldenPickedModelCtx(ctx), auth.BlindExperimentContextKey{},
		auth.BlindExperimentState{Active: true, Enabled: true, Arm: auth.BlindExperimentArmPassthrough})
}

// TestGoldenPickedModelNotice pins that a conversation served as-is because
// the client picked a concrete model is told once that it isn't routed, while
// experiment arms and background calls stay silent.
func TestGoldenPickedModelNotice(t *testing.T) {
	echoed := `{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"text","text":"\u2063\u2060\u2063\u2060✦ **Weave Router** · ` + goldenPickedModelNotice +
		`, so it's served as-is. Pick Weave Auto in ` + "`/model`" + ` to turn routing back on.\n\nhello"}]},`
	for _, tc := range []struct {
		name  string
		body  string
		ctx   func(context.Context) context.Context
		shown bool
	}{
		{name: "first_turn_shows_notice", body: goldenPickedModelBody("", true), ctx: goldenPickedModelCtx, shown: true},
		{name: "echoed_notice_not_repeated", body: goldenPickedModelBody(echoed, true), ctx: goldenPickedModelCtx},
		{name: "experiment_passthrough_arm_silent", body: goldenPickedModelBody("", true), ctx: goldenPickedModelExperimentCtx},
		{name: "toolless_background_call_silent", body: goldenPickedModelBody("", false), ctx: goldenPickedModelCtx},
		{name: "structured_output_reply_silent", body: strings.Replace(goldenPickedModelBody("", true), `"stream":true,`, `"stream":true,"output_config":{"format":{"type":"json_schema","schema":{"type":"object"}}},`, 1), ctx: goldenPickedModelCtx},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := goldenScenario{name: ingressAnthropic + "_" + tc.name, ingress: ingressAnthropic, decisions: []router.Decision{goldenAnthropicDecision},
				upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {anthropicOK(true, "found it")}},
				requests:  []goldenRequest{{body: tc.body, decorateContext: tc.ctx}}}
			h := newGoldenHarness(t, sc)
			trace, err := json.Marshal(h.serve(t, sc.ingress, sc.requests[0]))
			require.NoError(t, err)
			require.Contains(t, string(trace), "found it")
			if tc.shown {
				require.Contains(t, string(trace), goldenPickedModelNotice)
				require.Contains(t, string(trace), "Pick Weave Auto")
				return
			}
			require.NotContains(t, string(trace), "not routing")
		})
	}
}
