package proxy_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
)

const (
	routeDecisionChatBody      = `{"model":"weave-auto","reasoning_effort":"high","messages":[{"role":"system","content":"be brief"},{"role":"user","content":"refactor the parser"}]}`
	routeDecisionResponsesBody = `{"model":"weave-auto","reasoning":{"effort":"high"},"instructions":"be brief","input":[{"role":"user","content":[{"type":"input_text","text":"refactor the parser"}]}]}`
)

func TestRouteOpenAIRequest_CompactRoutesEachInputAmongTheRoster(t *testing.T) {
	for _, tc := range []struct {
		endpoint router.TranslationEndpoint
		body     string
	}{
		{router.EndpointOpenAIChat, routeDecisionChatBody},
		{router.EndpointOpenAIResponses, routeDecisionResponsesBody},
		{router.EndpointOpenAIResponses, `{"model":"weave-auto","input":"refactor the parser"}`},
	} {
		endpoint, body := tc.endpoint, tc.body
		fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
		svc := newOpenModelRouteDecisionSvc(fr, newFakePinStore())
		ctx, headers := routeDecisionRosterCtx(openModelFlash + "," + openModelKimi)

		decision, err := proxy.NewOpenAIRouteDecider(svc).RouteOpenAIRequest(ctx, endpoint, []byte(body), headers)

		require.NoError(t, err, body)
		assert.Equal(t, openModelFlash, decision.Model, body)
		assert.Equal(t, []string{openModelFlash, openModelKimi}, decision.DecisionModels, body)
		require.NotNil(t, fr.capturedReq, body)
		assert.True(t, fr.capturedReq.DecisionOnly, body)
		assert.Equal(t, "weave-auto", fr.capturedReq.RequestedModel, body)
		assert.Contains(t, fr.capturedReq.PromptText, "refactor the parser", body)
		assert.Equal(t, map[string]struct{}{openModelFlash: {}, openModelKimi: {}}, fr.capturedReq.Candidates.AllowedModels, body)
	}
}

func TestRouteOpenAIRequest_CompactReturnsTheRequestedReasoningEffort(t *testing.T) {
	for endpoint, body := range map[router.TranslationEndpoint]string{
		router.EndpointOpenAIChat:      routeDecisionChatBody,
		router.EndpointOpenAIResponses: routeDecisionResponsesBody,
	} {
		svc := newPinSvc(&fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-opus-5-5", Reason: "cluster:v0.2"}}, newFakePinStore())
		ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

		decision, err := proxy.NewOpenAIRouteDecider(svc).RouteOpenAIRequest(ctx, endpoint, []byte(body), headers)

		require.NoError(t, err, endpoint)
		assert.Equal(t, "high", decision.Effort, endpoint)
	}
}

func TestRouteOpenAIRequest_ResponsesKeepsEveryInputImage(t *testing.T) {
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, newFakePinStore())
	ctx, headers := routeDecisionRosterCtx("")
	image := `{"type":"input_image","image_url":"data:image/png;base64,QQ=="}`
	body := `{"model":"weave-auto","input":[{"role":"user","content":[{"type":"input_text","text":"compare"},` + image + `,` + image + `]},` +
		`{"type":"function_call","call_id":"c1","name":"shot","arguments":"{}"},{"type":"function_call_output","call_id":"c1","output":[` + image + `]},` +
		`{"type":"mcp_list_tools","server_label":"s","tools":[{"name":"t","input_schema":{"examples":[` + image + `]}}]}]}`

	_, err := proxy.NewOpenAIRouteDecider(svc).RouteOpenAIRequest(ctx, router.EndpointOpenAIResponses, []byte(body), headers)

	require.NoError(t, err)
	require.NotNil(t, fr.capturedReq)
	assert.True(t, fr.capturedReq.HasImages)
	assert.Equal(t, 3, fr.capturedReq.ImageCount)
}

