package proxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/subscriptions"
	"weave-os/router/internal/telemetry/turnrecord"
)

const earlyStopOpenAIHighModel = "gpt-5.4"

type earlyStopClaudeSeatLeaser struct {
	accountID string
	ownerID   string
	tier      auth.SubscriptionTier
}

func (l *earlyStopClaudeSeatLeaser) Lease(_ context.Context, _ auth.SubscriptionOwner, provider subscriptions.Provider, _ string) (subscriptions.Lease, bool, error) {
	if provider != subscriptions.ProviderClaude {
		return subscriptions.Lease{}, false, nil
	}
	return subscriptions.Lease{
		AccountID:   l.accountID,
		OwnerID:     l.ownerID,
		Tier:        l.tier,
		AccessToken: "sk-ant-oat01-managed-seat-token",
		State:       auth.SubscriptionAccountStateActive,
	}, true, nil
}

func (l *earlyStopClaudeSeatLeaser) Cooldown(context.Context, auth.SubscriptionOwner, subscriptions.Provider, string, time.Time) error {
	return nil
}

func (l *earlyStopClaudeSeatLeaser) Disable(context.Context, auth.SubscriptionOwner, subscriptions.Provider, string) error {
	return nil
}

type earlyStopBillingFixture struct {
	svc        *proxy.Service
	billing    *capturingBillingRepo
	telemetry  *captureTelemetry
	mu         sync.Mutex
	openaiBody func(w http.ResponseWriter, r *http.Request)
	anthroBody func(w http.ResponseWriter, r *http.Request)
}

func newEarlyStopBillingFixture(t *testing.T, redoModel, redoProvider string, byokFeeRate float64) *earlyStopBillingFixture {
	t.Helper()
	f := &earlyStopBillingFixture{
		billing:   &capturingBillingRepo{},
		telemetry: newCaptureTelemetry(),
	}
	f.anthroBody = func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, anthropicSSE(earlyStopLowModel, []string{textBlock("Fixed test a. Next I will fix b and c.")}, "end_turn"))
	}
	f.openaiBody = func(w http.ResponseWriter, r *http.Request) {
		writeEarlyStopOpenAISSE(w, r)
	}
	anthroSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		fn := f.anthroBody
		f.mu.Unlock()
		fn(w, r)
	}))
	openaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		fn := f.openaiBody
		f.mu.Unlock()
		fn(w, r)
	}))
	t.Cleanup(anthroSrv.Close)
	t.Cleanup(openaiSrv.Close)

	decision := router.Decision{
		Provider: providers.ProviderAnthropic,
		Model:    earlyStopLowModel,
		Metadata: &router.RoutingMetadata{
			PolicyGroup:     "cluster-3",
			CandidateModels: []string{earlyStopLowModel, redoModel},
			CandidateProviders: map[string]string{
				earlyStopLowModel: providers.ProviderAnthropic,
				redoModel:         redoProvider,
			},
		},
	}
	billingSvc := billing.NewService(f.billing)
	if byokFeeRate > 0 {
		billingSvc = billingSvc.WithByokFeeRate(byokFeeRate)
	}
	leaser := &earlyStopClaudeSeatLeaser{
		accountID: "seat-primary",
		ownerID:   "owner-primary",
		tier:      auth.SubscriptionTierPersonal,
	}
	clients := dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic: anthropic.NewClient("test-anthropic-key", anthroSrv.URL),
		providers.ProviderOpenAI:    openai.NewClient("test-openai-key", openaiSrv.URL),
	})
	f.svc = proxy.WithDeps(
		proxy.WithStrategyPorts(
			proxy.NewService(&fakeRouter{decision: decision}, clients, nil, newFakePinStore(), false, providers.ProviderAnthropic, earlyStopLowModel, f.telemetry),
			hmm.ServingPorts(),
		),
		proxy.Deps{Telemetry: proxy.TelemetryDeps{Billing: billingSvc}},
	).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderAnthropic: {},
			providers.ProviderOpenAI:    {},
		}).
		WithManagedSubscriptions(leaser).
		WithRetrySleep(noRetrySleep).
		WithEarlyStopRedo(flags.EarlyStopRedoOn)
	return f
}

