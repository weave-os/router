package proxy_test

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/feedback"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeFeedbackStore struct {
	mu     sync.Mutex
	events []feedback.RouterFeedbackEvent
}

func (f *fakeFeedbackStore) InsertRouterFeedback(ctx context.Context, p feedback.RouterFeedbackEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, p)
	return nil
}

type fakePolicyFeedbackRouter struct {
	mu       sync.Mutex
	decision router.Decision
	requests []router.Request
	payloads []map[string]interface{}
}

func (f *fakePolicyFeedbackRouter) Route(ctx context.Context, req router.Request) (router.Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	return f.decision, nil
}

func (f *fakePolicyFeedbackRouter) ReportFeedback(ctx context.Context, payload map[string]interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.payloads = append(f.payloads, payload)
	return nil
}

func (f *fakePolicyFeedbackRouter) Payloads() []map[string]interface{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]interface{}(nil), f.payloads...)
}

func (f *fakePolicyFeedbackRouter) Requests() []router.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]router.Request(nil), f.requests...)
}

type blockingPolicyFeedbackRouter struct {
	started chan bool
	release chan struct{}
}

func (f *blockingPolicyFeedbackRouter) Route(ctx context.Context, req router.Request) (router.Decision, error) {
	return router.Decision{}, nil
}

func (f *blockingPolicyFeedbackRouter) ReportFeedback(ctx context.Context, payload map[string]interface{}) error {
	_, hasDeadline := ctx.Deadline()
	select {
	case f.started <- hasDeadline:
	default:
	}
	select {
	case <-f.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestService_RouterFeedbackCommand_PersistsAndAcks(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/router-feedback got stuck on Haiku for too long"}
		]
	}`
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", LastServedModel: "claude-haiku-4-5"}
	feedback := &fakeFeedbackStore{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvc(fr, store).WithRouterFeedbackStore(feedback)

	installationID := uuid.New().String()
	ctx := authedCtx(installationID)
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "router-feedback command must short-circuit routing")
	require.Len(t, feedback.events, 1)
	ev := feedback.events[0]
	assert.Equal(t, installationID, ev.InstallationID)
	assert.Equal(t, "got stuck on Haiku for too long", ev.Feedback)
	assert.Equal(t, "claude-haiku-4-5", ev.ServedModel, "served_model comes from the session pin's last served model")
	assert.Equal(t, "claude-sonnet-4-6", ev.RequestedModel)
	assert.NotEmpty(t, ev.SessionKey)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "message", resp["type"])
	blocks, ok := resp["content"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, blocks)
	first, _ := blocks[0].(map[string]any)
	text, _ := first["text"].(string)
	assert.Contains(t, text, "Feedback recorded")
}

func TestService_RouterFeedbackCommand_PreservesAutomaticPinForOneFollowup(t *testing.T) {
	const feedbackBody = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"metadata":{"user_id":"pi:post-command-continuation"},
		"messages":[
			{"role":"user","content":"inspect the router state"},
			{"role":"assistant","content":"I found the route."},
			{"role":"user","content":"/rf+"}
		]
	}`
	const followupBody = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"metadata":{"user_id":"pi:post-command-continuation"},
		"messages":[
			{"role":"user","content":"inspect the router state"},
			{"role":"assistant","content":"I found the route."},
			{"role":"user","content":"/rf+"},
			{"role":"assistant","content":"✦ **Weave Router** → Feedback recorded 👍.\n\n"},
			{"role":"user","content":"continue"}
		]
	}`
	const laterBody = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"metadata":{"user_id":"pi:post-command-continuation"},
		"messages":[
			{"role":"user","content":"inspect the router state"},
			{"role":"assistant","content":"I found the route."},
			{"role":"user","content":"/rf+"},
			{"role":"assistant","content":"✦ **Weave Router** → Feedback recorded 👍.\n\n"},
			{"role":"user","content":"continue"},
			{"role":"assistant","content":"Continuing on the existing route."},
			{"role":"user","content":"now assess another task"}
		]
	}`

	sourceExpiry := time.Now().Add(time.Minute)
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		Model:           "claude-haiku-4-5",
		Reason:          "hmm_policy(label=balanced)",
		LastServedModel: "claude-haiku-4-5",
		PinnedUntil:     sourceExpiry,
	}
	policyRouter := &fakePolicyFeedbackRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-sonnet-4-6",
		Reason:   "hmm_policy(label=high)",
		Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMMEmbedding)},
	}}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvc(fr, store).WithPolicyStrategy(policy.StrategySpec{
		Strategy: router.StrategyHMMEmbedding,
		Router:   policyRouter,
		Capabilities: policy.Capabilities{
			SchemaVersion:                 policy.SchemaVersionV1,
			AuthoritativePerTurnSelection: true,
		},
	})
	ctx := router.WithStrategy(authedCtx(uuid.NewString()), router.StrategyHMMEmbedding)
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	require.NoError(t, svc.ProxyMessages(ctx, []byte(feedbackBody), httptest.NewRecorder(), httpReq))
	assert.Empty(t, policyRouter.Requests(), "the synthetic feedback response must not route")
	store.mu.Lock()
	continuations := make([]sessionpin.Pin, 0, len(store.commandContinuations))
	for _, continuation := range store.commandContinuations {
		continuations = append(continuations, continuation)
	}
	store.mu.Unlock()
	require.Len(t, continuations, 1)
	assert.True(t, continuations[0].PinnedUntil.After(sourceExpiry),
		"the continuation must renew a near-expiry automatic pin")

	followupRecorder := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(ctx, []byte(followupBody), followupRecorder, httpReq))
	assert.Empty(t, policyRouter.Requests(), "the first normal turn after a slash command must reuse the automatic pin")
	assert.Equal(t, "claude-haiku-4-5", followupRecorder.Header().Get(requestcontext.HeaderRouterModel))

	laterRecorder := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(ctx, []byte(laterBody), laterRecorder, httpReq))
	require.Len(t, policyRouter.Requests(), 1, "the one-shot continuation must be consumed after one normal turn")
	assert.Equal(t, "claude-sonnet-4-6", laterRecorder.Header().Get(requestcontext.HeaderRouterModel))
}

