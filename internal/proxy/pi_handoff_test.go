package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/translate"
)

const handoffTestBody = `{"model":"claude-sonnet-4-6","max_tokens":1024,"stream":false,"metadata":{"user_id":"pi:handoff-test"},"messages":[{"role":"user","content":"Implement the parser and verify its behavior."}]}`

func handoffTestService() (*Service, *captureTestRouter, *captureTestProvider, context.Context) {
	classifier := &captureTestRouter{decision: router.Decision{
		Model: "claude-opus-4-7", Provider: providers.ProviderAnthropic,
		Metadata: &router.RoutingMetadata{PolicyGroup: "high", AuthoritativePerTurnSelection: true},
	}}
	upstream := &captureTestProvider{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}), nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithPiHandoffSecret(strings.Repeat("test-secret-", 4)).
		WithPolicyStrategy(policy.StrategySpec{Strategy: router.StrategyHMM, Router: classifier, Capabilities: policy.Capabilities{AuthoritativePerTurnSelection: true}})
	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, "handoff-test-key")
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, uuid.NewString())
	return svc, classifier, upstream, router.WithStrategy(ctx, router.StrategyHMM)
}

func prepareTestHandoff(t *testing.T, svc *Service, ctx context.Context) preparedHandoff {
	t.Helper()
	recorder := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(conversation.WithHandoffPreparation(ctx), []byte(handoffTestBody), recorder, httptest.NewRequestWithContext(ctx, "POST", "/v1/route/handoff", nil)))
	var prepared preparedHandoff
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &prepared), recorder.Body.String())
	require.NotEmpty(t, prepared.Token)
	require.NotEmpty(t, prepared.SessionToken)
	return prepared
}

func TestPiHandoffPreparationDoesNotDispatchAndContinuationDoesNotReclassify(t *testing.T) {
	svc, classifier, upstream, ctx := handoffTestService()
	prepared := prepareTestHandoff(t, svc, ctx)
	require.Empty(t, upstream.body)
	require.Equal(t, 1, classifier.calls)
	require.Equal(t, "high", prepared.Complexity)
	classifier.decision.Model = "claude-haiku-4-5"
	body, err := sjson.Set(handoffTestBody, "messages.0.content", "Compacted parser context; implement the remaining checks.")
	require.NoError(t, err)
	body, err = sjson.Set(body, conversation.PiHandoffField, prepared.Token)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), recorder, httptest.NewRequestWithContext(t.Context(), "POST", "/v1/messages", nil)))
	require.Equal(t, 1, classifier.calls)
	require.Equal(t, prepared.Model, gjson.GetBytes(upstream.body, "model").String())
	require.False(t, gjson.GetBytes(upstream.body, conversation.PiHandoffField).Exists())
	require.Contains(t, string(upstream.body), "Compacted parser context")
}

func TestPiHandoffRejectsTamperingIdentityAndExpiration(t *testing.T) {
	svc, _, upstream, ctx := handoffTestService()
	prepared := prepareTestHandoff(t, svc, ctx)
	body, err := sjson.Set(handoffTestBody, conversation.PiHandoffField, prepared.Token)
	require.NoError(t, err)
	for _, test := range []struct {
		name  string
		ctx   context.Context
		token string
	}{
		{"other-key", context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "another-key"), prepared.Token},
		{"other-installation", context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, uuid.NewString()), prepared.Token},
		{"tampered", ctx, prepared.Token + "invalid"},
	} {
		t.Run(test.name, func(t *testing.T) {
			altered, err := sjson.Set(body, conversation.PiHandoffField, test.token)
			require.NoError(t, err)
			_, _, err = svc.parseHandoff(test.ctx, []byte(altered))
			require.ErrorIs(t, err, conversation.ErrHandoffInvalid)
		})
	}
	parsed, _, err := svc.parseHandoff(ctx, []byte(body))
	require.NoError(t, err)
	claims := conversation.HandoffFromContext(parsed)
	claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(svc.lifecycle.PiHandoff(nil).Secret)
	require.NoError(t, err)
	body, err = sjson.Set(body, conversation.PiHandoffField, expired)
	require.NoError(t, err)
	_, _, err = svc.parseHandoff(ctx, []byte(body))
	require.ErrorIs(t, err, conversation.ErrHandoffInvalid)
	require.Empty(t, upstream.body)
}