func TestRouteOpenAIRequest_RejectsInputItCannotRoute(t *testing.T) {
	svc := newOpenModelRouteDecisionSvc(&fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}, newFakePinStore())
	ctx, headers := routeDecisionRosterCtx("")
	decider := proxy.NewOpenAIRouteDecider(svc)

	_, err := decider.RouteOpenAIRequest(ctx, router.EndpointOpenAIResponses, []byte(routeDecisionChatBody), headers)
	require.ErrorIs(t, err, router.ErrRouteInputInvalid)

	_, err = decider.RouteOpenAIRequest(ctx, router.EndpointAnthropicMessages, []byte(pinTestBody), headers)
	require.ErrorIs(t, err, router.ErrRouteInputInvalid)

	for _, tc := range []struct {
		endpoint router.TranslationEndpoint
		body     string
	}{
		{router.EndpointOpenAIResponses, `{"model":"weave-auto","input":[{"type":"mcp_list_tools","server_label":"s","tools":[]}]}`},
		{router.EndpointOpenAIChat, `{"model":"weave-auto","messages":[null]}`},
		{router.EndpointOpenAIChat, `{"model":"weave-auto","messages":[],"metadata":{"type":"file"}}`},
		{router.EndpointOpenAIChat, `{"model":"weave-auto","messages":[{"role":"","content":"hi"}],"tools":[{"type":"function","function":{"name":"f","parameters":{"properties":{"p":{"type":"file"}}}}}]}`},
		{router.EndpointOpenAIResponses, `{"model":"weave-auto","input":[],"metadata":{"note":"image_url"}}`},
		{router.EndpointOpenAIChat, `{"model":"weave-auto","messages":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,QQ=="}]}]}`},
	} {
		_, err = decider.RouteOpenAIRequest(ctx, tc.endpoint, []byte(tc.body), headers)
		require.ErrorIs(t, err, router.ErrRouteInputInvalid, tc.body)
	}
}

func TestRouteOpenAIRequest_RoutesMediaOnlyInput(t *testing.T) {
	svc := newOpenModelRouteDecisionSvc(&fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}, newFakePinStore())
	ctx, headers := routeDecisionRosterCtx("")
	decider := proxy.NewOpenAIRouteDecider(svc)

	for _, tc := range []struct {
		endpoint router.TranslationEndpoint
		body     string
	}{
		{router.EndpointOpenAIChat, `{"model":"weave-auto","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`},
		{router.EndpointOpenAIResponses, `{"model":"weave-auto","input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/a.png"}]}]}`},
		{router.EndpointOpenAIChat, `{"model":"weave-auto","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"AAAA","format":"wav"}}]}]}`},
		{router.EndpointOpenAIChat, `{"model":"weave-auto","messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"file-1"}}]}]}`},
		{router.EndpointOpenAIResponses, `{"model":"weave-auto","input":[{"role":"user","content":[{"type":"input_file","file_id":"file-1"}]}]}`},
		{router.EndpointOpenAIResponses, `{"model":"weave-auto","input":[{"type":"custom_tool_call","call_id":"c1","name":"shot","input":"x"},{"type":"custom_tool_call_output","call_id":"c1","output":[{"type":"input_image","image_url":"https://example.com/a.png"}]}]}`},
	} {
		_, err := decider.RouteOpenAIRequest(ctx, tc.endpoint, []byte(tc.body), headers)
		require.NoError(t, err, tc.body)
	}
}

func TestRouteOpenAIRequest_UsageCallbackFeedsTheSessionAndPin(t *testing.T) {
	store := newHistoryRowPinStore()
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionRosterCtx("")
	decider := proxy.NewOpenAIRouteDecider(svc)

	first, err := decider.RouteOpenAIRequest(ctx, router.EndpointOpenAIChat, []byte(routeDecisionChatBody), headers)
	require.NoError(t, err)
	require.Equal(t, openModelFlash, first.Model)
	require.NotEmpty(t, first.UsageToken)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	report := router.RouteUsageReport{Model: openModelFlash, InputTokens: 120, CacheReadInputTokens: 9000, OutputTokens: 450}
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, first.UsageToken, report)
	require.NoError(t, err)
	require.True(t, applied)
	row := store.historyRow()
	assert.Equal(t, []int{9120, 9000, 450}, []int{row.LastInputTokens, row.LastCachedReadTokens, row.LastOutputTokens})

	fr.decision = openModelRouteDecision(openModelKimi, 0.2)
	second, err := decider.RouteOpenAIRequest(ctx, router.EndpointOpenAIResponses, []byte(routeDecisionResponsesBody), headers)

	require.NoError(t, err)
	assert.Equal(t, openModelFlash, second.Model, "a warm session keeps its cached model across OpenAI input formats")
}