func TestService_RouterFeedbackCommand_DoesNotContinueMaxedPin(t *testing.T) {
	const feedbackBody = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"metadata":{"user_id":"pi:maxed-post-command"},
		"messages":[
			{"role":"user","content":"inspect the router state"},
			{"role":"assistant","content":"I found the route."},
			{"role":"user","content":"/rf+"}
		]
	}`
	const followupBody = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"metadata":{"user_id":"pi:maxed-post-command"},
		"messages":[
			{"role":"user","content":"inspect the router state"},
			{"role":"assistant","content":"I found the route."},
			{"role":"user","content":"/rf+"},
			{"role":"assistant","content":"✦ **Weave Router** → Feedback recorded 👍.\n\n"},
			{"role":"user","content":"continue"}
		]
	}`

	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		Model:           "claude-haiku-4-5",
		Reason:          "hmm_policy(label=balanced)",
		LastServedModel: "claude-haiku-4-5",
		// A confirmed capped source must not become a post-command continuation.
		LastOutputTokens:  8000,
		LastTurnEndedAt:   time.Unix(100, 0),
		LastOutputLimitAt: time.Unix(100, 0),
		PinnedUntil:       time.Now().Add(time.Minute),
	}
	policyRouter := &fakePolicyFeedbackRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-sonnet-4-6",
		Reason:   "hmm_policy(label=high)",
		Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMMEmbedding)},
	}}
	fr := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-sonnet-4-6",
		Reason:   "cluster",
	}}
	svc := newPinSvc(fr, store).WithPolicyStrategy(policy.StrategySpec{
		Strategy: router.StrategyHMMEmbedding,
		Router:   policyRouter,
		Capabilities: policy.Capabilities{
			SchemaVersion:                 policy.SchemaVersionV1,
			AuthoritativePerTurnSelection: true,
		},
	})
	ctx := router.WithStrategy(authedCtx(uuid.NewString()), router.StrategyHMMEmbedding)
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	require.NoError(t, svc.ProxyMessages(ctx, []byte(feedbackBody), httptest.NewRecorder(), httpReq))
	assert.Empty(t, policyRouter.Requests(), "the synthetic feedback response must not route")
	store.mu.Lock()
	continuationCount := len(store.commandContinuations)
	store.mu.Unlock()
	assert.Zero(t, continuationCount, "a maxed source pin must not create a continuation")

	followupRecorder := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(ctx, []byte(followupBody), followupRecorder, httpReq))
	require.Len(t, policyRouter.Requests(), 1, "the maxed source pin must be excluded before fresh routing")
	assert.Equal(t, "claude-sonnet-4-6", followupRecorder.Header().Get(requestcontext.HeaderRouterModel))
}