func TestPiHandoffRevalidatesSessionConfigurationAndEligibility(t *testing.T) {
	svc, _, _, ctx := handoffTestService()
	prepared := prepareTestHandoff(t, svc, ctx)
	body, err := sjson.Set(handoffTestBody, conversation.PiHandoffField, prepared.Token)
	require.NoError(t, err)
	parsed, clean, err := svc.parseHandoff(ctx, []byte(body))
	require.NoError(t, err)
	env, err := translate.ParseAnthropic(clean)
	require.NoError(t, err)
	_, _, _, req, err := svc.anthropicRoutingRequest(parsed, router.EndpointAnthropicMessages, clean, nil, "handoff-test")
	require.NoError(t, err)
	_, err = svc.resumeHandoff(parsed, router.StrategyFromContext(parsed), env, req, false)
	require.NoError(t, err)
	for _, mutation := range []struct {
		name  string
		apply func(*router.Request)
	}{
		{"tools", func(r *router.Request) { r.ToolConfigurationSHA256 = "changed" }},
		{"reasoning", func(r *router.Request) { r.ReasoningConfigurationSHA256 = "changed" }},
		{"model", func(r *router.Request) { r.RequestedModel = "claude-haiku-4-5" }},
		{"excluded", func(r *router.Request) { r.Candidates.ExcludedModels = map[string]struct{}{prepared.Model: {}} }},
		{"provider", func(r *router.Request) { r.EnabledProviders = map[string]struct{}{} }},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			changed := req
			mutation.apply(&changed)
			_, err := svc.resumeHandoff(parsed, router.StrategyFromContext(parsed), env, changed, false)
			require.ErrorIs(t, err, conversation.ErrHandoffInvalid)
		})
	}
	otherSession, err := translate.ParseAnthropic([]byte(strings.ReplaceAll(string(clean), "handoff-test", "other-session")))
	require.NoError(t, err)
	_, err = svc.resumeHandoff(parsed, router.StrategyFromContext(parsed), otherSession, req, false)
	require.ErrorIs(t, err, conversation.ErrHandoffInvalid)
}

func TestPiHandoffDisabledAndUtilityTurnsDoNotDispatch(t *testing.T) {
	svc, classifier, upstream, ctx := handoffTestService()
	for _, prompt := range []string{"/force-model claude-opus-4-7", "/unforce-model"} {
		body, err := sjson.Set(handoffTestBody, "messages.0.content", prompt)
		require.NoError(t, err)
		recorder := httptest.NewRecorder()
		require.NoError(t, svc.ProxyMessages(conversation.WithHandoffPreparation(ctx), []byte(body), recorder, httptest.NewRequestWithContext(t.Context(), "POST", "/v1/route/handoff", nil)))
		require.True(t, gjson.GetBytes(recorder.Body.Bytes(), "bypass").Bool())
	}
	svc.lifecycle.SetPiHandoffSecret(nil)
	err := svc.ProxyMessages(conversation.WithHandoffPreparation(ctx), []byte(handoffTestBody), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "POST", "/v1/route/handoff", nil))
	require.ErrorIs(t, err, conversation.ErrHandoffUnavailable)
	require.Zero(t, classifier.calls)
	require.Empty(t, upstream.body)
}

func TestPiHandoffSummaryUsesPreviousModelWithoutReclassifyingOrWritingUsageToItsPin(t *testing.T) {
	svc, classifier, upstream, ctx := handoffTestService()
	store := newStubPinStore()
	store.getFound = true
	store.getPin = sessionpin.Pin{
		Model: "claude-sonnet-4-6", Provider: providers.ProviderAnthropic,
		Reason: "hmm_policy", PolicyGroup: "low", PinnedUntil: time.Now().Add(time.Hour),
		LastServedModel: "claude-sonnet-4-6:high", LastTurnEndedAt: time.Now().Add(-time.Minute),
	}
	svc.pinStore = store
	prepared := prepareTestHandoff(t, svc, ctx)
	require.NotEmpty(t, prepared.SummaryToken)
	pinWrites := len(store.upserts)
	body, err := sjson.Set(handoffTestBody, conversation.PiHandoffField, prepared.SummaryToken)
	require.NoError(t, err)
	parsed, _, err := svc.parseHandoff(ctx, []byte(body))
	require.NoError(t, err)
	require.Equal(t, inference.PurposeClientCompaction, conversation.HandoffFromContext(parsed).Route.Purpose)
	require.Equal(t, policy.OverrideSourceSession, conversation.HandoffFromContext(parsed).Route.Origin)
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "POST", "/v1/messages", nil)))
	require.Equal(t, "claude-sonnet-4-6", gjson.GetBytes(upstream.body, "model").String())
	require.Equal(t, 1, classifier.calls)
	require.Len(t, store.upserts, pinWrites)
	require.Zero(t, store.usageHits)
}

