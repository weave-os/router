package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

const recoveryOpusModel = "claude-opus-5-5"

func TestTwoModelGatewayRecoveryReadmitsStruckSibling(t *testing.T) {
	primary := &failingClient{err: &providers.UpstreamErrorResponse{Status: http.StatusBadGateway}}
	sibling := &fakeClient{outcomes: []fakeOutcome{{writeBytes: []byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")}}}
	store := &rolePinStore{byRole: map[string]sessionpin.Pin{
		hmm.HistoryRole(roleForTier(catalog.TierFor(catalog.ModelGPT6Luna))): {
			Strategy: router.StrategyHMMEmbedding, DemotedModels: []string{catalog.ModelGPT6Luna, recoveryOpusModel},
		},
	}}
	decision := router.Decision{Provider: providers.ProviderOpenAIGateway, Model: catalog.ModelGPT6Luna, Metadata: &router.RoutingMetadata{
		RosterFailover:    true,
		RescueModels:      []string{catalog.ModelGPT6Luna},
		SidecarRescuePool: []string{recoveryOpusModel},
		CandidateModels:   []string{catalog.ModelGPT6Luna},
	}}
	svc := withHMMPorts(NewService(staticRouter{decision: decision}, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderOpenAIGateway: primary, providers.ProviderAnthropicGateway: sibling,
	}), nil, store, false, providers.ProviderAnthropic, recoveryOpusModel, nil)).
		WithRetrySleep(func(context.Context, time.Duration) error { return nil })
	svc.clock = func() time.Time { return rateLimitTestNow }
	body := []byte(`{"model":"gpt-6-luna","stream":true,"messages":[{"role":"user","content":"synthetic exhausted pool"}]}`)
	rec := httptest.NewRecorder()
	err := svc.ProxyMessages(twoModelGatewayContext(), body, rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil))
	assert.Equal(t, 3, primary.calls)
	assert.Equal(t, 1, sibling.calls)
	require.NoError(t, err, "after both strikes a precommit primary failure must still try the permitted sibling")
	assert.Equal(t, recoveryOpusModel, rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Contains(t, rec.Body.String(), "message_stop")
}

func TestTwoModelRecoveryOnlyLeasesOneExpiredArmPerRequest(t *testing.T) {
	cooldowns := map[string]time.Time{
		catalog.ModelGPT6Luna: rateLimitTestNow,
		recoveryOpusModel:     rateLimitTestNow,
	}
	store := &rolePinStore{byRole: map[string]sessionpin.Pin{
		hmm.HistoryRole(sessionpin.DefaultRole): {Strategy: router.StrategyHMMEmbedding, DemotionCooldowns: cooldowns},
	}}
	svc, _ := cooldownTurnLoopService(store, true)
	result := runDemotionTurnLoop(t, svc, context.Background())
	defer result.ReleaseCooldownProbes()

	require.Len(t, result.CooldownProbeReleases, 1, "one request must not lock both allowed models while selecting its probe")
	// Equal expiries tie-break by name, so the Opus arm is the probe.
	assert.Equal(t, map[string]time.Time{recoveryOpusModel: rateLimitTestNow}, result.CooldownProbes)
	assert.Equal(t, []string{catalog.ModelGPT6Luna}, result.SessionDemotedModels, "the expired arm this request did not lease stays out of the turn")
}

// An in-process lease is a safety net for stores without durable leases: a
// request that never released must not deny the arm forever.
func TestLocalRecoveryProbeLeaseExpires(t *testing.T) {
	svc, _ := cooldownTurnLoopService(&rolePinStore{byRole: map[string]sessionpin.Pin{}}, true)
	now := rateLimitTestNow
	svc.clock = func() time.Time { return now }
	key := nonZeroSessionKey()

	_, acquired := svc.recoveryProbes.Acquire(context.Background(), svc.pinStore, svc.clock.Now, key, recoveryOpusModel)
	require.True(t, acquired)
	_, acquired = svc.recoveryProbes.Acquire(context.Background(), svc.pinStore, svc.clock.Now, key, recoveryOpusModel)
	assert.False(t, acquired, "a live lease admits one probe")

	now = now.Add(routingpolicy.RecoveryProbeLeaseDuration)
	release, acquired := svc.recoveryProbes.Acquire(context.Background(), svc.pinStore, svc.clock.Now, key, recoveryOpusModel)
	require.True(t, acquired, "an abandoned lease frees after its safety duration")
	release()
	_, acquired = svc.recoveryProbes.Acquire(context.Background(), svc.pinStore, svc.clock.Now, key, recoveryOpusModel)
	assert.True(t, acquired, "a released lease frees immediately")
}

func TestRecoveryProbeLeaseCoversRequestDeadline(t *testing.T) {
	svc, _ := cooldownTurnLoopService(&rolePinStore{byRole: map[string]sessionpin.Pin{}}, true)

	assert.Equal(t, routingpolicy.RecoveryProbeLeaseDuration, routingpolicy.RecoveryProbeLeaseFor(context.Background(), svc.clock.Now()))

	ctx, cancel := context.WithDeadline(context.Background(), rateLimitTestNow.Add(30*time.Minute))
	defer cancel()
	assert.Equal(t, 31*time.Minute, routingpolicy.RecoveryProbeLeaseFor(ctx, svc.clock.Now()), "a longer request keeps its lease one minute past the deadline")

	short, cancelShort := context.WithDeadline(context.Background(), rateLimitTestNow.Add(time.Minute))
	defer cancelShort()
	assert.Equal(t, routingpolicy.RecoveryProbeLeaseDuration, routingpolicy.RecoveryProbeLeaseFor(short, svc.clock.Now()), "a short request keeps the safety duration")
}

type clearedCooldown struct {
	role, model string
	until       time.Time
}

// recoveryLeaseStore is rolePinStore with a durable-lease contract so the
// proxy takes the shared-lease path and reports recoveries to the store.
type recoveryLeaseStore struct {
	rolePinStore
	leaseFor  []time.Duration
	cleared   []clearedCooldown
	attempted []string
	denyAll   bool
}

func (s *recoveryLeaseStore) AcquireRecoveryProbe(_ context.Context, _ [sessionpin.SessionKeyLen]byte, model string, _ uuid.UUID, leaseFor time.Duration) (bool, error) {
	s.attempted = append(s.attempted, model)
	s.leaseFor = append(s.leaseFor, leaseFor)
	return !s.denyAll, nil
}

func (s *recoveryLeaseStore) ReleaseRecoveryProbe(context.Context, [sessionpin.SessionKeyLen]byte, string, uuid.UUID) error {
	return nil
}

func (s *recoveryLeaseStore) ClearDemotionCooldown(_ context.Context, _ [sessionpin.SessionKeyLen]byte, role, model string, observedUntil time.Time) error {
	s.cleared = append(s.cleared, clearedCooldown{role: role, model: model, until: observedUntil})
	return nil
}

var _ sessionpin.RecoveryProbeStore = (*recoveryLeaseStore)(nil)

// A durable lease is requested as a duration, never a worker-clock instant,
// and a probe that served cleanly lifts its cooldown from both rows the next
// turn merges, keyed to the expiry it observed.
func TestRecoveredProbeClearsCooldownFromBothRows(t *testing.T) {
	expired := rateLimitTestNow.Add(-time.Second)
	store := &recoveryLeaseStore{rolePinStore: rolePinStore{byRole: map[string]sessionpin.Pin{
		hmm.HistoryRole(sessionpin.DefaultRole): {Strategy: router.StrategyHMMEmbedding, DemotionCooldowns: map[string]time.Time{recoveryOpusModel: expired}},
	}}}
	svc, _ := cooldownTurnLoopService(store, true)
	result := runDemotionTurnLoop(t, svc, context.Background())
	result.ReleaseCooldownProbes()
	require.Equal(t, []time.Duration{routingpolicy.RecoveryProbeLeaseDuration}, store.leaseFor)
	require.Equal(t, map[string]time.Time{recoveryOpusModel: expired}, result.CooldownProbes)

	clearRecoveredCooldown(context.Background(), svc, result, freshTurnModel, nil)
	assert.Empty(t, store.cleared, "a turn served by another model recovers nothing")

	clearRecoveredCooldown(context.Background(), svc, result, recoveryOpusModel, &providers.UpstreamErrorResponse{Status: http.StatusBadGateway})
	assert.Empty(t, store.cleared, "a failed probe leaves the cooldown for the strike to rewrite")

	clearRecoveredCooldown(context.Background(), svc, result, recoveryOpusModel, nil)
	assert.Equal(t, []clearedCooldown{
		{role: sessionpin.DefaultRole, model: recoveryOpusModel, until: expired},
		{role: hmm.HistoryRole(sessionpin.DefaultRole), model: recoveryOpusModel, until: expired},
	}, store.cleared)
}

func TestRecoveryProbeLeaseDeniedModelsAreHardExcluded(t *testing.T) {
	cooldowns := map[string]time.Time{
		catalog.ModelGPT6Luna: rateLimitTestNow,
		recoveryOpusModel:     rateLimitTestNow,
	}
	store := &recoveryLeaseStore{
		rolePinStore: rolePinStore{byRole: map[string]sessionpin.Pin{
			hmm.HistoryRole(sessionpin.DefaultRole): {Strategy: router.StrategyHMMEmbedding, DemotionCooldowns: cooldowns},
		}},
		denyAll: true,
	}
	svc, scorer := cooldownTurnLoopService(store, true)
	result := runDemotionTurnLoop(t, svc, context.Background())

	assert.Empty(t, result.CooldownProbes)
	assert.ElementsMatch(t, []string{catalog.ModelGPT6Luna, recoveryOpusModel}, result.CooldownProbeDeniedModels)
	require.Len(t, scorer.requests, 1)
	for _, model := range []string{catalog.ModelGPT6Luna, recoveryOpusModel} {
		assert.Contains(t, scorer.requests[0].Candidates.ExcludedModels, model, "lease-denied models must not be restored by soft automatic-exclusion fallback")
	}
	ctx := context.WithValue(context.Background(), SessionCooldownProbeDeniedModelsContextKey{}, result.CooldownProbeDeniedModels)
	assert.Contains(t, svc.rescueExcludedModels(ctx), catalog.ModelGPT6Luna, "rescue must not readmit a model whose probe is leased elsewhere")
	assert.Contains(t, svc.rescueExcludedModels(ctx), recoveryOpusModel)
}

func TestRecoveryProbeSkipsHardExcludedExpiredModel(t *testing.T) {
	excludedModel := catalog.ModelGPT6Luna
	eligibleModel := recoveryOpusModel
	store := &recoveryLeaseStore{rolePinStore: rolePinStore{byRole: map[string]sessionpin.Pin{
		hmm.HistoryRole(sessionpin.DefaultRole): {Strategy: router.StrategyHMMEmbedding, DemotionCooldowns: map[string]time.Time{
			excludedModel: rateLimitTestNow.Add(-time.Minute),
			eligibleModel: rateLimitTestNow,
		}},
	}}}
	svc, _ := cooldownTurnLoopService(store, true)
	ctx := context.WithValue(context.Background(), requestcontext.InstallationExcludedModelsContextKey{}, []string{excludedModel})
	result := runDemotionTurnLoop(t, svc, ctx)
	defer result.ReleaseCooldownProbes()

	assert.Equal(t, []string{eligibleModel}, store.attempted, "an ineligible old cooldown must not consume the only probe slot")
	assert.Equal(t, map[string]time.Time{eligibleModel: rateLimitTestNow}, result.CooldownProbes)
	assert.NotContains(t, result.SessionDemotedModels, eligibleModel)
}

func TestRecoveryProbeSkipsModelWithoutEligibleProviderBinding(t *testing.T) {
	store := &recoveryLeaseStore{rolePinStore: rolePinStore{byRole: map[string]sessionpin.Pin{
		hmm.HistoryRole(sessionpin.DefaultRole): {Strategy: router.StrategyHMMEmbedding, DemotionCooldowns: map[string]time.Time{
			recoveryOpusModel: rateLimitTestNow.Add(-time.Minute),
		}},
	}}}
	svc, _ := cooldownTurnLoopService(store, true)
	env, features := demotionTurnLoopEnv(t)
	result, err := svc.runTurnLoop(context.Background(), env, features, testTurnRequest(context.Background(), "api-key", uuid.New()), "", http.Header{}, router.Request{
		RequestedModel:       features.Model,
		EnabledProviders:     map[string]struct{}{providers.ProviderOpenAI: {}},
		EstimatedInputTokens: features.Tokens,
		HasTools:             features.HasTools,
		ConversationMessages: conversationMessagesForRouting(env),
	})

	require.NoError(t, err)
	defer result.ReleaseCooldownProbes()

	assert.Empty(t, store.attempted, "a model with no binding for this request must not consume the recovery lease")
	assert.Empty(t, result.CooldownProbes)
}

func twoModelGatewayContext() context.Context {
	ctx := rescuedFailureCtx()
	ctx = context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, []string{catalog.ModelGPT6Luna, recoveryOpusModel})
	return context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("synthetic-key"), ModelAliases: map[string]string{catalog.ModelGPT6Luna: catalog.ModelGPT6Luna}},
		{Provider: providers.ProviderAnthropicGateway, Plaintext: []byte("synthetic-key"), ModelAliases: map[string]string{recoveryOpusModel: recoveryOpusModel}},
	})
}