func TestService_RouterFeedbackCommand_DoesNotResurrectClearedPin(t *testing.T) {
	const feedbackBody = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"metadata":{"user_id":"pi:cleared-post-command"},
		"messages":[
			{"role":"user","content":"inspect the router state"},
			{"role":"assistant","content":"I found the route."},
			{"role":"user","content":"/rf+"}
		]
	}`
	const followupBody = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"metadata":{"user_id":"pi:cleared-post-command"},
		"messages":[
			{"role":"user","content":"inspect the router state"},
			{"role":"assistant","content":"I found the route."},
			{"role":"user","content":"/rf+"},
			{"role":"assistant","content":"✦ **Weave Router** → Feedback recorded 👍.\n\n"},
			{"role":"user","content":"continue"}
		]
	}`

	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider:        providers.ProviderAnthropic,
		Model:           "claude-haiku-4-5",
		Reason:          "hmm_policy(label=balanced)",
		LastServedModel: "claude-haiku-4-5",
		PinnedUntil:     time.Now().Add(time.Minute),
	}
	policyRouter := &fakePolicyFeedbackRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-sonnet-4-6",
		Reason:   "hmm_policy(label=high)",
		Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMMEmbedding)},
	}}
	fr := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-sonnet-4-6",
		Reason:   "cluster",
	}}
	svc := newPinSvc(fr, store).WithPolicyStrategy(policy.StrategySpec{
		Strategy: router.StrategyHMMEmbedding,
		Router:   policyRouter,
		Capabilities: policy.Capabilities{
			SchemaVersion:                 policy.SchemaVersionV1,
			AuthoritativePerTurnSelection: true,
		},
	})
	ctx := router.WithStrategy(authedCtx(uuid.NewString()), router.StrategyHMMEmbedding)
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	require.NoError(t, svc.ProxyMessages(ctx, []byte(feedbackBody), httptest.NewRecorder(), httpReq))
	store.mu.Lock()
	continuationCount := len(store.commandContinuations)
	// Simulate a later intentional eviction. The continuation remains here to
	// verify the turn loop cannot revive the cleared source pin if cleanup was
	// delayed or ran on another process.
	store.pin = sessionpin.Pin{
		Reason:      "degenerate_response",
		PinnedUntil: time.Now().Add(-time.Second),
	}
	store.mu.Unlock()
	require.Equal(t, 1, continuationCount, "feedback must create the expected one-shot continuation")

	followupRecorder := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(ctx, []byte(followupBody), followupRecorder, httpReq))
	require.Len(t, policyRouter.Requests(), 1, "a stale continuation must not restore an intentionally cleared route")
	assert.Equal(t, "claude-sonnet-4-6", followupRecorder.Header().Get(requestcontext.HeaderRouterModel))
	store.mu.Lock()
	continuationCount = len(store.commandContinuations)
	store.mu.Unlock()
	assert.Zero(t, continuationCount, "the rejected continuation must be consumed")
}

func TestService_RouterFeedbackCommand_ForwardsPolicyFeedback(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf- label=\"high\" model=\"anthropic/claude-sonnet-5\" should have used the deeper route"}
		]
	}`
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", LastServedModel: "claude-haiku-4-5"}
	feedback := &fakeFeedbackStore{}
	policyFeedback := &fakePolicyFeedbackRouter{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvc(fr, store).
		WithRouterFeedbackStore(feedback).
		WithPolicyStrategy(policy.StrategySpec{Strategy: router.Strategy("rl"), Router: policyFeedback})

	installationID := uuid.New().String()
	ctx := router.WithStrategy(authedCtx(installationID), router.Strategy("rl"))
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls)
	require.Len(t, feedback.events, 1)
	require.Eventually(t, func() bool {
		return len(policyFeedback.Payloads()) == 1
	}, time.Second, 10*time.Millisecond)
	payloads := policyFeedback.Payloads()
	require.Len(t, payloads, 1)
	payload := payloads[0]
	assert.Equal(t, "down", payload["rating"])
	assert.Equal(t, "label=\"high\" model=\"anthropic/claude-sonnet-5\" should have used the deeper route", payload["feedback"])
	assert.Equal(t, "claude-sonnet-4-6", payload["requested_model"])
	assert.Equal(t, "claude-haiku-4-5", payload["served_model"])
	assert.Equal(t, installationID, payload["installation_id"])
	assert.Equal(t, string(router.Strategy("rl")), payload["strategy"])
	assert.NotContains(t, payload, "training_conversation_delta")
	assert.NotEmpty(t, payload["feedback_key"])
	assert.NotEmpty(t, payload["feedback_role"])
}

func TestService_RouterFeedbackCommand_AcksBeforePolicyFeedbackCompletes(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf+"}
		]
	}`
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	policyFeedback := &blockingPolicyFeedbackRouter{
		started: make(chan bool, 1),
		release: make(chan struct{}),
	}
	defer close(policyFeedback.release)
	svc := newPinSvc(fr, store).WithHMMRouter(policyFeedback)

	ctx := router.WithStrategy(authedCtx(uuid.NewString()), router.StrategyHMM)
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	done := make(chan error, 1)
	go func() {
		done <- svc.ProxyMessages(ctx, []byte(body), rec, httpReq)
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("router-feedback acknowledgment waited for policy feedback")
	}
	select {
	case hasDeadline := <-policyFeedback.started:
		assert.True(t, hasDeadline, "background policy feedback must have a bounded context")
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for policy feedback dispatch")
	}

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	blocks, ok := resp["content"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, blocks)
	first, _ := blocks[0].(map[string]any)
	assert.Contains(t, first["text"], "Feedback recorded")
}