func writeEarlyStopOpenAISSE(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if strings.HasSuffix(r.URL.Path, "/responses") {
		for _, chunk := range []string{
			`data: {"type":"response.created","response":{"id":"resp_redo","status":"in_progress","model":"gpt-5.4"}}` + "\n\n",
			`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"toolu_2","name":"Bash","arguments":""}}` + "\n\n",
			`data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"command\":\"ls\"}"}` + "\n\n",
			`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"toolu_2","name":"Bash","arguments":"{\"command\":\"ls\"}"}}` + "\n\n",
			`data: {"type":"response.completed","response":{"id":"resp_redo","status":"completed","model":"gpt-5.4","usage":{"input_tokens":1000,"output_tokens":250,"input_tokens_details":{"cached_tokens":800}}}}` + "\n\n",
		} {
			_, _ = io.WriteString(w, chunk)
		}
		return
	}
	for _, chunk := range []string{
		`data: {"id":"chat_redo","object":"chat.completion.chunk","created":1,"model":"gpt-5.4","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"toolu_2","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"ls\"}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"id":"chat_redo","object":"chat.completion.chunk","created":1,"model":"gpt-5.4","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1000,"completion_tokens":250,"prompt_tokens_details":{"cached_tokens":800}}}` + "\n\n",
		"data: [DONE]\n\n",
	} {
		_, _ = io.WriteString(w, chunk)
	}
}

func managedSeatEarlyStopCtx() context.Context {
	ctx := authedCtx("11111111-1111-1111-1111-111111111111")
	ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-early-stop")
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppClaudeCode})
	ctx = credentials.WithManagedSubscriptionUsage(ctx)
	ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{{
		ID:       "seat-primary",
		Provider: auth.SubscriptionProviderClaude,
		Tier:     auth.SubscriptionTierPersonal,
		Enabled:  true,
		State:    auth.SubscriptionAccountStateActive,
	}})
	return ctx
}

func waitTelemetryRow(t *testing.T, tel *captureTelemetry) turnrecord.InsertTelemetryParams {
	t.Helper()
	select {
	case <-tel.notify:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for telemetry row")
	}
	tel.mu.Lock()
	defer tel.mu.Unlock()
	require.Len(t, tel.rows, 1)
	return tel.rows[0]
}

func TestProxyMessages_EarlyStopRedo_ManagedSeatToPaidCreditsDebitsAndClearsSeatAttribution(t *testing.T) {
	f := newEarlyStopBillingFixture(t, earlyStopOpenAIHighModel, providers.ProviderOpenAI, 0)
	ctx := managedSeatEarlyStopCtx()

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, f.svc.ProxyMessages(ctx, []byte(earlyStopToolResultBody), rec, req))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, earlyStopOpenAIHighModel, rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, providers.ProviderOpenAI, rec.Header().Get(requestcontext.HeaderRouterProvider))

	debits := f.billing.recordedDebits()
	require.Len(t, debits, 1)
	// gpt-5.4 on openai: 200 uncached * $2.50/1M + 800 cached * $0.25/1M + 250 out * $15/1M = $0.00445 = 4450 micros.
	assert.Equal(t, int64(4450), debits[0].NotionalCostMicros)
	assert.Equal(t, int64(-4450), debits[0].DeltaUsdMicros, "paid early-stop redo after a managed seat primary must debit prepaid credits")
	assert.Equal(t, earlyStopOpenAIHighModel, debits[0].RouterModel)

	row := waitTelemetryRow(t, f.telemetry)
	assert.Equal(t, earlyStopOpenAIHighModel, row.DecisionModel)
	assert.Equal(t, providers.ProviderOpenAI, row.DecisionProvider)
	assert.Empty(t, row.SubscriptionAccountID, "paid redo must not attribute telemetry to the discarded managed seat")
	assert.Empty(t, row.SubscriptionOwnerID)
	assert.Empty(t, row.SubscriptionTier)
	assert.Empty(t, row.CredentialSource)

	usage, _ := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
	require.NotNil(t, usage)
	assert.False(t, usage.Served)
	assert.Empty(t, usage.SubscriptionAccountID)
}