func TestPiHandoffRecordsEscalationOutcomeOnlyAfterContinuation(t *testing.T) {
	store := newEscalationTestStore()
	observer := &escalationTestObserver{}
	upstream := &captureTestProvider{}
	svc := newEscalationCompletionService(store, observer, map[string]providers.Client{providers.ProviderAnthropic: upstream}).
		WithPiHandoffSecret(strings.Repeat("test-secret-", 4))
	ctx := escalationCompletionContext()
	prepared := prepareTestHandoff(t, svc, ctx)
	require.Len(t, observer.requests, 1)
	require.Empty(t, upstream.body)
	require.Len(t, store.sessions, 1)
	for _, session := range store.sessions {
		require.Nil(t, session.PreviousOutcome, "preparation has no inference outcome")
	}
	body, err := sjson.Set(handoffTestBody, conversation.PiHandoffField, prepared.Token)
	require.NoError(t, err)
	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "POST", "/v1/messages", nil)))
	require.Len(t, observer.requests, 1)
	for _, session := range store.sessions {
		require.NotNil(t, session.PreviousOutcome)
		require.False(t, session.PreviousOutcome.IsError)
	}
}

func TestPiHandoffRejectsConcurrentForceAndCrossSessionCommandsBeforeMutation(t *testing.T) {
	svc, _, upstream, ctx := handoffTestService()
	prepared := prepareTestHandoff(t, svc, ctx)
	body, err := sjson.Set(handoffTestBody, conversation.PiHandoffField, prepared.Token)
	require.NoError(t, err)
	store := newStubPinStore()
	store.getFound = true
	store.getPin = sessionpin.Pin{Model: "claude-haiku-4-5", Provider: providers.ProviderAnthropic, Reason: translate.ReasonUserForceModel, PinnedUntil: time.Now().Add(time.Hour)}
	svc.pinStore = store
	err = svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "POST", "/v1/messages", nil))
	require.ErrorIs(t, err, conversation.ErrHandoffInvalid)
	for _, prompt := range []string{"/force-model claude-opus-4-7", "/unforce-model"} {
		changed, err := sjson.Set(body, "messages.0.content", prompt)
		require.NoError(t, err)
		err = svc.ProxyMessages(ctx, []byte(changed), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "POST", "/v1/messages", nil))
		require.ErrorIs(t, err, conversation.ErrHandoffInvalid)
	}
	require.Empty(t, upstream.body)
	require.Empty(t, store.upserts)
}

func TestForceParentDoesNotRejectChildHandoff(t *testing.T) {
	svc, _, _, ctx := handoffTestService()
	svc.pinStore = newForceModelMapStore()
	prepared := prepareTestHandoff(t, svc, ctx)
	body, err := sjson.Set(handoffTestBody, conversation.PiHandoffField, prepared.Token)
	require.NoError(t, err)
	parsed, clean, err := svc.parseHandoff(ctx, []byte(body))
	require.NoError(t, err)
	env, err := translate.ParseAnthropic(clean)
	require.NoError(t, err)
	_, _, _, req, err := svc.anthropicRoutingRequest(parsed, router.EndpointAnthropicMessages, clean, nil, "handoff-test")
	require.NoError(t, err)
	claims := conversation.HandoffFromContext(parsed)
	apiKeyID, _ := parsed.Value(requestcontext.APIKeyIDContextKey{}).(string)
	installationID := claims.Route.InstallationID
	controlKey := deriveForceModelSessionKeyForRequest(parsed, env, apiKeyID, claims.Route.SessionKey)
	_, _, err = (forceModelCommands{s: svc}).apply(parsed, router.StrategyFromContext(parsed), translate.ForceModelResult{Model: "opus", ParentOnly: true}, installationID, claims.Route.SessionKey, controlKey)
	require.NoError(t, err)
	_, err = svc.resumeHandoff(parsed, router.StrategyFromContext(parsed), env, req, true)
	require.NoError(t, err, "parent-only force must preserve a child's prepared continuation")
	_, err = svc.resumeHandoff(parsed, router.StrategyFromContext(parsed), env, req, false)
	require.ErrorIs(t, err, conversation.ErrHandoffInvalid, "the force still invalidates a parent continuation")
}

type blockingHandoffRouter struct {
	calls int
}

func (r *blockingHandoffRouter) Route(ctx context.Context, _ router.Request) (router.Decision, error) {
	r.calls++
	<-ctx.Done()
	return router.Decision{}, ctx.Err()
}