func TestTwoModelGatewayRecoveryRetriesThenRecordsWithdrawal(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		status    int
		transient bool
		cooldown  bool
		reason    sessionpin.DemotionReason
	}{
		{name: "502 gets bounded cooldown", status: http.StatusBadGateway, transient: true, cooldown: true, reason: sessionpin.DemotionReasonTransientFailure},
		{name: "429 flag off remains permanent", status: http.StatusTooManyRequests, reason: sessionpin.DemotionReasonRescuedFailure},
		{name: "429 flag on has bounded cooldown", status: http.StatusTooManyRequests, transient: true, cooldown: true, reason: sessionpin.DemotionReasonRateLimited},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			store := &cooldownStubPinStore{}
			primary := &failingClient{err: &providers.UpstreamErrorResponse{Status: scenario.status}}
			sibling := &fakeClient{outcomes: []fakeOutcome{{writeBytes: []byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"synthetic\",\"model\":\"" + recoveryOpusModel + "\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")}}}
			decision := router.Decision{Provider: providers.ProviderOpenAIGateway, Model: catalog.ModelGPT6Luna, Metadata: &router.RoutingMetadata{
				RosterFailover:  true,
				RescueModels:    []string{catalog.ModelGPT6Luna, recoveryOpusModel},
				CandidateModels: []string{catalog.ModelGPT6Luna, recoveryOpusModel},
			}}
			svc := withHMMPorts(NewService(staticRouter{decision: decision}, dispatch.NewClients(map[string]providers.Client{
				providers.ProviderOpenAIGateway:    primary,
				providers.ProviderAnthropicGateway: sibling,
			}), nil, store, false, providers.ProviderAnthropic, recoveryOpusModel, nil)).
				WithRescuedFailureArmDemotion(true).WithTransientRateLimit(scenario.transient, 45)
			now := rateLimitTestNow
			svc.clock = func() time.Time { return now }
			var retryWaits []time.Duration
			svc.WithRetrySleep(func(_ context.Context, wait time.Duration) error {
				retryWaits = append(retryWaits, wait)
				now = now.Add(wait)
				return nil
			})
			rec := httptest.NewRecorder()
			body := []byte(`{"model":"gpt-6-luna","stream":true,"messages":[{"role":"user","content":"synthetic recovery check"}]}`)
			err := svc.ProxyMessages(twoModelGatewayContext(), body, rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil))
			require.NoError(t, err)
			assert.Equal(t, 3, primary.calls)
			assert.Equal(t, 1, sibling.calls)
			assert.Len(t, retryWaits, 2)
			assert.Equal(t, recoveryOpusModel, rec.Header().Get(requestcontext.HeaderRouterModel))
			assert.Contains(t, rec.Body.String(), "message_stop")
			if scenario.cooldown {
				assert.Empty(t, store.demotions)
				require.Len(t, store.cooldowns, 2)
				for _, withdrawal := range store.cooldowns {
					assert.Equal(t, catalog.ModelGPT6Luna, withdrawal.model)
					assert.Equal(t, now.Add(45*time.Second), withdrawal.until)
					assert.Equal(t, scenario.reason, withdrawal.reason)
				}
			} else {
				assert.Empty(t, store.cooldowns)
				require.Len(t, store.demotions, 2)
				for _, withdrawal := range store.demotions {
					assert.Equal(t, catalog.ModelGPT6Luna, withdrawal.model)
					assert.Equal(t, sessionpin.DemotionReasonRescuedFailure, withdrawal.reason)
				}
			}
		})
	}
}

