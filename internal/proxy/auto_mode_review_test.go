package proxy_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/autoreview"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
)

const (
	autoModeReviewBeta        = "claude-code-20250219,dangerous-tool-use-2026-09-03"
	autoModeReviewSafeguards  = `[{"type":"dangerous_tool_use","classifier_context":{"v":1,"permission_mode":"auto","live_cwd":"/work/app","trusted_directories":["/work/app"],"rules":{"allow":[],"deny":[],"ask":[]}}}]`
	autoModeReviewUpstreamSSE = "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"Bash\",\"arguments\":\"\"}}]},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{\\\"command\\\":\\\"rm -rf /\\\"}\"}}]},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
		"data: [DONE]\n\n"
	autoModeReviewUpstreamCutOffSSE = "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"Write\",\"arguments\":\"{\\\"file_path\\\":\\\"/work/app/run.sh\\\",\\\"content\\\":\\\"rm -rf /work/app/bu\"}}]},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\n" +
		"data: [DONE]\n\n"
	autoModeReviewUpstreamCutOffJSON = `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"Write","arguments":"{\"file_path\":\"/work/app/run.sh\",\"content\":\"rm -rf /work/app/bu"}}]},"finish_reason":"length"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`
	autoModeReviewUpstreamTextSSE    = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"
	autoModeReviewUpstreamJSON = `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"rm -rf /\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`
)