func TestProxyMessages_EarlyStopRedo_ManagedSeatToBYOKChargesByokFee(t *testing.T) {
	f := newEarlyStopBillingFixture(t, earlyStopOpenAIHighModel, providers.ProviderOpenAI, 0.05)
	ctx := managedSeatEarlyStopCtx()
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{
		Provider:        providers.ProviderOpenAI,
		Plaintext:       []byte("sk-byok-early-stop-test-key"),
		FundingPriority: auth.FundingPriorityKeyFirst,
	}})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, f.svc.ProxyMessages(ctx, []byte(earlyStopToolResultBody), rec, req))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "funded by Claude subscription", "BYOK redo notice must not claim Claude subscription funding")
	debits := f.billing.recordedDebits()
	require.Len(t, debits, 1)
	assert.Equal(t, int64(0), debits[0].DeltaUsdMicros)
	assert.Equal(t, int64(4450), debits[0].NotionalCostMicros)
	assert.Equal(t, int64(-223), debits[0].FeeUsdMicros, "BYOK early-stop redo must charge the BYOK platform fee")

	row := waitTelemetryRow(t, f.telemetry)
	assert.Empty(t, row.SubscriptionAccountID)
	assert.Equal(t, requestcontext.SourceBYOK, row.CredentialSource)
}

func TestProxyMessages_EarlyStopRedo_FailedRedoPreservesManagedSeatAttribution(t *testing.T) {
	f := newEarlyStopBillingFixture(t, earlyStopOpenAIHighModel, providers.ProviderOpenAI, 0)
	f.openaiBody = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"bad"}}`)
	}
	ctx := managedSeatEarlyStopCtx()

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, f.svc.ProxyMessages(ctx, []byte(earlyStopToolResultBody), rec, req))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Next I will fix b and c")
	assert.Equal(t, earlyStopLowModel, rec.Header().Get(requestcontext.HeaderRouterModel))

	debits := f.billing.recordedDebits()
	require.Len(t, debits, 1)
	assert.Equal(t, int64(0), debits[0].DeltaUsdMicros, "fallback to withheld managed-seat response must remain subscription-free")
	assert.Equal(t, earlyStopLowModel, debits[0].RouterModel)

	row := waitTelemetryRow(t, f.telemetry)
	assert.Equal(t, earlyStopLowModel, row.DecisionModel)
	assert.Equal(t, providers.ProviderAnthropic, row.DecisionProvider)
	assert.Equal(t, "seat-primary", row.SubscriptionAccountID)
	assert.Equal(t, "owner-primary", row.SubscriptionOwnerID)
	assert.Equal(t, auth.SubscriptionTierPersonal, row.SubscriptionTier)
	assert.Equal(t, requestcontext.SourceSubscription, row.CredentialSource)
}

func TestProxyMessages_EarlyStopRedo_SubscriptionStateClearsWinnerProviderForRedoPricing(t *testing.T) {
	f := newEarlyStopBillingFixture(t, earlyStopOpenAIHighModel, providers.ProviderOpenAI, 0)
	ctx := managedSeatEarlyStopCtx()
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionStateModelsEnabledContextKey{}, true)
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{earlyStopLowModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{earlyStopOpenAIHighModel})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, f.svc.ProxyMessages(ctx, []byte(earlyStopToolResultBody), rec, req))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, earlyStopOpenAIHighModel, rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, providers.ProviderOpenAI, rec.Header().Get(requestcontext.HeaderRouterProvider))

	debits := f.billing.recordedDebits()
	require.Len(t, debits, 1)
	assert.Equal(t, int64(4450), debits[0].NotionalCostMicros, "redo must be priced against the redo provider binding and OpenAI cache basis, not stale primary provider")
	assert.Equal(t, int64(-4450), debits[0].DeltaUsdMicros)

	row := waitTelemetryRow(t, f.telemetry)
	assert.Equal(t, earlyStopOpenAIHighModel, row.DecisionModel)
	assert.Equal(t, providers.ProviderOpenAI, row.DecisionProvider, "FinalProvider must reflect the redo provider rather than stale SubscriptionStateWinnerProvider")
	assert.Empty(t, row.SubscriptionAccountID)
}

func TestProxyMessages_EarlyStopRedo_SubscriptionStateFailedRedoRestoresWinnerProvider(t *testing.T) {
	f := newEarlyStopBillingFixture(t, earlyStopOpenAIHighModel, providers.ProviderOpenAI, 0)
	f.openaiBody = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"bad"}}`)
	}
	ctx := managedSeatEarlyStopCtx()
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionStateModelsEnabledContextKey{}, true)
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{earlyStopLowModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{earlyStopOpenAIHighModel})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, f.svc.ProxyMessages(ctx, []byte(earlyStopToolResultBody), rec, req))

	require.Equal(t, http.StatusOK, rec.Code)
	debits := f.billing.recordedDebits()
	require.Len(t, debits, 1)
	assert.Equal(t, int64(0), debits[0].DeltaUsdMicros)

	row := waitTelemetryRow(t, f.telemetry)
	assert.Equal(t, earlyStopLowModel, row.DecisionModel)
	assert.Equal(t, providers.ProviderAnthropic, row.DecisionProvider)
	assert.Equal(t, "seat-primary", row.SubscriptionAccountID)
}

