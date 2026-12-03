package proxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

const goldenPickedModelNotice = "not routing: " + goldenAnthropicModel + " was picked"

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

const goldenPickedModelUser = "00000000-0000-4000-8000-0000000005e1"

func goldenPickedModelUserCtx(user string) func(context.Context) context.Context {
	return func(ctx context.Context) context.Context {
		return context.WithValue(goldenPickedModelCtx(ctx), auth.UserIDContextKey{}, user)
	}
}

func goldenPickedModelSession(suffix string) map[string]string {
	return map[string]string{"Session-Id": "00000000-0000-4000-8000-0000000" + suffix}
}

// TestGoldenPickedModelNoticeOncePerUser pins that a user who was told their
// picked model isn't routed is not told again when the client drops the notice
// from history (a compaction) or opens a new session, while a different picked
// model, a different user, or a month later shows it again.
func TestGoldenPickedModelNoticeOncePerUser(t *testing.T) {
	compacted := `{"role":"user","content":"This session is being continued from a previous conversation. Summary: the parser was half fixed."},{"role":"assistant","content":[{"type":"text","text":"Continuing with the parser."}]},`
	siblingBody := strings.Replace(goldenPickedModelBody("", true), `"model":"`+goldenAnthropicModel+`"`, `"model":"`+goldenSiblingModel+`"`, 1)
	steps := []struct {
		name  string
		req   goldenRequest
		shown bool
	}{
		{name: "first_session_shows_notice", shown: true,
			req: goldenRequest{body: goldenPickedModelBody("", true), headers: goldenPickedModelSession("a01"), decorateContext: goldenPickedModelUserCtx(goldenPickedModelUser)}},
		{name: "after_compaction_silent",
			req: goldenRequest{body: goldenPickedModelBody(compacted, true), headers: goldenPickedModelSession("a01"), decorateContext: goldenPickedModelUserCtx(goldenPickedModelUser)}},
		{name: "new_session_silent",
			req: goldenRequest{body: goldenPickedModelBody("", true), headers: goldenPickedModelSession("a02"), decorateContext: goldenPickedModelUserCtx(goldenPickedModelUser)}},
		{name: "other_user_shows_notice", shown: true,
			req: goldenRequest{body: goldenPickedModelBody("", true), headers: goldenPickedModelSession("a03"), decorateContext: goldenPickedModelUserCtx("00000000-0000-4000-8000-0000000005e2")}},
		{name: "different_picked_model_shows_notice", shown: true,
			req: goldenRequest{body: siblingBody, headers: goldenPickedModelSession("a04"), decorateContext: goldenPickedModelUserCtx(goldenPickedModelUser)}},
		{name: "same_model_after_a_month_shows_notice", shown: true,
			req: goldenRequest{body: siblingBody, headers: goldenPickedModelSession("a05"), decorateContext: goldenPickedModelUserCtx(goldenPickedModelUser), advance: 31 * 24 * time.Hour}},
	}
	sc := goldenScenario{name: ingressAnthropic + "_picked_model_notice_once_per_user", ingress: ingressAnthropic,
		decisions: []router.Decision{goldenAnthropicDecision},
		upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {anthropicOK(true, "found it")}}}
	h := newGoldenHarness(t, sc)
	for _, step := range steps {
		trace, err := json.Marshal(h.serve(t, sc.ingress, step.req))
		require.NoError(t, err)
		require.Contains(t, string(trace), "found it", step.name)
		if step.shown {
			require.Contains(t, string(trace), "not routing", step.name)
			continue
		}
		require.NotContains(t, string(trace), "not routing", step.name)
	}
}

// TestGoldenPickedModelNoticeNotRecordedWhenAttemptFails pins that a notice
// buffered for an attempt that fails before any output reached the client is
// not recorded as shown, so the user's next turn still gets it.
func TestGoldenPickedModelNoticeNotRecordedWhenAttemptFails(t *testing.T) {
	sc := goldenScenario{name: ingressAnthropic + "_picked_model_notice_failed_attempt", ingress: ingressAnthropic,
		decisions: []router.Decision{goldenAnthropicDecision},
		upstreams: map[string][]goldenStep{providers.ProviderAnthropic: {
			goldenUpstreamError(http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"synthetic rejection"}}`),
			anthropicOK(true, "found it"),
		}}}
	h := newGoldenHarness(t, sc)
	failed, err := json.Marshal(h.serve(t, sc.ingress, goldenRequest{body: goldenPickedModelBody("", true), headers: goldenPickedModelSession("b01"), decorateContext: goldenPickedModelUserCtx(goldenPickedModelUser)}))
	require.NoError(t, err)
	require.NotContains(t, string(failed), "found it")

	retried, err := json.Marshal(h.serve(t, sc.ingress, goldenRequest{body: goldenPickedModelBody("", true), headers: goldenPickedModelSession("b01"), decorateContext: goldenPickedModelUserCtx(goldenPickedModelUser)}))
	require.NoError(t, err)
	require.Contains(t, string(retried), "found it")
	require.Contains(t, string(retried), "not routing", "the notice never reached the client, so it is shown on the next turn")
}