func newHandoffPreparationService(classifier router.Router) (*Service, *captureTestProvider, context.Context) {
	upstream := &captureTestProvider{}
	svc := withHMMPorts(NewService(nil, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}), nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil)).
		WithPiHandoffSecret(strings.Repeat("test-secret-", 4)).
		WithPolicyStrategy(policy.StrategySpec{Strategy: router.StrategyHMM, Router: classifier, Capabilities: policy.Capabilities{AuthoritativePerTurnSelection: true}})
	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, "handoff-test-key")
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, uuid.NewString())
	return svc, upstream, router.WithStrategy(ctx, router.StrategyHMM)
}

func TestPiHandoffPreparationDeadlineReturnsBypass(t *testing.T) {
	classifier := &blockingHandoffRouter{}
	svc, upstream, ctx := newHandoffPreparationService(classifier)
	ctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	recorder := httptest.NewRecorder()
	started := time.Now()
	err := svc.ProxyMessages(conversation.WithHandoffPreparation(ctx), []byte(handoffTestBody), recorder, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/route/handoff", nil))
	elapsed := time.Since(started)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.JSONEq(t, `{"bypass":true}`, recorder.Body.String())
	require.Empty(t, upstream.body)
	require.Equal(t, 1, classifier.calls)
	require.Less(t, elapsed, time.Second)
}

func TestHandoffPreparationTimeoutFitsClientAbort(t *testing.T) {
	const piClientHandoffAbort = 30 * time.Second
	require.Equal(t, 5*time.Second, defaultHandoffPreparationTimeout)
	require.Less(t, defaultHandoffPreparationTimeout, piClientHandoffAbort)
}

func TestPiHandoffPreparationServerDeadlineBypassesWithoutCallerDeadline(t *testing.T) {
	previous := handoffPreparationTimeout
	handoffPreparationTimeout = 40 * time.Millisecond
	t.Cleanup(func() { handoffPreparationTimeout = previous })

	classifier := &deadlineHandoffRouter{}
	svc, upstream, ctx := newHandoffPreparationService(classifier)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	recorder := httptest.NewRecorder()
	started := time.Now()
	err := svc.ProxyMessages(conversation.WithHandoffPreparation(ctx), []byte(handoffTestBody), recorder, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/route/handoff", nil))
	elapsed := time.Since(started)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.JSONEq(t, `{"bypass":true}`, recorder.Body.String())
	require.Empty(t, upstream.body)
	require.Equal(t, 1, classifier.calls)
	require.True(t, classifier.hasDeadline)
	require.Less(t, classifier.remaining, 500*time.Millisecond)
	require.Less(t, elapsed, time.Second)
}

func TestPiHandoffPreparationWithinDeadlineStillReserves(t *testing.T) {
	previous := handoffPreparationTimeout
	handoffPreparationTimeout = 2 * time.Second
	t.Cleanup(func() { handoffPreparationTimeout = previous })

	svc, classifier, upstream, ctx := handoffTestService()
	prepared := prepareTestHandoff(t, svc, ctx)
	require.False(t, prepared.Bypass)
	require.NotEmpty(t, prepared.Token)
	require.Equal(t, 1, classifier.calls)
	require.Empty(t, upstream.body)
}

func TestPiHandoffPreparationErrorStaysFailClosed(t *testing.T) {
	routeErr := errors.New("scorer unavailable")
	svc, upstream, ctx := newHandoffPreparationService(errHandoffRouter{err: routeErr})
	recorder := httptest.NewRecorder()
	err := svc.ProxyMessages(conversation.WithHandoffPreparation(ctx), []byte(handoffTestBody), recorder, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/route/handoff", nil))
	require.ErrorIs(t, err, routeErr)
	require.Empty(t, recorder.Body.String())
	require.Empty(t, upstream.body)
}

func TestPiHandoffPreparationCancelDoesNotBypass(t *testing.T) {
	svc, upstream, ctx := newHandoffPreparationService(&blockingHandoffRouter{})
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	recorder := httptest.NewRecorder()
	err := svc.ProxyMessages(conversation.WithHandoffPreparation(ctx), []byte(handoffTestBody), recorder, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/route/handoff", nil))
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, recorder.Body.String())
	require.Empty(t, upstream.body)
}

type deadlineHandoffRouter struct {
	calls       int
	hasDeadline bool
	remaining   time.Duration
}

func (r *deadlineHandoffRouter) Route(ctx context.Context, _ router.Request) (router.Decision, error) {
	r.calls++
	if deadline, ok := ctx.Deadline(); ok {
		r.hasDeadline = true
		r.remaining = time.Until(deadline)
	}
	<-ctx.Done()
	return router.Decision{}, ctx.Err()
}

type errHandoffRouter struct {
	err error
}

func (r errHandoffRouter) Route(context.Context, router.Request) (router.Decision, error) {
	return router.Decision{}, r.err
}