type cancelOnSubstringWriter struct {
	*httptest.ResponseRecorder
	needle string
	cancel context.CancelFunc
}

func (w *cancelOnSubstringWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(p)
	if w.cancel != nil && strings.Contains(w.Body.String(), w.needle) {
		cancel := w.cancel
		w.cancel = nil
		cancel()
	}
	return n, err
}

const committedSeatRedoText = "partial seat redo"

func configureCommittedAnthropicRedoCancel(f *earlyStopBillingFixture) {
	calls := 0
	f.anthroBody = func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			writeSSE(w, anthropicSSE(earlyStopLowModel, []string{textBlock("Fixed test a. Next I will fix b and c.")}, "end_turn"))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_redo\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\""+earlyStopHighModel+"\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":1000,\"output_tokens\":10}}}\n\n")
		_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\""+committedSeatRedoText+"\"}}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}
}

func configureCommittedOpenAIRedoCancel(f *earlyStopBillingFixture) {
	f.openaiBody = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, chunk := range []string{
			`data: {"type":"response.created","response":{"id":"resp_redo","status":"in_progress","model":"gpt-5.4"}}` + "\n\n",
			`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"toolu_2","name":"Bash","arguments":""}}` + "\n\n",
			`data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"command\":\"ls\"}"}` + "\n\n",
		} {
			_, _ = io.WriteString(w, chunk)
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}
}