func TestService_RouterFeedbackCommand_OmitsTrainingTranscriptWithoutPermission(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"first request"},
			{"role":"assistant","content":"first response"},
			{"role":"user","content":"/rf+"}
		]
	}`
	store := newFakePinStore()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	policyFeedback := &fakePolicyFeedbackRouter{}
	svc := newPinSvc(fr, store).WithHMMRouter(policyFeedback)

	ctx := router.WithStrategy(authedCtx(uuid.NewString()), router.StrategyHMM)
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))))
	require.Eventually(t, func() bool {
		return len(policyFeedback.Payloads()) == 1
	}, time.Second, 10*time.Millisecond)
	payload := policyFeedback.Payloads()[0]
	assert.Equal(t, false, payload["training_allowed"])
	assert.NotContains(t, payload, "training_conversation_delta")
	assert.NotContains(t, payload, "training_conversation_delta_truncated")
}

func TestService_RouterFeedbackCommand_CorrelatesCompactedHMMEmbeddingRoute(t *testing.T) {
	routeBody := []byte(`{
		"model":"claude-haiku-4-5",
		"max_tokens":195000,
		"messages":[
			{"role":"user","content":"` + strings.Repeat("x", 30_000) + `"},
			{"role":"assistant","content":"working"},
			{"role":"user","content":"latest request"}
		]
	}`)
	routeEnv, err := translate.ParseAnthropic(routeBody)
	require.NoError(t, err)
	rawSessionKey := proxy.DeriveSessionKey(routeEnv, "key-1")
	rawFeedbackKey := hex.EncodeToString(rawSessionKey[:])

	store := newFakePinStore()
	policyFeedback := &fakePolicyFeedbackRouter{decision: router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    "claude-haiku-4-5",
		Reason:   "hmm_policy(label=balanced)",
		Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMMEmbedding)},
	}}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "cluster"}}
	svc := newPinSvc(fr, store).
		WithPolicyStrategy(policy.StrategySpec{
			Strategy:    router.StrategyHMMEmbedding,
			Router:      policyFeedback,
			Unavailable: router.ErrStrategyUnavailable,
		}).
		WithAvailableModels(map[string]struct{}{"claude-haiku-4-5": {}})
	installationID := uuid.NewString()
	ctx := router.WithStrategy(authedCtx(installationID), router.StrategyHMMEmbedding)
	ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-test")
	ctx = context.WithValue(ctx, requestcontext.PolicyTrainingAllowedContextKey{}, true)
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, routeBody, httptest.NewRecorder(), httpReq))

	requests := policyFeedback.Requests()
	require.Len(t, requests, 1)
	assert.Equal(t, rawFeedbackKey, requests[0].FeedbackKey)
	assert.Equal(t, "org-test", requests[0].OrganizationID)
	assert.Equal(t, installationID, requests[0].InstallationID)

	feedbackBody := []byte(`{
		"model":"claude-haiku-4-5",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"` + strings.Repeat("x", 30_000) + `"},
			{"role":"assistant","content":"working"},
			{"role":"user","content":"latest request"},
			{"role":"assistant","content":"done"},
			{"role":"user","content":"/rf+"}
		]
	}`)
	require.NoError(t, svc.ProxyMessages(ctx, feedbackBody, httptest.NewRecorder(), httpReq))
	require.Eventually(t, func() bool {
		return len(policyFeedback.Payloads()) == 1
	}, time.Second, 10*time.Millisecond)
	payloads := policyFeedback.Payloads()
	require.Len(t, payloads, 1)
	assert.Equal(t, requests[0].FeedbackKey, payloads[0]["feedback_key"])
	assert.Equal(t, requests[0].FeedbackRole, payloads[0]["feedback_role"])
	assert.Equal(t, "org-test", payloads[0]["organization_id"])
	assert.Equal(t, true, payloads[0]["training_allowed"])
	assert.Equal(t, false, payloads[0]["training_conversation_delta_truncated"])
	delta, ok := payloads[0]["training_conversation_delta"].([]router.ConversationMessage)
	require.True(t, ok)
	require.Len(t, delta, 2)
	assert.Equal(t, "user", delta[0].Role)
	assert.Equal(t, "latest request", delta[0].Text)
	assert.Equal(t, "assistant", delta[1].Role)
	assert.Equal(t, "done", delta[1].Text)
}

func TestService_RouterFeedbackCommand_BoundsOversizedTrainingToolResult(t *testing.T) {
	const maxTrainingDeltaBytes = 256 * 1024
	const toolResultBytes = 500_000
	body := []byte(`{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"assistant","content":"working"},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_large","content":"` + strings.Repeat("x", toolResultBytes) + `"}]},
			{"role":"assistant","content":"Done reading."},
			{"role":"user","content":"/rf+"}
		]
	}`)
	policyFeedback := &fakePolicyFeedbackRouter{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvc(fr, newFakePinStore()).WithHMMRouter(policyFeedback)
	ctx := router.WithStrategy(authedCtx(uuid.NewString()), router.StrategyHMM)
	ctx = context.WithValue(ctx, requestcontext.PolicyTrainingAllowedContextKey{}, true)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, body, httptest.NewRecorder(), req))
	require.Eventually(t, func() bool { return len(policyFeedback.Payloads()) == 1 }, time.Second, 10*time.Millisecond)

	payloads := policyFeedback.Payloads()
	require.Len(t, payloads, 1)
	assert.Equal(t, true, payloads[0]["training_allowed"])
	assert.Equal(t, true, payloads[0]["training_conversation_delta_truncated"])
	delta, ok := payloads[0]["training_conversation_delta"].([]router.ConversationMessage)
	require.True(t, ok)
	require.Len(t, delta, 2)
	assert.Equal(t, "Done reading.", delta[1].Text)
	require.Len(t, delta[0].ToolResults, 1)
	result := delta[0].ToolResults[0]
	assert.Equal(t, toolResultBytes, result.CharCount)
	assert.Equal(t, toolResultBytes, result.ByteCount)
	assert.Len(t, result.Text, maxTrainingDeltaBytes-len("assistant")-len("Done reading.")-len("user")-len("toolu_large")-len("success"))
	assert.LessOrEqual(t, len(result.Text)+len(delta[1].Text), maxTrainingDeltaBytes)
}

func TestService_RouterFeedbackCommand_BoundsOversizedTrainingToolInput(t *testing.T) {
	const maxTrainingDeltaBytes = 256 * 1024
	const toolInputBytes = 300_000
	body := []byte(`{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"start the task"},
			{"role":"assistant","content":"starting"},
			{"role":"user","content":"continue"},
			{"role":"assistant","content":[{"type":"tool_use","id":"toolu_large","name":"exec","input":{"payload":"` + strings.Repeat("x", toolInputBytes) + `"}}]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"toolu_large","content":"tool completed"},
				{"type":"text","text":"/rf+"}
			]}
		]
	}`)
	policyFeedback := &fakePolicyFeedbackRouter{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvc(fr, newFakePinStore()).WithHMMRouter(policyFeedback)
	ctx := router.WithStrategy(authedCtx(uuid.NewString()), router.StrategyHMM)
	ctx = context.WithValue(ctx, requestcontext.PolicyTrainingAllowedContextKey{}, true)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, body, httptest.NewRecorder(), req))
	require.Eventually(t, func() bool { return len(policyFeedback.Payloads()) == 1 }, time.Second, 10*time.Millisecond)

	payloads := policyFeedback.Payloads()
	require.Len(t, payloads, 1)
	assert.Equal(t, true, payloads[0]["training_conversation_delta_truncated"])
	delta, ok := payloads[0]["training_conversation_delta"].([]router.ConversationMessage)
	require.True(t, ok)
	require.Len(t, delta, 1)
	assert.Equal(t, "assistant", delta[0].Role)
	assert.Empty(t, delta[0].Text, "the newest tool input consumes the remaining content budget")
	require.Len(t, delta[0].ToolCalls, 1)
	assert.Equal(t, "exec", delta[0].ToolCalls[0].Name)
	assert.Equal(t, []string{"payload"}, delta[0].ToolCalls[0].InputKeys)
	inputJSON := delta[0].ToolCalls[0].InputJSON
	const inputPrefix = `{"payload":"`
	const inputSuffix = `"}`
	inputJSONBytes := maxTrainingDeltaBytes - len("assistant") - len("exec") - len("payload")
	assert.Equal(t, inputPrefix+strings.Repeat("x", inputJSONBytes-len(inputPrefix)-len(inputSuffix))+inputSuffix, inputJSON)
}