func TestRouteOpenAIRequest_OnlyCodexResponsesTitleTurnsSkipTheSessionPin(t *testing.T) {
	body := `{"model":"weave-auto","input":"name this thread","text":{"format":{"type":"json_schema","name":"title","schema":{"type":"object","properties":{"title":{"type":"string"}},"required":["title"],"additionalProperties":false}}}}`
	for _, tc := range []struct {
		userAgent string
		pinned    bool
	}{
		{"codex_cli_rs/0.39.0 (darwin)", false},
		{"my-app/1.0", true},
	} {
		store := newFakePinStore()
		svc := newPinSvc(&fakeRouter{decision: router.Decision{Provider: "anthropic", Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}, store)
		ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
		headers.Set("User-Agent", tc.userAgent)

		_, err := proxy.NewOpenAIRouteDecider(svc).RouteOpenAIRequest(ctx, router.EndpointOpenAIResponses, []byte(body), headers)

		require.NoError(t, err, tc.userAgent)
		if tc.pinned {
			waitForUpsert(t, store)
			continue
		}
		time.Sleep(100 * time.Millisecond)
		store.mu.Lock()
		assert.Empty(t, store.upserts, tc.userAgent)
		store.mu.Unlock()
	}
}

func TestRouteOpenAIRequest_ResponsesContinuationKeepsThePreviousResponseSession(t *testing.T) {
	store := newHistoryRowPinStore()
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionRosterCtx("")
	decider := proxy.NewOpenAIRouteDecider(svc)
	tokens := conversation.RouteUsageTokens{Secret: []byte(routeUsageTestSecret), Now: time.Now}
	sessionKeyOf := func(ctx context.Context, body string) [sessionpin.SessionKeyLen]byte {
		t.Helper()
		got, err := decider.RouteOpenAIRequest(ctx, router.EndpointOpenAIResponses, []byte(body), headers)
		require.NoError(t, err)
		routeID, err := tokens.ParseRouteID(got.UsageToken)
		require.NoError(t, err)
		store.routeDecisions.mu.Lock()
		defer store.routeDecisions.mu.Unlock()
		return store.routeDecisions.rows[routeID].decision.SessionKey
	}
	continuation := func(previousResponseID string) string {
		return `{"model":"weave-auto","previous_response_id":"` + previousResponseID + `","input":[{"role":"user","content":[{"type":"input_text","text":"now add tests"}]}]}`
	}

	first, err := decider.RouteOpenAIRequest(ctx, router.EndpointOpenAIResponses, []byte(routeDecisionResponsesBody), headers)
	require.NoError(t, err)
	firstRouteID, err := tokens.ParseRouteID(first.UsageToken)
	require.NoError(t, err)
	firstKey := store.routeDecisions.rows[firstRouteID].decision.SessionKey
	report := router.RouteUsageReport{Model: openModelFlash, InputTokens: 120, CacheReadInputTokens: 9000, OutputTokens: 450, ResponseID: "resp_first"}
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, first.UsageToken, report)
	require.NoError(t, err)
	require.True(t, applied)

	assert.NotEqual(t, firstKey, sessionKeyOf(ctx, continuation("resp_unknown")), "an unlinked response ID starts its own session")
	otherKey := context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "key-2")
	assert.NotEqual(t, firstKey, sessionKeyOf(otherKey, continuation("resp_first")), "another credential cannot resume the session")
	assert.Equal(t, firstKey, sessionKeyOf(ctx, continuation("resp_first")), "a continuation without history keeps the previous response's session")
}