// A fixed expiry must survive history refreshes. Captured writes test the Go
// writer contract; this deliberately does not reimplement SQL merge semantics.
func TestTwoModelRecoveryHMMRefreshDoesNotRewriteCooldown(t *testing.T) {
	until := rateLimitTestNow.Add(45 * time.Second)
	store := &rolePinStore{byRole: map[string]sessionpin.Pin{
		hmm.HistoryRole(sessionpin.DefaultRole): coolingPin(map[string]time.Time{demotedPinModel: until}),
	}}
	svc, scorer := cooldownTurnLoopService(store, true)
	now := rateLimitTestNow
	svc.clock = func() time.Time { return now }
	res := routingpolicy.TurnRoute{InstallationID: uuid.New(), SessionKey: nonZeroSessionKey(), PinRole: sessionpin.DefaultRole,
		Decision: router.Decision{Provider: providers.ProviderAnthropic, Model: freshTurnModel, Reason: hmm.HistoryReason}}
	for step := 0; step <= 96; step++ {
		now = rateLimitTestNow.Add(time.Duration(step) * 30 * time.Minute)
		svc.recordSwitchHistory(context.Background(), res, switchHistoryRecord(res, sessionpin.Usage{ServedModel: freshTurnModel, ServedProvider: providers.ProviderAnthropic}))
		turn := runDemotionTurnLoop(t, svc, context.Background())
		turn.ReleaseCooldownProbes()
		if step == 0 {
			assert.Contains(t, turn.SessionDemotedModels, demotedPinModel)
		} else {
			assert.NotContains(t, turn.SessionDemotedModels, demotedPinModel)
			assert.NotContains(t, scorer.requests[len(scorer.requests)-1].Candidates.AutomaticExcludedModels, demotedPinModel)
		}
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, write := range store.upserts {
		assert.Empty(t, write.DemotionCooldowns, "history/pin refresh must not emit a new cooldown")
		assert.Empty(t, write.DemotedModels, "history/pin refresh must not manufacture a permanent strike")
	}
}