func TestService_RouterFeedbackCommand_DoesNotForwardPolicyFeedbackOutsideHMM(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf+"}
		]
	}`
	store := newFakePinStore()
	policyFeedback := &fakePolicyFeedbackRouter{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvc(fr, store).WithHMMRouter(policyFeedback)

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(authedCtx(uuid.NewString()), []byte(body), rec, httpReq))

	assert.Empty(t, policyFeedback.Payloads())
}

func TestService_RouterFeedbackCommand_OpenAIIngress(t *testing.T) {
	const body = `{
		"model":"gpt-4o",
		"messages":[
			{"role":"user","content":"/router-feedback wrong model for this refactor"}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	svc := newOpenAIPinSvc(fr, store).WithRouterFeedbackStore(feedback)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls)
	require.Len(t, feedback.events, 1)
	assert.Equal(t, "wrong model for this refactor", feedback.events[0].Feedback)
	assert.Empty(t, feedback.events[0].ServedModel, "no session pin → empty served_model")

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "chat.completion", resp["object"])
	choices, _ := resp["choices"].([]any)
	require.NotEmpty(t, choices)
	first, _ := choices[0].(map[string]any)
	msg, _ := first["message"].(map[string]any)
	content, _ := msg["content"].(string)
	assert.Contains(t, content, "Feedback recorded")
}