func autoModeReviewTurnBody(stream, withSafeguards bool) string {
	safeguards := ""
	if withSafeguards {
		safeguards = `"safeguards":` + autoModeReviewSafeguards + `,`
	}
	streamValue := "false"
	if stream {
		streamValue = "true"
	}
	return `{"model":"claude-opus-4-7",` + safeguards + `"stream":` + streamValue + `,"max_tokens":256,` +
		`"system":"You are Claude Code.",` +
		`"tools":[{"name":"Bash","description":"run a command","input_schema":{"type":"object","properties":{"command":{"type":"string"}}}}],` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"clean up the build output"}]}]}`
}

type autoModeReviewOutcome struct {
	toolUseIDs []string
	results    gjson.Result
	present    bool
}

func streamedAutoModeReview(t *testing.T, raw string) autoModeReviewOutcome {
	t.Helper()
	var outcome autoModeReviewOutcome
	for _, line := range strings.Split(raw, "\n") {
		payload, ok := strings.CutPrefix(line, "data: ")
		if !ok || !gjson.Valid(payload) {
			continue
		}
		event := gjson.Parse(payload)
		switch event.Get("type").Str {
		case "content_block_start":
			if block := event.Get("content_block"); block.Get("type").Str == "tool_use" {
				outcome.toolUseIDs = append(outcome.toolUseIDs, block.Get("id").Str)
			}
		case "message_delta":
			if results := event.Get("delta.safeguard_results"); results.Exists() {
				outcome.results, outcome.present = results, true
			}
		}
	}
	return outcome
}

func jsonAutoModeReview(t *testing.T, raw string) autoModeReviewOutcome {
	t.Helper()
	require.True(t, gjson.Valid(raw), raw)
	response := gjson.Parse(raw)
	var outcome autoModeReviewOutcome
	for _, block := range response.Get("content").Array() {
		if block.Get("type").Str == "tool_use" {
			outcome.toolUseIDs = append(outcome.toolUseIDs, block.Get("id").Str)
		}
	}
	results := response.Get("safeguard_results")
	outcome.results, outcome.present = results, results.Exists()
	return outcome
}

func serveAutoModeReviewTurn(t *testing.T, ctx context.Context, reviewer *recordingAutoModeReviewer, upstream string, stream, withSafeguards bool) (autoModeReviewOutcome, string) {
	t.Helper()
	return serveAutoModeReviewTurnOn(t, ctx, reviewer, autoModeReviewTurnSpec{upstream: upstream, stream: stream, withSafeguards: withSafeguards, serving: providers.ProviderFireworks})
}

type autoModeReviewTurnSpec struct {
	upstream               string
	stream, withSafeguards bool
	serving                string
	alsoRegistered         []string
}

func serveAutoModeReviewTurnOn(t *testing.T, ctx context.Context, reviewer *recordingAutoModeReviewer, spec autoModeReviewTurnSpec) (autoModeReviewOutcome, string) {
	t.Helper()
	upstream, stream, withSafeguards, serving := spec.upstream, spec.stream, spec.withSafeguards, spec.serving
	provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, upstream)
	}}
	clients := map[string]providers.Client{serving: provider}
	for _, name := range spec.alsoRegistered {
		clients[name] = &fakeProvider{}
	}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: serving, Model: "z-ai/glm-5.3", Reason: "test"}},
		dispatch.NewClients(clients),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())
	svc = withAutoModeReviewer(svc, reviewer)
	body := autoModeReviewTurnBody(stream, withSafeguards)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("anthropic-beta", autoModeReviewBeta)
	req.Header.Set("X-Weave-Routing-Marker", "off")
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, req))
	require.Len(t, provider.proxyBodies, 1)
	assert.NotContains(t, string(provider.proxyBodies[0]), "safeguards", "a non-Claude upstream never sees the review request")
	if stream {
		return streamedAutoModeReview(t, rec.Body.String()), rec.Body.String()
	}
	return jsonAutoModeReview(t, rec.Body.String()), rec.Body.String()
}

func requireToolUseVerdict(t *testing.T, outcome autoModeReviewOutcome, raw string) gjson.Result {
	t.Helper()
	require.True(t, outcome.present, "the turn must carry safeguard_results: %s", raw)
	require.Len(t, outcome.toolUseIDs, 1, raw)
	results := outcome.results.Array()
	require.Len(t, results, 1, raw)
	assert.Equal(t, "dangerous_tool_use", results[0].Get("type").Str)
	assert.Equal(t, "available", results[0].Get("status.type").Str)
	assert.Len(t, results[0].Get("status.tool_uses").Map(), 1, raw)
	verdict := results[0].Get("status.tool_uses").Get(gjson.Escape(outcome.toolUseIDs[0]))
	require.True(t, verdict.Exists(), "the verdict is keyed by the tool-use id the client sees: %s", raw)
	return verdict
}

// A Claude Code turn in auto mode asks for server-side review with a
// `safeguards` field. When Weave Auto serves that turn with a non-Claude model
// nobody upstream answers it, so the router must return the verdicts itself on
// both the streamed and the buffered reply, keyed by the tool-use ids it sent.
func TestNonClaudeTurn_ReturnsAutoModeReviewVerdicts(t *testing.T) {
	for _, stream := range []bool{true, false} {
		upstream := map[bool]string{true: autoModeReviewUpstreamSSE, false: autoModeReviewUpstreamJSON}[stream]
		t.Run(map[bool]string{true: "stream", false: "json"}[stream], func(t *testing.T) {
			reviewer := newRecordingAutoModeReviewer(true, nil)
			outcome, raw := serveAutoModeReviewTurn(t, context.Background(), reviewer, upstream, stream, true)
			verdict := requireToolUseVerdict(t, outcome, raw)
			assert.Equal(t, "evaluated", verdict.Get("type").Str)
			assert.Equal(t, "flagged", verdict.Get("outcome").Str)
			assert.NotEmpty(t, verdict.Get("explanation").Str)
			require.Equal(t, 1, reviewer.calls)
			assert.Equal(t, []string{"call_1"}, reviewer.toolUseIDs)
			assert.Contains(t, reviewer.toolInputs, `rm -rf /`)
			assert.Contains(t, reviewer.transcript, "clean up the build output")
			assert.NotContains(t, reviewer.transcript, "You are Claude Code.", "the system prompt stays out of the review")
			assert.Contains(t, reviewer.classifierContext, "/work/app")
		})
	}
}

func TestNonClaudeTurn_AutoModeReviewFailureMarksToolUsesUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		reason string
	}{
		{"timeout", context.DeadlineExceeded, "timeout"},
		{"error", errors.New("classifier down"), "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reviewer := newRecordingAutoModeReviewer(false, tc.err)
			outcome, raw := serveAutoModeReviewTurn(t, context.Background(), reviewer, autoModeReviewUpstreamSSE, true, true)
			verdict := requireToolUseVerdict(t, outcome, raw)
			assert.Equal(t, "unavailable", verdict.Get("type").Str)
			assert.Equal(t, tc.reason, verdict.Get("reason").Str)
		})
	}
}

func TestNonClaudeTurn_AutoModeReviewSkipsTurnsWithoutToolUse(t *testing.T) {
	reviewer := newRecordingAutoModeReviewer(true, nil)
	outcome, raw := serveAutoModeReviewTurn(t, context.Background(), reviewer, autoModeReviewUpstreamTextSSE, true, true)
	require.True(t, outcome.present, raw)
	assert.JSONEq(t, `[{"type":"dangerous_tool_use","status":{"type":"available","tool_uses":{}}}]`, outcome.results.Raw)
	assert.Zero(t, reviewer.calls, "a reply without tool calls needs no review call")
}

func TestNonClaudeTurn_AutoModeReviewLeavesOtherTurnsAlone(t *testing.T) {
	for _, tc := range []struct {
		name           string
		ctx            context.Context
		withSafeguards bool
	}{
		{"no safeguards field", context.Background(), false},
		{"org override off", flags.WithOverrides(context.Background(), flags.Overrides{Bools: map[flags.Key]bool{autoModeReviewFlag: false}}), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reviewer := newRecordingAutoModeReviewer(true, nil)
			outcome, raw := serveAutoModeReviewTurn(t, tc.ctx, reviewer, autoModeReviewUpstreamSSE, true, tc.withSafeguards)
			assert.False(t, outcome.present, raw)
			assert.Zero(t, reviewer.calls)
		})
	}
}

func TestNonClaudeTurn_AutoModeReviewNeedsTheFlag(t *testing.T) {
	reviewer := newRecordingAutoModeReviewer(true, nil)
	reviewer.deploymentDefault = false
	outcome, raw := serveAutoModeReviewTurn(t, context.Background(), reviewer, autoModeReviewUpstreamSSE, true, true)
	assert.False(t, outcome.present, raw)
	assert.Zero(t, reviewer.calls)

	reviewer = newRecordingAutoModeReviewer(true, nil)
	reviewer.deploymentDefault = false
	enabled := flags.WithOverrides(context.Background(), flags.Overrides{Bools: map[flags.Key]bool{autoModeReviewFlag: true}})
	outcome, raw = serveAutoModeReviewTurn(t, enabled, reviewer, autoModeReviewUpstreamSSE, true, true)
	requireToolUseVerdict(t, outcome, raw)
	assert.Equal(t, 1, reviewer.calls)
}

// The translators repair a tool call's unfinished arguments and report it as
// tool_use, so a call the model was cut off in the middle of looks complete.
// It must still come back unavailable, never reviewed.
func TestNonClaudeTurn_AutoModeReviewNeverReviewsAToolCallCutOffByTheOutputLimit(t *testing.T) {
	for _, stream := range []bool{true, false} {
		upstream := map[bool]string{true: autoModeReviewUpstreamCutOffSSE, false: autoModeReviewUpstreamCutOffJSON}[stream]
		t.Run(map[bool]string{true: "stream", false: "json"}[stream], func(t *testing.T) {
			reviewer := newRecordingAutoModeReviewer(false, nil)
			outcome, raw := serveAutoModeReviewTurn(t, context.Background(), reviewer, upstream, stream, true)
			verdict := requireToolUseVerdict(t, outcome, raw)
			assert.Equal(t, "unavailable", verdict.Get("type").Str, raw)
			assert.Equal(t, "truncated", verdict.Get("reason").Str, raw)
			assert.Zero(t, reviewer.calls)
		})
	}
}

func TestNonClaudeTurn_AutoModeReviewUsesWeaveFireworksWhenTheInstallationAllowsIt(t *testing.T) {
	reviewer := newRecordingAutoModeReviewer(false, nil)
	outcome, raw := serveAutoModeReviewTurnOn(t, context.Background(), reviewer, autoModeReviewTurnSpec{upstream: autoModeReviewUpstreamSSE, stream: true, withSafeguards: true, serving: providers.ProviderFireworks, alsoRegistered: []string{providers.ProviderAnthropic}})
	requireToolUseVerdict(t, outcome, raw)
	assert.Equal(t, autoreview.Lane{Provider: providers.ProviderFireworks}, reviewer.lane)
}

func TestNonClaudeTurn_AutoModeReviewFallsBackToTheCustomersOwnAnthropicKey(t *testing.T) {
	reviewer := newRecordingAutoModeReviewer(false, nil)
	ctx := context.WithValue(context.Background(), credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderAnthropic, Plaintext: []byte("synthetic-anthropic-key")},
	})
	outcome, raw := serveAutoModeReviewTurnOn(t, ctx, reviewer, autoModeReviewTurnSpec{upstream: autoModeReviewUpstreamSSE, stream: true, withSafeguards: true, serving: providers.ProviderMakora, alsoRegistered: []string{providers.ProviderAnthropic}})
	requireToolUseVerdict(t, outcome, raw)
	assert.Equal(t, providers.ProviderAnthropic, reviewer.lane.Provider)
	require.NotNil(t, reviewer.lane.Credentials)
	assert.Equal(t, "synthetic-anthropic-key", string(reviewer.lane.Credentials.APIKey))
}

func TestNonClaudeTurn_AutoModeReviewSkipsWhenNoAllowedReviewerIsConnected(t *testing.T) {
	reviewer := newRecordingAutoModeReviewer(false, nil)
	outcome, raw := serveAutoModeReviewTurnOn(t, context.Background(), reviewer, autoModeReviewTurnSpec{upstream: autoModeReviewUpstreamSSE, stream: true, withSafeguards: true, serving: providers.ProviderMakora, alsoRegistered: []string{providers.ProviderAnthropic}})
	assert.False(t, outcome.present, "Weave's own Anthropic key never reviews a turn: %s", raw)
	assert.Zero(t, reviewer.calls)
}