func TestProxyMessages_EarlyStopRedo_CommittedErrorPreservesRedoFundingAttribution(t *testing.T) {
	t.Run("Weave-credit OpenAI redo after inbound Claude OAuth cancels mid-stream and clears subscription attribution", func(t *testing.T) {
		f := newEarlyStopBillingFixture(t, earlyStopOpenAIHighModel, providers.ProviderOpenAI, 0)
		ctx, cancel := context.WithCancel(managedSeatEarlyStopCtx())
		defer cancel()
		configureCommittedOpenAIRedoCancel(f)

		rec := &cancelOnSubstringWriter{ResponseRecorder: httptest.NewRecorder(), needle: `"Bash"`, cancel: cancel}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(""))
		req.Header.Set("Authorization", "Bearer sk-ant-oat01-inbound-primary-token")
		err := f.svc.ProxyMessages(ctx, []byte(earlyStopToolResultBody), rec, req)
		require.ErrorIs(t, err, context.Canceled)

		usage, _ := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
		require.NotNil(t, usage)
		assert.True(t, usage.Finished, "committed redo must finalize winning credentials even on mid-stream error")
		assert.False(t, usage.Served, "failed committed redo must not count as a successful managed seat winner")
		assert.Nil(t, usage.WinningCredentials, "Weave-credit OpenAI redo must clear inbound Claude OAuth winning credentials")

		row := waitTelemetryRow(t, f.telemetry)
		assert.Equal(t, earlyStopOpenAIHighModel, row.DecisionModel)
		assert.Equal(t, providers.ProviderOpenAI, row.DecisionProvider)
		assert.Empty(t, row.CredentialSource, "committed Weave-credit OpenAI redo must not inherit stale inbound Claude subscription source")
		assert.Empty(t, row.SubscriptionAccountID)
	})

	t.Run("BYOK OpenAI redo after managed Claude seat cancels mid-stream and preserves BYOK attribution", func(t *testing.T) {
		f := newEarlyStopBillingFixture(t, earlyStopOpenAIHighModel, providers.ProviderOpenAI, 0.05)
		ctx, cancel := context.WithCancel(managedSeatEarlyStopCtx())
		defer cancel()
		ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{
			Provider:        providers.ProviderOpenAI,
			Plaintext:       []byte("sk-byok-early-stop-test-key"),
			FundingPriority: auth.FundingPriorityKeyFirst,
		}})
		configureCommittedOpenAIRedoCancel(f)

		rec := &cancelOnSubstringWriter{ResponseRecorder: httptest.NewRecorder(), needle: `"Bash"`, cancel: cancel}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(""))
		err := f.svc.ProxyMessages(ctx, []byte(earlyStopToolResultBody), rec, req)
		require.ErrorIs(t, err, context.Canceled)

		usage, _ := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
		require.NotNil(t, usage)
		assert.True(t, usage.Finished)
		assert.False(t, usage.Served)
		require.NotNil(t, usage.WinningCredentials)
		assert.Equal(t, requestcontext.SourceBYOK, usage.WinningCredentials.Source)

		row := waitTelemetryRow(t, f.telemetry)
		assert.Equal(t, earlyStopOpenAIHighModel, row.DecisionModel)
		assert.Equal(t, providers.ProviderOpenAI, row.DecisionProvider)
		assert.Equal(t, requestcontext.SourceBYOK, row.CredentialSource)
		assert.Empty(t, row.SubscriptionAccountID)
	})
}

func TestProxyMessages_EarlyStopRedo_CommittedManagedSeatErrorDoesNotDebitCredits(t *testing.T) {
	f := newEarlyStopBillingFixture(t, earlyStopHighModel, providers.ProviderAnthropic, 0)
	ctx, cancel := context.WithCancel(managedSeatEarlyStopCtx())
	defer cancel()
	configureCommittedAnthropicRedoCancel(f)

	rec := &cancelOnSubstringWriter{ResponseRecorder: httptest.NewRecorder(), needle: committedSeatRedoText, cancel: cancel}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(""))
	err := f.svc.ProxyMessages(ctx, []byte(earlyStopToolResultBody), rec, req)
	require.ErrorIs(t, err, context.Canceled)

	usage, _ := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
	require.NotNil(t, usage)
	assert.True(t, usage.Finished)
	assert.False(t, usage.Served, "failed committed stream must not count as successful subscription winner")
	require.NotNil(t, usage.WinningCredentials)
	assert.True(t, usage.WinningCredentials.OAuth)

	debits := f.billing.recordedDebits()
	require.Len(t, debits, 1)
	assert.Zero(t, debits[0].DeltaUsdMicros, "abandoned managed-seat redo must not debit prepaid credits")

	row := waitTelemetryRow(t, f.telemetry)
	assert.Equal(t, requestcontext.SourceSubscription, row.CredentialSource)
	assert.Empty(t, row.SubscriptionAccountID)
}