func TestService_RouterFeedbackCommand_AgentToolResultContinuesRouting(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"assistant","content":[{"type":"tool_use","id":"toolu_skill","name":"exec","input":{}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_skill","content":" /router-feedback too slow"}]}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvc(fr, store).WithRouterFeedbackStore(feedback)

	ctx := authedCtx(uuid.NewString())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 1, fr.routeCalls, "agent-issued feedback must continue into an agent turn")
	require.Len(t, feedback.events, 1)
	assert.Equal(t, "too slow", feedback.events[0].Feedback)
	assert.NotContains(t, rec.Body.String(), "Feedback recorded", "agent-issued feedback must not terminate with a synthetic ack")
}

func TestService_RouterFeedbackCommand_EmptyFeedbackAsksForText(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/router-feedback"}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvc(fr, store).WithRouterFeedbackStore(feedback)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "bare command must still short-circuit, not reach an upstream")
	assert.Empty(t, feedback.events, "empty feedback must not be persisted")

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	blocks, _ := resp["content"].([]any)
	require.NotEmpty(t, blocks)
	first, _ := blocks[0].(map[string]any)
	text, _ := first["text"].(string)
	assert.Contains(t, text, "needs a verdict or a note")
}

func TestService_RouterFeedbackCommand_ThumbsUpShortcutPersists(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf+"}
		]
	}`
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", LastServedModel: "claude-haiku-4-5"}
	feedback := &fakeFeedbackStore{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvc(fr, store).WithRouterFeedbackStore(feedback)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "rating shortcut must short-circuit routing")
	require.Len(t, feedback.events, 1, "a verdict-only rating must still persist")
	ev := feedback.events[0]
	assert.Equal(t, "up", ev.Rating)
	assert.Equal(t, "👍", ev.Feedback, "verdict-only submission stores a compact label")

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	blocks, _ := resp["content"].([]any)
	require.NotEmpty(t, blocks)
	first, _ := blocks[0].(map[string]any)
	text, _ := first["text"].(string)
	assert.Contains(t, text, "👍", "the ack echoes the recorded verdict")
}

func TestService_RouterFeedbackCommand_ThumbsDownShortcutWithNote(t *testing.T) {
	const body = `{
		"model":"gpt-4o",
		"messages":[
			{"role":"user","content":"/rf- wrong model for this refactor"}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-4o", Reason: "cluster"}}
	svc := newOpenAIPinSvc(fr, store).WithRouterFeedbackStore(feedback)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(body), rec, httpReq))

	require.Len(t, feedback.events, 1)
	assert.Equal(t, "down", feedback.events[0].Rating)
	assert.Equal(t, "wrong model for this refactor", feedback.events[0].Feedback, "the note is stored verbatim alongside the verdict")
}

type recordingFeedbackRepo struct {
	mu      sync.Mutex
	upserts []feedback.UpsertFeedbackParams
}

func (f *recordingFeedbackRepo) Upsert(_ context.Context, p feedback.UpsertFeedbackParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserts = append(f.upserts, p)
	return nil
}

func (f *recordingFeedbackRepo) GetContext(_ context.Context, _, _ string) (feedback.FeedbackContext, error) {
	return feedback.FeedbackContext{}, nil
}

func TestService_RouterFeedbackCommand_SequenceResolvesTelemetryTurn(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf -2 - wrong tier for this"}
		]
	}`
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", LastServedModel: "claude-haiku-4-5"}
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	telem.seqResult = turnrecord.TelemetryTurnResult{RequestID: "req-abc", DecisionModel: "claude-opus-4-7", RouteID: "hmm:xyz"}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvcWithTelemetry(fr, store, telem).WithRouterFeedbackStore(feedback)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	require.Equal(t, []int{-2}, telem.seqCalls, "the parsed relative sequence must be resolved against telemetry")
	require.Len(t, feedback.events, 1)
	ev := feedback.events[0]
	assert.Equal(t, "claude-opus-4-7", ev.ServedModel, "served_model comes from the resolved telemetry row, not the pin")
	assert.Equal(t, "req-abc", ev.RequestID)
	assert.Equal(t, "hmm:xyz", ev.RouteID)
	assert.Equal(t, "down", ev.Rating)
	assert.Equal(t, "wrong tier for this", ev.Feedback)
}

func TestService_RouterFeedbackCommand_SequenceNotFoundAcksGuidance(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf -9 too slow"}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	telem.seqErr = sql.ErrNoRows
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvcWithTelemetry(fr, store, telem).WithRouterFeedbackStore(feedback)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	assert.Equal(t, 0, fr.routeCalls, "an unresolvable sequence must short-circuit routing")
	assert.Empty(t, feedback.events, "no feedback row is written when the sequence cannot be resolved")

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	blocks, _ := resp["content"].([]any)
	require.NotEmpty(t, blocks)
	first, _ := blocks[0].(map[string]any)
	text, _ := first["text"].(string)
	assert.Contains(t, text, "No turn found at that sequence number")
}

func TestService_RouterFeedbackCommand_DBErrorFallsBackToPin(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf -2 + wrong tier"}
		]
	}`
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", LastServedModel: "claude-haiku-4-5"}
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	telem.seqErr = errors.New("connection refused")
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvcWithTelemetry(fr, store, telem).WithRouterFeedbackStore(feedback)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	require.Len(t, feedback.events, 1, "feedback must persist on transient DB errors, falling back to pin servedModel")
	ev := feedback.events[0]
	assert.Equal(t, "claude-haiku-4-5", ev.ServedModel, "falls back to the pin on transient DB failure")
	assert.Empty(t, ev.RequestID, "no telemetry row, so requestID is empty")
	assert.Equal(t, "up", ev.Rating)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	blocks, _ := resp["content"].([]any)
	require.NotEmpty(t, blocks)
	first, _ := blocks[0].(map[string]any)
	text, _ := first["text"].(string)
	assert.Contains(t, text, "Feedback recorded", "ack shows normally even on transient telemetry error")
}

