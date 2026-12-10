package proxy_test

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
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

type responsesContinuationHarness struct {
	t       *testing.T
	store   *historyRowPinStore
	fr      *fakeRouter
	svc     *proxy.Service
	headers http.Header
	tokens  conversation.RouteUsageTokens
}

func newResponsesContinuationHarness(t *testing.T) (*responsesContinuationHarness, context.Context) {
	t.Helper()
	store := newHistoryRowPinStore()
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	ctx, headers := routeDecisionRosterCtx("")
	return &responsesContinuationHarness{
		t: t, store: store, fr: fr, headers: headers,
		svc:    newOpenModelRouteDecisionSvc(fr, store).WithPiHandoffSecret(routeUsageTestSecret),
		tokens: conversation.RouteUsageTokens{Secret: []byte(routeUsageTestSecret), Now: time.Now},
	}, ctx
}

func (h *responsesContinuationHarness) route(ctx context.Context, body string) (router.RouteResult, sessionpin.RouteDecision) {
	h.t.Helper()
	got, err := proxy.NewOpenAIRouteDecider(h.svc).RouteOpenAIRequest(ctx, router.EndpointOpenAIResponses, []byte(body), h.headers)
	require.NoError(h.t, err)
	routeID, err := h.tokens.ParseRouteID(got.UsageToken)
	require.NoError(h.t, err)
	h.store.routeDecisions.mu.Lock()
	defer h.store.routeDecisions.mu.Unlock()
	return got, h.store.routeDecisions.rows[routeID].decision
}

func (h *responsesContinuationHarness) reportUsage(ctx context.Context, usageToken, responseID string) {
	h.t.Helper()
	report := router.RouteUsageReport{Model: openModelFlash, InputTokens: 120, CacheReadInputTokens: 9000, OutputTokens: 450, ResponseID: responseID}
	applied, err := proxy.NewRouteUsageRecorder(h.svc).RecordRouteUsage(ctx, usageToken, report)
	require.NoError(h.t, err)
	require.True(h.t, applied)
}

func responsesContinuationBody(previousResponseID string) string {
	return `{"model":"weave-auto","previous_response_id":"` + previousResponseID + `","input":[{"role":"user","content":[{"type":"input_text","text":"now add tests"}]}]}`
}

func TestRouteOpenAIRequest_ResponsesContinuationKeepsThePreviousResponseSession(t *testing.T) {
	h, ctx := newResponsesContinuationHarness(t)
	first, firstRow := h.route(ctx, routeDecisionResponsesBody)
	h.reportUsage(ctx, first.UsageToken, "resp_first")

	_, unlinkedRow := h.route(ctx, responsesContinuationBody("resp_unknown"))
	assert.NotEqual(t, firstRow.SessionKey, unlinkedRow.SessionKey, "an unlinked response ID starts its own session")
	otherCredentialCtx := context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "key-2")
	_, otherCredential := h.route(otherCredentialCtx, responsesContinuationBody("resp_first"))
	assert.NotEqual(t, firstRow.SessionKey, otherCredential.SessionKey, "another credential cannot resume the session")
	_, continuedRow := h.route(ctx, responsesContinuationBody("resp_first"))
	assert.Equal(t, firstRow.SessionKey, continuedRow.SessionKey, "a continuation without history keeps the previous response's session")
}

func TestRouteUsage_RetriesFailedResponseSessionLink(t *testing.T) {
	h, ctx := newResponsesContinuationHarness(t)
	first, firstRow := h.route(ctx, routeDecisionResponsesBody)
	before := h.store.historyRow()
	report := router.RouteUsageReport{Model: first.Model, InputTokens: 120, OutputTokens: 30, ResponseID: "resp_link_retry"}
	recorder := proxy.NewRouteUsageRecorder(h.svc)
	linkErr := errors.New("synthetic response session write failure")
	h.store.routeDecisions.responseLinkErr = linkErr

	applied, err := recorder.RecordRouteUsage(ctx, first.UsageToken, report)
	require.ErrorIs(t, err, linkErr)
	assert.False(t, applied)
	assert.Equal(t, before, h.store.historyRow(), "a failed link leaves history eligible for a retry")

	h.store.routeDecisions.responseLinkErr = nil
	applied, err = recorder.RecordRouteUsage(ctx, first.UsageToken, report)
	require.NoError(t, err)
	assert.True(t, applied)
	after := h.store.historyRow()
	assert.Equal(t, 30, after.LastOutputTokens)

	applied, err = recorder.RecordRouteUsage(ctx, first.UsageToken, report)
	require.NoError(t, err)
	assert.False(t, applied)
	assert.Equal(t, after, h.store.historyRow(), "a completed callback leaves history untouched")

	_, continuation := h.route(ctx, responsesContinuationBody(report.ResponseID))
	assert.Equal(t, firstRow.SessionKey, continuation.SessionKey)
}

func TestRouteOpenAIRequest_ResponsesContinuationScopesTheLinkToTheCaller(t *testing.T) {
	delegated := func(sessionID string) func(context.Context) context.Context {
		return func(ctx context.Context) context.Context {
			return auth.WithDelegatedSession(ctx, &auth.DelegatedSession{IssuerKeyID: "issuer-1", SessionID: sessionID})
		}
	}
	unchanged := func(ctx context.Context) context.Context { return ctx }
	serving := func(namespace string) func(context.Context) context.Context {
		return func(ctx context.Context) context.Context {
			return requestcontext.WithServingIdentity(ctx, requestcontext.ServingIdentity{CredentialIdentity: "credential-subject-1", StateNamespace: namespace})
		}
	}
	gateway := func(sessionID string) func(context.Context) context.Context {
		return func(ctx context.Context) context.Context {
			return requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{Asserted: sessionID}, http.Header{})
		}
	}
	client := func(sessionID string) func(context.Context) context.Context {
		return func(ctx context.Context) context.Context {
			return requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{SessionID: sessionID})
		}
	}
	for name, tc := range map[string]struct {
		decisionCtx, usageCtx, continuationCtx func(context.Context) context.Context
		resumed                                bool
	}{
		"a managed key reports usage without serving admission": {decisionCtx: serving("release-1"), usageCtx: unchanged, continuationCtx: serving("release-1"), resumed: true},
		"a managed key admitted under another serving release":  {decisionCtx: serving("release-1"), usageCtx: unchanged, continuationCtx: serving("release-2"), resumed: false},
		"the same gateway session":                              {decisionCtx: gateway("session-1"), usageCtx: unchanged, continuationCtx: gateway("session-1"), resumed: true},
		"a gateway usage callback without its session header":   {decisionCtx: gateway("session-1"), usageCtx: gateway(""), continuationCtx: gateway("session-1"), resumed: true},
		"another gateway session of the same credential":        {decisionCtx: gateway("session-1"), usageCtx: unchanged, continuationCtx: gateway("session-2"), resumed: false},
		"the same client session":                               {decisionCtx: client("session-1"), usageCtx: unchanged, continuationCtx: client("session-1"), resumed: true},
		"another client session of the same credential":         {decisionCtx: client("session-1"), usageCtx: unchanged, continuationCtx: client("session-2"), resumed: false},
		"the same delegated session":                            {decisionCtx: delegated("session-1"), usageCtx: delegated("session-1"), continuationCtx: delegated("session-1"), resumed: true},
		"another delegated session of the same issuer":          {decisionCtx: delegated("session-1"), usageCtx: delegated("session-1"), continuationCtx: delegated("session-2"), resumed: false},
	} {
		t.Run(name, func(t *testing.T) {
			h, ctx := newResponsesContinuationHarness(t)
			first, firstRow := h.route(tc.decisionCtx(ctx), routeDecisionResponsesBody)
			h.reportUsage(tc.usageCtx(ctx), first.UsageToken, "resp_first")

			_, continuation := h.route(tc.continuationCtx(ctx), responsesContinuationBody("resp_first"))

			assert.Equal(t, tc.resumed, firstRow.SessionKey == continuation.SessionKey)
		})
	}
}

func TestRouteOpenAIRequest_ResponsesContinuationIsNotAHistoryTrim(t *testing.T) {
	h, ctx := newResponsesContinuationHarness(t)
	var items []string
	for i := range 10 {
		role, part := "user", "input_text"
		if i%2 == 1 {
			role, part = "assistant", "output_text"
		}
		items = append(items, `{"role":"`+role+`","content":[{"type":"`+part+`","text":"turn `+strconv.Itoa(i)+`"}]}`)
	}
	first, firstRow := h.route(ctx, `{"model":"weave-auto","input":[`+strings.Join(items, ",")+`]}`)
	h.reportUsage(ctx, first.UsageToken, "resp_first")

	_, continuation := h.route(ctx, responsesContinuationBody("resp_first"))

	require.Equal(t, firstRow.SessionKey, continuation.SessionKey)
	assert.NotContains(t, string(continuation.Telemetry), `"ptrim":true`, "history held upstream is not a client trim")
}