func TestService_RouterFeedbackCommand_NoSequenceKeepsPinServedModel(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf- too slow"}
		]
	}`
	store := newFakePinStore()
	store.hasPin = true
	store.pin = sessionpin.Pin{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", LastServedModel: "claude-haiku-4-5"}
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvcWithTelemetry(fr, store, telem).WithRouterFeedbackStore(feedback)

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	assert.Empty(t, telem.seqCalls, "no sequence means no telemetry lookup")
	require.Len(t, feedback.events, 1)
	ev := feedback.events[0]
	assert.Equal(t, "claude-haiku-4-5", ev.ServedModel, "falls back to the pin's last served model")
	assert.Empty(t, ev.RequestID)
	assert.Empty(t, ev.RouteID)
}

func TestService_RouterFeedbackCommand_SequenceNoteOnlySkipsRequestFeedbackUpsert(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf -2 the diff was incomplete"}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	telem.seqResult = turnrecord.TelemetryTurnResult{RequestID: "req-note-only", DecisionModel: "claude-opus-4-7"}
	repo := &recordingFeedbackRepo{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvcWithTelemetry(fr, store, telem).WithRouterFeedbackStore(feedback).WithFeedback(repoOnlyFeedbackLinks(repo))

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	require.Len(t, feedback.events, 1)
	assert.Empty(t, feedback.events[0].Rating, "note-only submission carries no verdict")
	assert.Empty(t, repo.upserts, "a note-only rating must not upsert into the up/down-only request_feedback table")
}

func TestService_RouterFeedbackCommand_SequenceWithRatingUpsertsRequestFeedback(t *testing.T) {
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf -2 - too slow"}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	telem.seqResult = turnrecord.TelemetryTurnResult{RequestID: "req-rated", DecisionModel: "claude-opus-4-7"}
	repo := &recordingFeedbackRepo{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	svc := newPinSvcWithTelemetry(fr, store, telem).WithRouterFeedbackStore(feedback).WithFeedback(repoOnlyFeedbackLinks(repo))

	ctx := authedCtx(uuid.New().String())
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httpReq))

	require.Len(t, repo.upserts, 1, "a rated, sequence-resolved submission converges onto request_feedback")
	up := repo.upserts[0]
	assert.Equal(t, "req-rated", up.RequestID)
	assert.Equal(t, "down", up.Rating)
	assert.Equal(t, "router-feedback-command", up.Source)
}

func TestService_RouterFeedbackCommand_SequenceResolvesStrategyRoutesToItsReporter(t *testing.T) {
	// cluster strategy has no policy reporter; RL does — resolved turn must route to RL, not fall through to context.
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf -2 + wrong tier"}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	telem.seqResult = turnrecord.TelemetryTurnResult{
		RequestID:     "req-resolved-on-RL",
		DecisionModel: "claude-opus-4-7",
		Strategy:      "rl",
	}
	hmmReporter := &fakePolicyFeedbackRouter{}
	rlReporter := &fakePolicyFeedbackRouter{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	ctx := authedCtx(uuid.New().String())
	svc := newPinSvcWithTelemetry(fr, store, telem).
		WithRouterFeedbackStore(feedback).
		WithPolicyStrategy(policy.StrategySpec{Strategy: router.Strategy("rl"), Router: rlReporter}).
		WithHMMRouter(hmmReporter)
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))))

	require.Eventually(t, func() bool { return len(rlReporter.Payloads()) == 1 }, time.Second, 10*time.Millisecond)
	require.Empty(t, hmmReporter.Payloads(), "current request is on cluster; HMM reporter must not be selected just because the current context might happen to be HMM somewhere else")
	payload := rlReporter.Payloads()[0]
	assert.Equal(t, "rl", payload["strategy"], "the resolved turn's strategy must drive both the payload and the reporter")
	assert.Equal(t, "req-resolved-on-RL", payload["request_id"])
	assert.Equal(t, "claude-opus-4-7", payload["served_model"])
	assert.NotContains(t, payload, "training_conversation_delta", "training delta is suppressed for sequence-rated feedback (latest-turn slice is wrong for older turns)")
}

func TestService_RouterFeedbackCommand_SequenceRejectsHMMDeltaWithResolvedStrategy(t *testing.T) {
	// When an HMM-rated historical turn is being rated, the sidecar should
	// receive the rating + resolved-turn identifiers but no mis-paired delta.
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf -2 - too slow"}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	telem.seqResult = turnrecord.TelemetryTurnResult{
		RequestID:     "req-resolved-hmm",
		DecisionModel: "claude-opus-4-7",
		Strategy:      "hmm_embedding",
	}
	hmmReporter := &fakePolicyFeedbackRouter{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.StrategyHMMEmbedding)
	svc := newPinSvcWithTelemetry(fr, store, telem).
		WithRouterFeedbackStore(feedback).
		WithPolicyStrategy(policy.StrategySpec{
			Strategy:    router.StrategyHMMEmbedding,
			Router:      hmmReporter,
			Unavailable: router.ErrStrategyUnavailable,
		}).
		WithAvailableModels(map[string]struct{}{"claude-opus-4-7": {}})
	ctx = context.WithValue(ctx, requestcontext.PolicyTrainingAllowedContextKey{}, true)
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))))

	require.Eventually(t, func() bool { return len(hmmReporter.Payloads()) == 1 }, time.Second, 10*time.Millisecond)
	payload := hmmReporter.Payloads()[0]
	assert.Equal(t, "hmm_embedding", payload["strategy"])
	assert.Equal(t, "req-resolved-hmm", payload["request_id"])
	assert.NotContains(t, payload, "training_conversation_delta", "training delta would pair the resolved turn with the wrong conversation")
}

func TestService_RouterFeedbackCommand_NegativeOnePreservesTrainingDelta(t *testing.T) {
	// `/rf -1` is "rate the previous turn" — the latest assistant message
	// in env IS the rated turn, so the training-delta slice matches.
	body := []byte(`{
		"model":"claude-haiku-4-5",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"first request"},
			{"role":"assistant","content":"first response"},
			{"role":"user","content":"/rf -1 +"}
		]
	}`)
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	telem.seqResult = turnrecord.TelemetryTurnResult{RequestID: "req-prev", DecisionModel: "claude-haiku-4-5", Strategy: "hmm_embedding"}
	hmmReporter := &fakePolicyFeedbackRouter{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "cluster"}}
	svc := newPinSvcWithTelemetry(fr, store, telem).
		WithRouterFeedbackStore(feedback).
		WithPolicyStrategy(policy.StrategySpec{
			Strategy:    router.StrategyHMMEmbedding,
			Router:      hmmReporter,
			Unavailable: router.ErrStrategyUnavailable,
		}).
		WithAvailableModels(map[string]struct{}{"claude-haiku-4-5": {}})
	ctx := router.WithStrategy(authedCtx(uuid.NewString()), router.StrategyHMMEmbedding)
	ctx = context.WithValue(ctx, requestcontext.PolicyTrainingAllowedContextKey{}, true)
	require.NoError(t, svc.ProxyMessages(ctx, body, httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))))
	require.Eventually(t, func() bool { return len(hmmReporter.Payloads()) == 1 }, time.Second, 10*time.Millisecond)
	payload := hmmReporter.Payloads()[0]
	assert.Equal(t, "hmm_embedding", payload["strategy"])
	assert.Equal(t, "req-prev", payload["request_id"])
	delta, ok := payload["training_conversation_delta"].([]router.ConversationMessage)
	require.True(t, ok, "the rated turn is the latest assistant segment in env, so the delta must be present")
	require.Len(t, delta, 2)
	assert.Equal(t, "user", delta[0].Role)
	assert.Equal(t, "first request", delta[0].Text)
	assert.Equal(t, "assistant", delta[1].Role)
	assert.Equal(t, "first response", delta[1].Text)
}

func TestService_RouterFeedbackCommand_ClusterResolvedTurnSkipsPolicyFeedback(t *testing.T) {
	// The rated turn was served by cluster (no feedback reporter); crediting the active HMM reporter would pair its request_id with the wrong strategy.
	const body = `{
		"model":"claude-sonnet-4-6",
		"max_tokens":1024,
		"messages":[
			{"role":"user","content":"/rf -2 - wrong tier"}
		]
	}`
	store := newFakePinStore()
	feedback := &fakeFeedbackStore{}
	telem := newCaptureTelemetry()
	telem.seqResult = turnrecord.TelemetryTurnResult{
		RequestID:     "req-cluster-turn",
		DecisionModel: "claude-haiku-4-5",
		Strategy:      "cluster",
	}
	hmmReporter := &fakePolicyFeedbackRouter{}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-6", Reason: "cluster"}}
	ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.StrategyHMM)
	svc := newPinSvcWithTelemetry(fr, store, telem).
		WithRouterFeedbackStore(feedback).
		WithHMMRouter(hmmReporter)
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))))

	require.Len(t, feedback.events, 1, "durable feedback still persists")
	assert.Equal(t, "req-cluster-turn", feedback.events[0].RequestID)
	// Policy feedback must not fire: give the async path a moment, then confirm silence.
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, hmmReporter.Payloads(), "a cluster-resolved turn must not be credited to the active HMM reporter")
}

func repoOnlyFeedbackLinks(repo feedback.FeedbackRepository) *feedback.Links {
	return feedback.NewLinks(repo, nil, "", nil, time.Now)
}
