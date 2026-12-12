package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidwall/gjson"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/subscriptions"
)

const (
	stateClaudeModel = "claude-opus-4-8"
	stateCodexModel  = "gpt-5.6-sol"
	statePaidModel   = "deepseek/deepseek-v4-flash"
)

type stateModelRouter struct{}

func (stateModelRouter) Route(_ context.Context, req router.Request) (router.Decision, error) {
	resolver := policy.NewResolver(candidates.ModelSet([]string{stateClaudeModel, stateCodexModel, statePaidModel}), nil, func(model catalog.Model) string { return model.ID }, policy.ProviderPolicy{})
	eligible := candidates.ModelSet(resolver.Resolve(req).CandidateModels())
	for _, model := range append(slices.Clone(req.PreferredModels), stateClaudeModel, stateCodexModel, statePaidModel) {
		if _, admitted := eligible[model]; admitted {
			entry, _ := catalog.ByID(model)
			for _, binding := range entry.Providers {
				if _, enabled := req.EnabledProviders[binding.Provider]; enabled {
					return router.Decision{Model: model, Provider: binding.Provider}, nil
				}
			}
		}
	}
	return router.Decision{}, router.ErrAllowlistEmptiesPool
}

type stateModelLeaser struct {
	scriptedSubscriptionLeaser
	activeProviders map[subscriptions.Provider]bool
}

func (l *stateModelLeaser) Lease(_ context.Context, owner auth.SubscriptionOwner, provider subscriptions.Provider, _ string) (subscriptions.Lease, bool, error) {
	account := "synthetic-" + string(provider)
	for _, excluded := range owner.ExcludedAccountIDs {
		if excluded == account {
			return subscriptions.Lease{}, true, subscriptions.ErrNoAvailableAccount
		}
	}
	if !l.activeProviders[provider] {
		return subscriptions.Lease{}, true, subscriptions.ErrNoAvailableAccount
	}
	return subscriptions.Lease{AccountID: account, AccessToken: "synthetic-token", ProviderAccount: "synthetic-workspace", OwnerID: "synthetic-owner"}, true, nil
}

func TestSubscriptionStateModelsFundingOrder(t *testing.T) {
	for _, scenario := range []struct {
		name                                                                                                                                                                                    string
		claude, codex, emptyPaid, depleted, liveReject, committedFailure, forced, forcedPin, forceWithRequestSubset, demoteClaude, cooldownClaude, claudeOnlyActive, readmitClaude, rejectCodex bool
		paidSetIncludesClaude, claudeOnCredits                                                                                                                                                  bool
		utilityTarget, passthroughTarget                                                                                                                                                        bool
		want                                                                                                                                                                                    string
		wantErr                                                                                                                                                                                 bool
	}{
		{name: "Claude included before paid", claude: true, codex: true, want: stateClaudeModel},
		{name: "Claude exhausted uses active Codex", codex: true, want: stateCodexModel},
		{name: "both exhausted use cheap paid set", want: statePaidModel},
		{name: "unavailable Claude without quota snapshot pays its paid target on credits", paidSetIncludesClaude: true, claudeOnCredits: true, want: stateClaudeModel},
		{name: "live Claude exhaustion rotates to Codex", claude: true, codex: true, liveReject: true, want: stateCodexModel},
		{name: "live exhaustion uses cheap paid set", claude: true, liveReject: true, want: statePaidModel},
		{name: "empty exhausted set refuses paid", emptyPaid: true, wantErr: true},
		{name: "explicit force cannot buy an active-only model", forced: true, wantErr: true},
		{name: "explicit force still uses included capacity", forced: true, claude: true, want: stateClaudeModel},
		{name: "readmitted force pin survives state request rebuild", forcedPin: true, forceWithRequestSubset: true, claude: true, want: stateClaudeModel},
		{name: "force model overrides request subset", forced: true, forceWithRequestSubset: true, claude: true, want: stateClaudeModel},
		{name: "utility target follows subscription state model sets", utilityTarget: true, claude: true, want: stateClaudeModel},
		{name: "passthrough target follows exhausted funding set", passthroughTarget: true, claude: true, codex: true, want: statePaidModel},
		{name: "session-demoted Claude selects healthy Codex", claude: true, codex: true, demoteClaude: true, want: stateCodexModel},
		{name: "turn-struck Claude rescues failed Codex", claude: true, codex: true, demoteClaude: true, readmitClaude: true, rejectCodex: true, depleted: true, want: stateClaudeModel},
		{name: "session-cooling Claude selects healthy Codex", claude: true, codex: true, cooldownClaude: true, want: stateCodexModel},
		{name: "depleted credits still serve Codex", codex: true, depleted: true, want: stateCodexModel},
		{name: "depleted credits prohibit cheap paid fallback", depleted: true, wantErr: true},
		{name: "included model outside active set rescues failed active model", claude: true, codex: true, liveReject: true, claudeOnlyActive: true, want: stateCodexModel},
		{name: "committed subscription failure never replays", claude: true, committedFailure: true, wantErr: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			claude := &fakeClient{name: providers.ProviderAnthropic, outcomes: []fakeOutcome{{writeBytes: []byte("included Claude answer")}}}
			if scenario.liveReject {
				claude.outcomes = []fakeOutcome{{err: &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"rate_limit_error"}}`)}}}
			}
			if scenario.committedFailure {
				claude.outcomes = []fakeOutcome{{writeBytes: []byte("partial answer"), err: &providers.UpstreamStatusError{Status: http.StatusBadGateway}}}
			}
			codex := &fakeClient{name: providers.ProviderOpenAI, outcomes: []fakeOutcome{{writeBytes: []byte("included Codex answer")}}}
			if scenario.rejectCodex {
				codex.outcomes = []fakeOutcome{{err: &providers.UpstreamErrorResponse{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"type":"rate_limit_error"}}`)}}}
			}
			paid := &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{{writeBytes: []byte("cheap paid answer")}}}
			svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: claude, providers.ProviderOpenAI: codex, providers.ProviderOpenRouter: paid}), nil, nil, false, "", "", nil)).
				WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderClaude: scenario.claude, subscriptions.ProviderCodex: scenario.codex}})
			ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
			activeModels := []string{stateClaudeModel, stateCodexModel}
			if scenario.claudeOnlyActive {
				activeModels = []string{stateClaudeModel}
			}
			ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, activeModels)
			paidModels := []string{statePaidModel}
			if scenario.paidSetIncludesClaude {
				paidModels = append(paidModels, stateClaudeModel)
			}
			if scenario.emptyPaid {
				paidModels = nil
			}
			ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, paidModels)
			ctx = requestcontext.WithTurnFailures(ctx)
			if scenario.demoteClaude {
				ctx = context.WithValue(ctx, SessionDemotedModelsContextKey{}, []string{stateClaudeModel})
			}
			if scenario.readmitClaude {
				ctx = context.WithValue(ctx, SessionStrikeReadmitModelsContextKey{}, []string{stateClaudeModel})
			}
			if scenario.cooldownClaude {
				ctx = context.WithValue(ctx, SessionCooldownModelsContextKey{}, map[string]time.Time{stateClaudeModel: time.Now().Add(time.Minute)})
			}
			if scenario.passthroughTarget {
				authService := auth.NewService(nil, nil, nil, nil, nil, nil, time.Now).WithRoutingPolicies(routingPolicyStub{mode: auth.RoutingPolicyPassthrough}, nil)
				var err error
				ctx, err = authService.WithRoutingPolicy(ctx, "state-model-test-installation")
				require.NoError(t, err)
			}
			if scenario.depleted {
				ctx = billing.WithSubscriptionOnly(ctx, billing.SubscriptionOnlyCreditsDepleted)
			}
			req := router.Request{Candidates: router.Candidates{AllowedModels: allowedModelsForRequest(ctx)}, EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter})}
			if scenario.forced {
				req.ForceModel = stateClaudeModel
			}
			if scenario.forceWithRequestSubset {
				req.Candidates.AllowedModels = candidates.ModelSet([]string{stateCodexModel})
			}
			initialModel := stateClaudeModel
			if scenario.utilityTarget {
				initialModel = statePaidModel
			}
			initialProvider := providers.ProviderAnthropic
			if scenario.passthroughTarget {
				initialModel = statePaidModel
				initialProvider = providers.ProviderOpenRouter
			}
			initialDecision := router.Decision{Model: initialModel, Provider: initialProvider}
			var origin policy.OverrideSource
			if scenario.forcedPin {
				initialDecision.Reason = translate.ReasonUserForceModel
				origin = policy.OverrideSourceRequest
			}
			rec := httptest.NewRecorder()
			buffer := newPreludeBuffer(rec)
			var servedModels []string
			var subscriptionFunding []bool
			var winner router.Decision
			failover := dispatch.FailoverInputs{
				Writer: rec, Prelude: buffer, SubscriptionStateRequest: &req,
				SubscriptionStateWinnerProvider: new(string),
				InitialDecision:                 initialDecision,
				Purpose:                         inference.PurposeAnthropicMessages,
				Origin:                          origin,
				BuildAlternative: func(target router.Decision) (dispatch.UpstreamAttempt, error) {
					return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
						servedModels = append(servedModels, decision.Model)
						subscriptionFunding = append(subscriptionFunding, credentials.ServedOnSubscription(attemptCtx))
						buffer.Seal()
						return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
					}, nil
				},
				OnAlternative: func(decision router.Decision) { winner = decision },
			}
			_, err := fallbackFor(svc).Dispatch(ctx, failover)
			if scenario.wantErr {
				require.Error(t, err)
				require.Zero(t, paid.calls)
			} else {
				require.NoError(t, err)
				require.Equal(t, scenario.want, winner.Model)
				if scenario.want == statePaidModel {
					require.Equal(t, providers.ProviderOpenRouter, *failover.SubscriptionStateWinnerProvider)
				}
				require.Equal(t, scenario.want, rec.Header().Get(requestcontext.HeaderRouterModel))
				require.Contains(t, rec.Body.String(), "answer")
			}
			for i, model := range servedModels {
				if servedOnStateCredits(model, scenario.claudeOnCredits) {
					require.False(t, subscriptionFunding[i])
				} else {
					require.True(t, subscriptionFunding[i], "expensive models must never reach paid credentials")
				}
			}
			if scenario.liveReject && !scenario.wantErr {
				require.Equal(t, []string{stateClaudeModel, scenario.want}, servedModels)
				require.NotContains(t, requestcontext.TurnFailedModels(ctx), stateClaudeModel, "a funding failure leaves the model to the paid lane")
			}
		})
	}
}

// exhaustedPaidLaneRouter reproduces the HMM sidecar's answer when every paid
// arm is ineligible: ErrNoEligibleArm wrapped as policy unavailable.
type exhaustedPaidLaneRouter struct{}

func (exhaustedPaidLaneRouter) Route(ctx context.Context, req router.Request) (router.Decision, error) {
	decision, err := stateModelRouter{}.Route(ctx, req)
	if err != nil {
		return router.Decision{}, fmt.Errorf("hmm_embedding: arm selection: %w: %w", policy.ErrNoEligibleArm, router.ErrStrategyUnavailable)
	}
	return decision, nil
}

func TestSubscriptionStateRateLimitedIncludedLaneKeepsUpstreamStatus(t *testing.T) {
	rateLimit := &providers.UpstreamErrorResponse{
		Status:  http.StatusTooManyRequests,
		Headers: http.Header{"Retry-After": []string{"30"}},
		Body:    []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"rate limited"}}`),
	}
	claude := &fakeClient{name: providers.ProviderAnthropic, outcomes: []fakeOutcome{{err: rateLimit}}}
	svc := withHMMPorts(NewService(exhaustedPaidLaneRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: claude}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderClaude: true}})
	ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	ctx = requestcontext.WithTurnFailures(ctx)
	req := router.Request{Candidates: router.Candidates{AllowedModels: allowedModelsForRequest(ctx)}, EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic})}
	rec := httptest.NewRecorder()
	buffer := newPreludeBuffer(rec)
	inputs := dispatch.FailoverInputs{
		Writer: rec, Prelude: buffer, SubscriptionStateRequest: &req,
		SubscriptionStateWinnerProvider: new(string),
		InitialDecision:                 router.Decision{Model: stateClaudeModel, Provider: providers.ProviderAnthropic},
		Purpose:                         inference.PurposeAnthropicMessages,
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
				buffer.Seal()
				return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
			}, nil
		},
	}

	_, err := fallbackFor(svc).Dispatch(ctx, inputs)

	require.Error(t, err)
	require.NotErrorIs(t, err, router.ErrStrategyUnavailable, "an exhausted rate-limited pool is not a policy outage")
	class, ok := ClassifyDispatchError(err)
	require.True(t, ok)
	require.Equal(t, http.StatusTooManyRequests, class.Status)
	var upstream *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &upstream)
	require.Equal(t, "30", upstream.Headers.Get("Retry-After"))
}

func TestSubscriptionStateModelsIntersectGlobalAllowlist(t *testing.T) {
	ctx := conditionalModelsContext([]string{stateClaudeModel, stateCodexModel}, []string{statePaidModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, []string{stateCodexModel})
	require.Equal(t, map[string]struct{}{stateCodexModel: {}}, allowedModelsForRequest(ctx))
	svc := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
	_, paid := svc.subscriptionStateRequest(ctx, router.Request{Candidates: router.Candidates{AllowedModels: allowedModelsForRequest(ctx)}}, []string{statePaidModel})
	require.Empty(t, paid.Candidates.AllowedModels, "a state must never widen the global allowlist")
}

func TestSubscriptionStateModelsHTTPIngress(t *testing.T) {
	for _, surface := range []string{requestcontext.RoutePathMessages, requestcontext.RoutePathChatCompletions, requestcontext.RoutePathResponses} {
		for _, scenario := range []struct {
			name          string
			claude, codex bool
			active        []string
			want          string
		}{
			{name: "Claude", claude: true, codex: true, want: stateClaudeModel},
			{name: "active preference wins first included attempt", claude: true, codex: true, active: []string{stateCodexModel}, want: stateCodexModel},
			{name: "Codex after Claude exhaustion", codex: true, want: stateCodexModel},
			{name: "cheap after both exhausted", want: statePaidModel},
		} {
			t.Run(surface+"/"+scenario.name, func(t *testing.T) {
				var models, authHeaders []string
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if serveSyntheticCodexQuota(w, r) {
						return
					}
					body, _ := io.ReadAll(r.Body)
					models = append(models, gjson.GetBytes(body, "model").String())
					authHeaders = append(authHeaders, r.Header.Get("Authorization"))
					w.Header().Set("Content-Type", "text/event-stream")
					switch {
					case strings.Contains(r.URL.Path, "messages"):
						_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-4-8\",\"content\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":0}}}\n\n")
						_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"synthetic answer\"}}\n\nevent: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":7}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
					case strings.Contains(r.URL.Path, "responses"):
						_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"synthetic answer\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"synthetic\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\n")
					default:
						_, _ = io.WriteString(w, "data: {\"id\":\"synthetic\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"synthetic answer\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"synthetic\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7}}\n\ndata: [DONE]\n\n")
					}
				}))
				defer upstream.Close()
				codexClient := openai.NewClient("expensive-paid-key", upstream.URL)
				codexClient.SetCodexBaseURL(upstream.URL)
				svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
					providers.ProviderAnthropic:  anthropic.NewClient("expensive-paid-key", upstream.URL),
					providers.ProviderOpenAI:     codexClient,
					providers.ProviderOpenRouter: openaicompat.NewClient("cheap-paid-key", upstream.URL),
				}), nil, nil, false, "", "", nil)).
					WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderClaude: scenario.claude, subscriptions.ProviderCodex: scenario.codex}}).
					WithDeploymentKeyedProviders(candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}))
				ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
				activeModels := scenario.active
				if activeModels == nil {
					activeModels = []string{stateClaudeModel, stateCodexModel}
				}
				ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, activeModels)
				ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
				body := `{"model":"auto","stream":true,"max_tokens":100,"messages":[{"role":"user","content":"synthetic task"}]}`
				if surface == requestcontext.RoutePathResponses {
					body = `{"model":"auto","stream":true,"input":[{"role":"user","content":"synthetic task"}]}`
				}
				rec := httptest.NewRecorder()
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, surface, strings.NewReader(body))
				var err error
				switch surface {
				case requestcontext.RoutePathMessages:
					err = svc.ProxyMessages(ctx, []byte(body), rec, req)
				case requestcontext.RoutePathResponses:
					err = svc.ProxyOpenAIResponses(ctx, []byte(body), rec, req)
				default:
					err = svc.ProxyOpenAIChatCompletion(ctx, []byte(body), rec, req)
				}
				require.NoError(t, err)
				require.Equal(t, scenario.want, rec.Header().Get(requestcontext.HeaderRouterModel))
				require.Contains(t, rec.Body.String(), "synthetic answer")
				require.Equal(t, []string{scenario.want}, models, "upstream must receive the selected state-set model")
				require.NotContains(t, authHeaders, "Bearer expensive-paid-key")
				if scenario.want == statePaidModel {
					require.Equal(t, []string{"Bearer cheap-paid-key"}, authHeaders)
				}
			})
		}
	}
}

// A classifier asking for a model outside the spent plan's paid set is still
// served from that set rather than passed through on the requested model.
func TestSubscriptionStateModelsClassifierUsesPaidSet(t *testing.T) {
	var models []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		body, _ := io.ReadAll(r.Body)
		models = append(models, gjson.GetBytes(body, "model").String())
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"synthetic\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"allow\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	codexClient := openai.NewClient("expensive-paid-key", upstream.URL)
	codexClient.SetCodexBaseURL(upstream.URL)
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic:  anthropic.NewClient("expensive-paid-key", upstream.URL),
		providers.ProviderOpenAI:     codexClient,
		providers.ProviderOpenRouter: openaicompat.NewClient("cheap-paid-key", upstream.URL),
	}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{}}).
		WithDeploymentKeyedProviders(candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}))
	ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel, stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	body := `{"model":"` + stateClaudeModel + `","stream":true,"max_tokens":64,"thinking":{"type":"disabled"},"system":"You are a security monitor.","messages":[{"role":"user","content":"grade this action"}]}`
	rec := httptest.NewRecorder()

	require.NoError(t, svc.ProxyMessages(ctx, []byte(body), rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathMessages, strings.NewReader(body))))

	require.Equal(t, statePaidModel, rec.Header().Get(requestcontext.HeaderRouterModel))
	require.Equal(t, []string{statePaidModel}, models)
}

func TestSubscriptionStateModelsPaidFallbackSkipsUnavailableProvider(t *testing.T) {
	claude := &fakeClient{name: providers.ProviderAnthropic, outcomes: []fakeOutcome{{writeBytes: []byte("must not be called")}}}
	paid := &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{{writeBytes: []byte("cheap paid answer")}}}
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: claude, providers.ProviderOpenRouter: paid}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{}})
	svc.credentials.KeyedProviders = map[string]struct{}{providers.ProviderOpenRouter: {}}
	ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
	ctx = context.WithValue(ctx, requestcontext.InstallationExcludedProvidersContextKey{}, []string{providers.ProviderAnthropic})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel, stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{stateClaudeModel, statePaidModel})
	req := router.Request{
		Candidates: router.Candidates{
			AllowedModels: allowedModelsForRequest(ctx),
		},
		EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}),
	}
	rec := httptest.NewRecorder()
	buffer := newPreludeBuffer(rec)
	var winner router.Decision
	var servedModels []string
	var paidTargetSelected bool
	_, err := fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
		Writer: rec, Prelude: buffer, SubscriptionStateRequest: &req,
		InitialDecision: router.Decision{Model: stateClaudeModel, Provider: providers.ProviderAnthropic},
		Purpose:         inference.PurposeAnthropicMessages,
		BuildAlternative: func(target router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
				servedModels = append(servedModels, decision.Model)
				buffer.Seal()
				return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
			}, nil
		},
		OnSubscriptionStateTarget: func(decision router.Decision, _ []catalog.ProviderBinding) { winner = decision },
		OnSubscriptionStatePaidTarget: func(decision router.Decision, _ []catalog.ProviderBinding) {
			paidTargetSelected = decision.Model == statePaidModel
		},
	})
	require.NoError(t, err)
	require.Equal(t, statePaidModel, winner.Model)
	require.True(t, paidTargetSelected, "paid-target preparation runs only after subscription candidates fail")
	require.Equal(t, 0, claude.calls)
	require.Equal(t, []string{statePaidModel}, servedModels)
}

func TestSubscriptionStateFailedTargetReachesRecoveryCallback(t *testing.T) {
	paidClient := &fakeClient{name: providers.ProviderOpenRouter}
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenRouter: paidClient}), nil, nil, false, "", "", nil))
	ctx := context.WithValue(context.Background(), requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	request := router.Request{
		Candidates: router.Candidates{
			AllowedModels: allowedModelsForRequest(ctx),
		},
		EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}),
	}
	var recoveryDecision router.Decision
	var attemptedModel string
	winnerProvider := new(string)
	_, err := fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
		Writer:                          httptest.NewRecorder(),
		SubscriptionStateRequest:        &request,
		SubscriptionStateWinnerProvider: winnerProvider,
		InitialDecision:                 router.Decision{Model: stateClaudeModel, Provider: providers.ProviderAnthropic},
		Purpose:                         inference.PurposeAnthropicMessages,
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(_ context.Context, attemptedTarget router.Decision, _ dispatch.Upstream) error {
				attemptedModel = attemptedTarget.Model
				return &providers.UpstreamStatusError{Status: http.StatusBadRequest}
			}, nil
		},
		OnSubscriptionStateTarget: func(target router.Decision, _ []catalog.ProviderBinding) {
			recoveryDecision = target
		},
	})
	require.Error(t, err)
	require.Empty(t, *winnerProvider, "a failed target must not be recorded as the provider that served the request")
	require.Equal(t, statePaidModel, recoveryDecision.Model)
	require.Equal(t, statePaidModel, attemptedModel)
}

func TestSubscriptionStateModelsProtectPaidSummaries(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(sampleConversation))
	require.NoError(t, err)
	fake := &fakeHandoverProvider{respBody: canonicalAnthropicResponse, respStatus: http.StatusOK}
	summarizer := newTestSummarizer(t, fake, "", time.Second)
	ctx := conditionalModelsContext([]string{policy.HandoverSummaryDefaultModel}, []string{statePaidModel})
	_, _, err = summarizer.Summarize(ctx, env, router.Request{})
	require.Error(t, err)
	require.Zero(t, fake.calls)
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{policy.HandoverSummaryDefaultModel})
	text, _, err := summarizer.Summarize(ctx, env, router.Request{})
	require.NoError(t, err)
	require.Equal(t, "Refactor in progress: step 1 done, step 2 pending.", text)
	require.Equal(t, 1, fake.calls)
}

func TestSubscriptionStateModelsEmptySelectedStateFailsClosed(t *testing.T) {
	ctx := conditionalModelsContext([]string{stateClaudeModel}, nil)
	ctx = context.WithValue(ctx, subscriptionStateAllowedModelsKey{}, candidates.ModelSet(nil))
	allowed := allowedModelsForRequest(ctx)
	require.NotNil(t, allowed, "nil would mean unrestricted routing")
	require.Empty(t, allowed)
	require.False(t, modelPermittedByAllowlist(ctx, stateClaudeModel))
}

func TestSubscriptionStatePaidRescueRequiresExhaustedSetTarget(t *testing.T) {
	ctx := conditionalModelsContext([]string{stateClaudeModel, stateCodexModel}, []string{statePaidModel})
	require.True(t, paidFallbackForbidden(ctx))
	require.False(t, paidFallbackForbiddenForModel(ctx, statePaidModel))
	require.True(t, paidFallbackForbiddenForModel(ctx, stateClaudeModel))
	require.Equal(t, []router.Decision{{Model: statePaidModel}}, subscriptionStatePaidRescueDecisions(ctx, []router.Decision{
		{Model: stateClaudeModel}, {Model: statePaidModel}, {Model: stateCodexModel},
	}))

	allowedRescueCtx := subscriptionStatePaidRescueContext(ctx, statePaidModel)
	require.False(t, paidFallbackForbidden(allowedRescueCtx))
	require.True(t, paidFallbackForbidden(subscriptionStatePaidRescueContext(ctx, stateClaudeModel)))
}

func TestSubscriptionStateModelsKeepSafetyExclusions(t *testing.T) {
	ctx := conditionalModelsContext([]string{stateClaudeModel, stateCodexModel}, []string{statePaidModel})
	request := router.Request{
		Candidates: router.Candidates{
			AllowedModels:                 allowedModelsForRequest(ctx),
			SafetyExcludedModels:          map[string]struct{}{stateClaudeModel: {}},
			UnsignedHistoryExcludedModels: map[string]struct{}{stateCodexModel: {}},
		},
	}
	_, narrowed := (&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}).subscriptionStateRequest(ctx, request, []string{stateClaudeModel, stateCodexModel})
	require.Empty(t, narrowed.Candidates.AllowedModels)
}

func TestSubscriptionStateModelsStrictDirectSubscription(t *testing.T) {
	client := &fakeClient{name: providers.ProviderAnthropic, outcomes: []fakeOutcome{{writeBytes: []byte("included answer")}}}
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: client}), nil, nil, false, "", "", nil)).
		WithUsageObserver(conditionalModelsObserver(usage.Snapshot{Primary: usage.Window{UsedPercent: 0.1, WindowMinutes: 300}}))
	ctx := credentials.WithManagedSubscriptionUsage(context.Background())
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel, stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationUsageBypassContextKey{}, requestcontext.UsageBypassConfig{Enabled: true})
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+conditionalModelsSubscriptionToken)
	request := router.Request{RequestedModel: stateClaudeModel, Candidates: router.Candidates{AllowedModels: allowedModelsForRequest(ctx)}, EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI})}
	rec := httptest.NewRecorder()
	buffer := newPreludeBuffer(rec)
	var winner router.Decision
	_, err := fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
		Writer: rec, Prelude: buffer, SubscriptionStateRequest: &request, SubscriptionStateHeaders: headers,
		InitialDecision: router.Decision{Model: stateCodexModel, Provider: providers.ProviderOpenAI},
		Purpose:         inference.PurposeAnthropicMessages,
		BuildAlternative: func(target router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(attemptCtx context.Context, decision router.Decision, upstream dispatch.Upstream) error {
				require.True(t, credentials.ServedOnSubscription(attemptCtx))
				require.Equal(t, conditionalModelsSubscriptionToken, string(credentials.CredentialsFromContext(attemptCtx).APIKey))
				buffer.Seal()
				return upstream.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, requestcontext.RoutePathMessages, nil))
			}, nil
		},
		OnAlternative: func(target router.Decision) { winner = target },
	})
	require.NoError(t, err)
	require.Equal(t, stateClaudeModel, winner.Model)
	require.Equal(t, reasonUsageBypass, winner.Reason)
	require.Equal(t, "included answer", rec.Body.String())
}

func TestSubscriptionStateModelsRespectManagedBoostAllowlist(t *testing.T) {
	ctx := boostPlanOwnedContext()
	ctx = context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, []string{stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel, stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	require.Equal(t, map[string]struct{}{stateCodexModel: {}}, allowedModelsForRequest(ctx))
}

func TestSubscriptionStateModelsEnabledByFlagWithEmptySets(t *testing.T) {
	ctx := context.WithValue(context.Background(), requestcontext.InstallationSubscriptionStateModelsEnabledContextKey{}, true)

	assert.True(t, subscriptionStateModelsEnabled(ctx))
	assert.Empty(t, installationAllowedModelSet(context.WithValue(ctx, subscriptionStateAllowedModelsKey{}, candidates.ModelSet(nil))))
}

// A Codex turn whose routed pick is another family can still be served by a
// native Responses attempt on the included Codex plan. That attempt's stream
// must reach the caller intact instead of failing as a cut stream.
func TestSubscriptionStateModelsCodexNativeAttemptAfterCrossFamilyPick(t *testing.T) {
	const nativeStream = "data: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_synthetic\",\"status\":\"in_progress\",\"output\":[]}}\n\n" +
		"data: {\"type\":\"response.output_item.added\",\"sequence_number\":1,\"output_index\":0,\"item\":{\"id\":\"msg_synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"in_progress\",\"content\":[]}}\n\n" +
		"data: {\"type\":\"response.output_text.delta\",\"sequence_number\":2,\"item_id\":\"msg_synthetic\",\"output_index\":0,\"content_index\":0,\"delta\":\"synthetic answer\"}\n\n" +
		"data: {\"type\":\"response.output_item.done\",\"sequence_number\":3,\"output_index\":0,\"item\":{\"id\":\"msg_synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"synthetic answer\"}]}}\n\n" +
		"data: {\"type\":\"response.completed\",\"sequence_number\":4,\"response\":{\"id\":\"resp_synthetic\",\"status\":\"completed\",\"output\":[{\"id\":\"msg_synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"synthetic answer\"}]}],\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\n"
	var models []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		body, _ := io.ReadAll(r.Body)
		models = append(models, gjson.GetBytes(body, "model").String())
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, nativeStream)
	}))
	defer upstream.Close()
	codexClient := openai.NewClient("expensive-paid-key", upstream.URL)
	codexClient.SetCodexBaseURL(upstream.URL)
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic:  anthropic.NewClient("expensive-paid-key", upstream.URL),
		providers.ProviderOpenAI:     codexClient,
		providers.ProviderOpenRouter: openaicompat.NewClient("cheap-paid-key", upstream.URL),
	}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderCodex: true}}).
		WithDeploymentKeyedProviders(candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}))
	ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel, stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	ctx = context.WithValue(ctx, credentials.OpenAISubscriptionContextKey{}, codexTestToken)
	ctx = context.WithValue(ctx, credentials.OpenAIAccountIDContextKey{}, codexTestAccountID)
	ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppCodex})

	body := `{"model":"auto","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic task"}]}],"tools":[{"type":"custom","name":"exec"}]}`
	rec := httptest.NewRecorder()
	err := svc.ProxyOpenAIResponses(ctx, []byte(body), rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body)))

	require.NoError(t, err)
	require.Equal(t, []string{stateCodexModel}, models, "the included Codex plan serves the turn")
	out := rec.Body.String()
	assert.Contains(t, out, "synthetic answer")
	assert.Contains(t, out, `"type":"response.completed"`)
	assert.NotContains(t, out, "response.failed")
}

// A revoked own ChatGPT login cannot serve the turn, so the exhausted model set
// serves it on Weave credits and the stream names the reconnect.
func TestSubscriptionStateModelsRevokedCodexLoginFallsBackWithReconnectNotice(t *testing.T) {
	for _, tc := range []struct {
		held, stream bool
		client       string
	}{{false, true, requestcontext.ClientAppCodex}, {true, true, requestcontext.ClientAppCodex}, {false, false, requestcontext.ClientAppCodex}, {true, true, requestcontext.ClientAppClaudeCode}} {
		held := tc.held
		t.Run(fmt.Sprintf("held=%v/stream=%v/%s", tc.held, tc.stream, tc.client), func(t *testing.T) {
			paidCalls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveSyntheticCodexQuota(w, r) {
					return
				}
				if strings.HasSuffix(r.URL.Path, "/chat/completions") {
					paidCalls++
					writeSyntheticChatCompletion(w, gjson.GetBytes(mustReadBody(r), "stream").Bool())
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":{"message":"Encountered invalidated oauth token for user, failing request","code":"token_revoked"}}`)
			}))
			defer upstream.Close()
			codexClient := openai.NewClient("expensive-paid-key", upstream.URL)
			codexClient.SetCodexBaseURL(upstream.URL)
			observer := usage.NewObserver([]byte("synthetic-salt"), time.Minute, time.Now)
			if held {
				observer.RecordRejected(observer.Key([]byte(codexTestToken)), time.Now().Add(time.Hour))
			}
			svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
				providers.ProviderOpenAI:     codexClient,
				providers.ProviderOpenRouter: openaicompat.NewClient("cheap-paid-key", upstream.URL),
			}), nil, nil, false, "", "", nil)).
				WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{}}).
				WithDeploymentKeyedProviders(candidates.ModelSet([]string{providers.ProviderOpenAI, providers.ProviderOpenRouter})).
				WithUsageObserver(observer)
			ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderCodex: {}})
			ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateCodexModel})
			ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
			ctx = context.WithValue(ctx, credentials.OpenAISubscriptionContextKey{}, codexTestToken)
			ctx = context.WithValue(ctx, credentials.OpenAIAccountIDContextKey{}, codexTestAccountID)
			ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{ClientApp: tc.client})

			body := fmt.Sprintf(`{"model":"auto","stream":%v,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic task"}]}]}`, tc.stream)
			rec := httptest.NewRecorder()
			err := svc.ProxyOpenAIResponses(ctx, []byte(body), rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body)))

			require.NoError(t, err)
			assert.Equal(t, 1, paidCalls, "the exhausted model set serves a turn the revoked login cannot")
			if tc.client == requestcontext.ClientAppCodex && tc.stream {
				assert.Contains(t, rec.Body.String(), "reconnect=codex", "the stream names the recovery")
			}
		})
	}
}

// The same swap must keep a Codex freeform tool call intact: the caller asked
// for a custom tool and must get a custom_tool_call back.
func TestSubscriptionStateModelsCodexCustomToolAfterCrossFamilyPick(t *testing.T) {
	var toolTypes []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		body, _ := io.ReadAll(r.Body)
		toolType := gjson.GetBytes(body, "tools.0.type").String()
		toolTypes = append(toolTypes, toolType)
		item := `{"id":"ctc_synthetic","type":"custom_tool_call","status":"completed","call_id":"call_synthetic","name":"exec","input":"ls -la"}`
		added := `{"id":"ctc_synthetic","type":"custom_tool_call","status":"in_progress","call_id":"call_synthetic","name":"exec","input":""}`
		delta := `{"type":"response.custom_tool_call_input.delta","sequence_number":2,"item_id":"ctc_synthetic","output_index":0,"delta":"ls -la"}`
		if toolType == "function" {
			item = `{"id":"fc_synthetic","type":"function_call","status":"completed","call_id":"call_synthetic","name":"exec","arguments":"{\"input\":\"ls -la\"}"}`
			added = `{"id":"fc_synthetic","type":"function_call","status":"in_progress","call_id":"call_synthetic","name":"exec","arguments":""}`
			delta = `{"type":"response.function_call_arguments.delta","sequence_number":2,"item_id":"fc_synthetic","output_index":0,"delta":"{\"input\":\"ls -la\"}"}`
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_synthetic\",\"status\":\"in_progress\",\"output\":[]}}\n\n"+
			"data: {\"type\":\"response.output_item.added\",\"sequence_number\":1,\"output_index\":0,\"item\":"+added+"}\n\n"+
			"data: "+delta+"\n\n"+
			"data: {\"type\":\"response.output_item.done\",\"sequence_number\":3,\"output_index\":0,\"item\":"+item+"}\n\n"+
			"data: {\"type\":\"response.completed\",\"sequence_number\":4,\"response\":{\"id\":\"resp_synthetic\",\"status\":\"completed\",\"output\":["+item+"],\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\n")
	}))
	defer upstream.Close()
	codexClient := openai.NewClient("expensive-paid-key", upstream.URL)
	codexClient.SetCodexBaseURL(upstream.URL)
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderAnthropic:  anthropic.NewClient("expensive-paid-key", upstream.URL),
		providers.ProviderOpenAI:     codexClient,
		providers.ProviderOpenRouter: openaicompat.NewClient("cheap-paid-key", upstream.URL),
	}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderCodex: true}}).
		WithDeploymentKeyedProviders(candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}))
	ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel, stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	ctx = context.WithValue(ctx, credentials.OpenAISubscriptionContextKey{}, codexTestToken)
	ctx = context.WithValue(ctx, credentials.OpenAIAccountIDContextKey{}, codexTestAccountID)
	ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppCodex})

	body := `{"model":"auto","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"list files"}]}],"tools":[{"type":"custom","name":"exec","description":"run a script"}]}`
	rec := httptest.NewRecorder()
	err := svc.ProxyOpenAIResponses(ctx, []byte(body), rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body)))

	require.NoError(t, err)
	require.Equal(t, []string{"function"}, toolTypes, "the swapped attempt is emitted onto Responses from the chat projection")
	out := rec.Body.String()
	assert.Contains(t, out, `"type":"custom_tool_call"`)
	assert.Contains(t, out, "ls -la")
	assert.Contains(t, out, `"type":"response.completed"`)
	assert.NotContains(t, out, "response.failed")
}

// Every subscription-state outcome must reach a Responses caller as a complete
// Responses stream, whichever family serves it and whatever the caller looks
// like. The Codex rows send the request the Codex app sends.
func TestSubscriptionStateModelsResponsesClientGrid(t *testing.T) {
	const nativeResponsesStream = "data: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_synthetic\",\"status\":\"in_progress\",\"output\":[]}}\n\n" +
		"data: {\"type\":\"response.output_item.added\",\"sequence_number\":1,\"output_index\":0,\"item\":{\"id\":\"msg_synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"in_progress\",\"content\":[]}}\n\n" +
		"data: {\"type\":\"response.output_text.delta\",\"sequence_number\":2,\"item_id\":\"msg_synthetic\",\"output_index\":0,\"content_index\":0,\"delta\":\"synthetic answer\"}\n\n" +
		"data: {\"type\":\"response.output_item.done\",\"sequence_number\":3,\"output_index\":0,\"item\":{\"id\":\"msg_synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"synthetic answer\"}]}}\n\n" +
		"data: {\"type\":\"response.completed\",\"sequence_number\":4,\"response\":{\"id\":\"resp_synthetic\",\"status\":\"completed\",\"output\":[{\"id\":\"msg_synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"synthetic answer\"}]}],\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\n"
	const anthropicStream = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-4-8\",\"content\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":0}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"synthetic answer\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":7}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	const chatStream = "data: {\"id\":\"synthetic\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"synthetic answer\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"id\":\"synthetic\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7}}\n\n" +
		"data: [DONE]\n\n"

	scenarios := []struct {
		name          string
		claude, codex bool
	}{
		{name: "both plans active", claude: true, codex: true},
		{name: "Claude exhausted", codex: true},
		{name: "both exhausted"},
	}
	tools := map[string]string{
		"no tools":    ``,
		"function":    `,"tools":[{"type":"function","name":"exec","parameters":{"type":"object","properties":{"cmd":{"type":"string"}}}}]`,
		"custom tool": `,"tools":[{"type":"custom","name":"exec","description":"run a script"}]`,
	}
	for _, scenario := range scenarios {
		for _, client := range []string{"generic client", "Codex app on a managed plan", "Codex app on its own plan"} {
			for toolsName, toolsJSON := range tools {
				t.Run(scenario.name+"/"+client+"/"+toolsName, func(t *testing.T) {
					var models []string
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if serveSyntheticCodexQuota(w, r) {
							return
						}
						body, _ := io.ReadAll(r.Body)
						models = append(models, gjson.GetBytes(body, "model").String())
						w.Header().Set("Content-Type", "text/event-stream")
						switch {
						case strings.Contains(r.URL.Path, "messages"):
							_, _ = io.WriteString(w, anthropicStream)
						case strings.Contains(r.URL.Path, "responses"):
							_, _ = io.WriteString(w, nativeResponsesStream)
						default:
							_, _ = io.WriteString(w, chatStream)
						}
					}))
					defer upstream.Close()
					codexClient := openai.NewClient("expensive-paid-key", upstream.URL)
					codexClient.SetCodexBaseURL(upstream.URL)
					svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
						providers.ProviderAnthropic:  anthropic.NewClient("expensive-paid-key", upstream.URL),
						providers.ProviderOpenAI:     codexClient,
						providers.ProviderOpenRouter: openaicompat.NewClient("cheap-paid-key", upstream.URL),
					}), nil, nil, false, "", "", nil)).
						WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderClaude: scenario.claude, subscriptions.ProviderCodex: scenario.codex}}).
						WithDeploymentKeyedProviders(candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}))
					ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
					ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateClaudeModel, stateCodexModel})
					ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
					if client != "generic client" {
						ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{ClientApp: requestcontext.ClientAppCodex})
					}
					if client == "Codex app on its own plan" {
						ctx = context.WithValue(ctx, credentials.OpenAISubscriptionContextKey{}, codexTestToken)
						ctx = context.WithValue(ctx, credentials.OpenAIAccountIDContextKey{}, codexTestAccountID)
					}

					body := `{"model":"auto","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"synthetic task"}]}]` + toolsJSON + `}`
					rec := httptest.NewRecorder()
					err := svc.ProxyOpenAIResponses(ctx, []byte(body), rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, requestcontext.RoutePathResponses, strings.NewReader(body)))

					assertResponsesClientGridOutcome(t, scenario.name+"/"+client+"/"+toolsName, err, models, rec)
				})
			}
		}
	}
}

func assertResponsesClientGridOutcome(t *testing.T, cell string, err error, models []string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if cell == "both exhausted/generic client/custom tool" {
		require.ErrorIs(t, err, router.ErrAllowlistEmptiesPool, "a native-only turn never reaches a paid set outside its wire family")
		require.Empty(t, models)
		return
	}
	require.NoError(t, err)
	require.Len(t, models, 1, "one attempt serves the turn")
	require.Equal(t, models[0], rec.Header().Get(requestcontext.HeaderRouterModel))
	out := rec.Body.String()
	assert.Contains(t, out, "synthetic answer")
	assert.Contains(t, out, `"type":"response.completed"`)
	assert.NotContains(t, out, "response.failed")
}

func mustReadBody(r *http.Request) []byte {
	body, _ := io.ReadAll(r.Body)
	return body
}

func writeSyntheticChatCompletion(w http.ResponseWriter, stream bool) {
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl_synthetic","object":"chat.completion","model":"synthetic","choices":[{"index":0,"message":{"role":"assistant","content":"synthetic answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl_synthetic\",\"object\":\"chat.completion.chunk\",\"model\":\"synthetic\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"synthetic answer\"},\"finish_reason\":null}]}\n\n"+
		"data: {\"id\":\"chatcmpl_synthetic\",\"object\":\"chat.completion.chunk\",\"model\":\"synthetic\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7,\"total_tokens\":18}}\n\n"+
		"data: [DONE]\n\n")
}

func TestSubscriptionStateModelsSkipSpentSeatPoolsBeforeDispatch(t *testing.T) {
	claude := &fakeClient{name: providers.ProviderAnthropic, outcomes: []fakeOutcome{{writeBytes: []byte("included Claude answer")}}}
	codex := &fakeClient{name: providers.ProviderOpenAI, outcomes: []fakeOutcome{{writeBytes: []byte("included Codex answer")}}}
	paid := &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{{writeBytes: []byte("cheap paid answer")}}}
	leaser := &scriptedSubscriptionLeaser{}
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: claude, providers.ProviderOpenAI: codex, providers.ProviderOpenRouter: paid}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(leaser)
	resetAt := time.Now().Add(48 * time.Hour)
	ctx := credentials.WithManagedSubscriptionCandidates(managedSubscriptionTestContext(), []*auth.SubscriptionAccount{
		{ID: "synthetic-spent-claude", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &resetAt},
		{ID: "synthetic-spent-codex", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &resetAt},
		{ID: "synthetic-reconnect-codex", Provider: auth.SubscriptionProviderCodex, State: auth.SubscriptionAccountStateReconnectRequired},
	})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateCodexModel, stateClaudeModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
	ctx = requestcontext.WithTurnFailures(ctx)
	req := router.Request{Candidates: router.Candidates{AllowedModels: allowedModelsForRequest(ctx)}, EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter})}
	rec := httptest.NewRecorder()
	buffer := newPreludeBuffer(rec)
	var attempted []string
	var winner router.Decision
	_, err := fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
		Writer: rec, Prelude: buffer, SubscriptionStateRequest: &req,
		SubscriptionStateWinnerProvider: new(string),
		InitialDecision:                 router.Decision{Model: stateCodexModel, Provider: providers.ProviderOpenAI},
		Purpose:                         inference.PurposeAnthropicMessages,
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
				attempted = append(attempted, decision.Model)
				buffer.Seal()
				return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
			}, nil
		},
		OnAlternative: func(decision router.Decision) { winner = decision },
	})

	require.NoError(t, err)
	require.Equal(t, statePaidModel, winner.Model)
	require.Equal(t, []string{statePaidModel}, attempted)
	require.Empty(t, leaser.providers, "pools whose every seat is spent must not be leased again on each request")
	require.Zero(t, claude.calls)
	require.Zero(t, codex.calls)
}

func TestSubscriptionStateModelAvailableFollowsLeaseAdmission(t *testing.T) {
	resetAt := time.Now().Add(48 * time.Hour)
	spentObserver := usage.NewObserver([]byte("synthetic-salt"), time.Hour, time.Now)
	spentObserver.Record(spentObserver.Key([]byte("subscription-account:synthetic-active-codex")), usage.Snapshot{Primary: usage.Window{UsedPercent: 1.0, WindowMinutes: 300}})
	enterpriseEnabled := func(ctx context.Context) context.Context {
		return flags.WithOverrides(ctx, flags.Overrides{Bools: map[flags.Key]bool{flags.KeyClaudeEnterpriseOnly: true}})
	}
	for _, scenario := range []struct {
		name          string
		model         string
		account       *auth.SubscriptionAccount
		extraCredits  bool
		decorate      func(context.Context) context.Context
		wantAvailable bool
	}{
		{name: "spent Claude seat may still admit an Enterprise plan on overage", model: stateClaudeModel,
			account:       &auth.SubscriptionAccount{ID: "synthetic-spent-claude", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &resetAt},
			decorate:      enterpriseEnabled,
			wantAvailable: true},
		{name: "spent Claude seat without Enterprise overage cannot admit", model: stateClaudeModel,
			account: &auth.SubscriptionAccount{ID: "synthetic-spent-claude", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &resetAt}},
		{name: "observed-spent Codex seat admits with extra credits", model: stateCodexModel, extraCredits: true,
			account:       &auth.SubscriptionAccount{ID: "synthetic-active-codex", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
			wantAvailable: true},
		{name: "observed-spent Codex seat without extra credits cannot admit", model: stateCodexModel,
			account: &auth.SubscriptionAccount{ID: "synthetic-active-codex", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive}},
		{name: "extra credits do not revive a seat the pool marks exhausted", model: stateCodexModel, extraCredits: true,
			account: &auth.SubscriptionAccount{ID: "synthetic-spent-codex", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &resetAt}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			clients := map[string]providers.Client{
				providers.ProviderAnthropic: &fakeClient{name: providers.ProviderAnthropic},
				providers.ProviderOpenAI:    &fakeClient{name: providers.ProviderOpenAI},
			}
			svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(clients), nil, nil, false, "", "", nil)).
				WithManagedSubscriptions(&scriptedSubscriptionLeaser{}).
				WithCodexExtraCredits(scenario.extraCredits).
				WithUsageObserver(spentObserver)
			ctx := credentials.WithManagedSubscriptionCandidates(managedSubscriptionTestContext(), []*auth.SubscriptionAccount{scenario.account})
			if scenario.decorate != nil {
				ctx = scenario.decorate(ctx)
			}

			available := svc.subscriptionStateModelAvailable(ctx, router.Request{}, http.Header{}, scenario.model)

			require.Equal(t, scenario.wantAvailable, available)
		})
	}
}

func servedOnStateCredits(model string, claudeOnCredits bool) bool {
	return model == statePaidModel || claudeOnCredits
}

// contextLimitedIncludedLaneRouter answers like the HMM sidecar when the only
// subscription model left in a long session cannot hold its context.
type contextLimitedIncludedLaneRouter struct{}

func (contextLimitedIncludedLaneRouter) Route(ctx context.Context, req router.Request) (router.Decision, error) {
	if _, paidLane := req.Candidates.AllowedModels[statePaidModel]; !paidLane {
		return router.Decision{}, fmt.Errorf("hmm_embedding: no eligible candidate: %w", policy.ErrContextWindowExceeded)
	}
	return stateModelRouter{}.Route(ctx, req)
}

func dispatchContextLimitedIncludedLane(t *testing.T, paidModels []string) (servedModels []string, codexCalls int, failed []string, err error) {
	t.Helper()
	codex := &fakeClient{name: providers.ProviderOpenAI, outcomes: []fakeOutcome{{writeBytes: []byte("must not be called")}}}
	paid := &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{{writeBytes: []byte("paid pin answer")}}}
	svc := withHMMPorts(NewService(contextLimitedIncludedLaneRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: codex, providers.ProviderOpenRouter: paid}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderCodex: true}})
	svc.credentials.KeyedProviders = map[string]struct{}{providers.ProviderOpenRouter: {}}
	ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderCodex: {}})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateCodexModel})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, paidModels)
	ctx = requestcontext.WithTurnFailures(ctx)
	req := router.Request{
		Candidates:       router.Candidates{AllowedModels: allowedModelsForRequest(ctx)},
		EnabledProviders: candidates.ModelSet([]string{providers.ProviderOpenAI, providers.ProviderOpenRouter}),
	}
	rec := httptest.NewRecorder()
	buffer := newPreludeBuffer(rec)
	_, err = fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
		Writer: rec, Prelude: buffer, SubscriptionStateRequest: &req,
		SubscriptionStateWinnerProvider: new(string),
		InitialDecision:                 router.Decision{Model: statePaidModel, Provider: providers.ProviderOpenRouter},
		Purpose:                         inference.PurposeOpenAIChatCompletions,
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
				servedModels = append(servedModels, decision.Model)
				return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/chat/completions", nil))
			}, nil
		},
	})
	return servedModels, codex.calls, requestcontext.TurnFailedModels(ctx), err
}

func TestSubscriptionStateContextLimitedIncludedLaneKeepsPaidPin(t *testing.T) {
	served, codexCalls, failed, err := dispatchContextLimitedIncludedLane(t, []string{stateCodexModel, statePaidModel})

	require.NoError(t, err, "a subscription lane too small for the context falls through to the paid pin")
	require.Equal(t, []string{statePaidModel}, served)
	require.Equal(t, 0, codexCalls)
	require.NotContains(t, failed, statePaidModel, "the paid pin never failed, so it must not be struck for the turn")
}

func TestSubscriptionStateContextLimitedIncludedLaneWithoutPaidSetReportsOverflow(t *testing.T) {
	served, _, _, err := dispatchContextLimitedIncludedLane(t, nil)

	require.ErrorIs(t, err, policy.ErrContextWindowExceeded, "with no paid lane the client still gets the overflow signal it compacts on")
	require.Empty(t, served)
}

func TestOverflowOverKeepsSpecificFailures(t *testing.T) {
	overflow := fmt.Errorf("hmm_embedding: %w", policy.ErrContextWindowExceeded)
	sidecarDown := errors.New("hmm sidecar unavailable")
	seatRejected := errors.New("codex seat rejected")

	require.ErrorIs(t, overflowOver(overflow, nil, router.ErrAllowlistEmptiesPool), policy.ErrContextWindowExceeded, "an empty paid lane after an included overflow still reports the overflow")
	require.Equal(t, sidecarDown, overflowOver(overflow, nil, sidecarDown), "an unrelated paid routing failure is not hidden behind the overflow")
	require.Equal(t, router.ErrAllowlistEmptiesPool, overflowOver(overflow, seatRejected, router.ErrAllowlistEmptiesPool), "a recorded subscription failure keeps its own error")
	require.Equal(t, sidecarDown, overflowOver(nil, nil, sidecarDown))
}

func TestSubscriptionStatePreFilteredContextOverflowPreservesOverflowSignal(t *testing.T) {
	codex := &fakeClient{name: providers.ProviderOpenAI, outcomes: []fakeOutcome{{writeBytes: []byte("must not be called")}}}
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: codex}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderCodex: true}})
	ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderCodex: {}})
	ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateCodexModel})
	ctx = requestcontext.WithTurnFailures(ctx)

	// When the only included subscription model was pre-filtered out by context
	// window, subscriptionStateRequest builds an empty AllowedModels set, so
	// Route returns ErrNoRoutableModels / ErrAllowlistEmptiesPool. With no paid
	// lane, dispatchSubscriptionStateModels must still report ErrContextWindowExceeded.
	req := router.Request{
		Candidates: router.Candidates{
			AllowedModels:               candidates.ModelSet([]string{stateCodexModel}),
			ExcludedModels:              candidates.ModelSet([]string{stateCodexModel}),
			SafetyExcludedModels:        candidates.ModelSet([]string{stateCodexModel}),
			ContextWindowExcludedModels: candidates.ModelSet([]string{stateCodexModel}),
		},
		EnabledProviders: candidates.ModelSet([]string{providers.ProviderOpenAI}),
	}
	proxyAttempt := func(router.Decision) (dispatch.UpstreamAttempt, error) {
		return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
			return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, httptest.NewRecorder(), httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/chat/completions", nil))
		}, nil
	}
	rec := httptest.NewRecorder()
	buffer := newPreludeBuffer(rec)
	_, err := fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
		Writer: rec, Prelude: buffer, SubscriptionStateRequest: &req,
		SubscriptionStateWinnerProvider: new(string),
		InitialDecision:                 router.Decision{Model: statePaidModel, Provider: providers.ProviderOpenRouter},
		Purpose:                         inference.PurposeOpenAIChatCompletions,
		BuildAlternative:                proxyAttempt,
	})
	require.ErrorIs(t, err, policy.ErrContextWindowExceeded)
	require.Zero(t, codex.calls)

	// Conversely, when an unrelated model outside the included lane was
	// pre-filtered for context window, an empty included lane must NOT report
	// ErrContextWindowExceeded.
	unrelatedReq := router.Request{
		Candidates: router.Candidates{
			AllowedModels:               candidates.ModelSet([]string{stateCodexModel}),
			ExcludedModels:              candidates.ModelSet([]string{stateCodexModel, "z-ai/glm-5"}),
			ContextWindowExcludedModels: candidates.ModelSet([]string{"z-ai/glm-5"}),
		},
		EnabledProviders: candidates.ModelSet([]string{providers.ProviderOpenAI}),
	}
	rec2 := httptest.NewRecorder()
	buffer2 := newPreludeBuffer(rec2)
	_, err = fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
		Writer: rec2, Prelude: buffer2, SubscriptionStateRequest: &unrelatedReq,
		SubscriptionStateWinnerProvider: new(string),
		InitialDecision:                 router.Decision{Model: statePaidModel, Provider: providers.ProviderOpenRouter},
		Purpose:                         inference.PurposeOpenAIChatCompletions,
		BuildAlternative:                proxyAttempt,
	})
	require.ErrorIs(t, err, router.ErrAllowlistEmptiesPool)
	require.NotErrorIs(t, err, policy.ErrContextWindowExceeded)
}

func TestSubscriptionStateInputLimitOnlyReportsOverflow(t *testing.T) {
	models := []string{stateCodexModel}
	req := router.Request{Candidates: router.Candidates{
		AllowedModels:            candidates.ModelSet(models),
		ExcludedModels:           candidates.ModelSet(models),
		SafetyExcludedModels:     candidates.ModelSet(models),
		InputLimitExcludedModels: candidates.ModelSet(models),
	}}
	require.False(t, admittedBy(req)(stateCodexModel))
	require.ErrorIs(t, subscriptionLaneOverflow(req, nil, models, nil), policy.ErrContextWindowExceeded)
	require.NoError(t, subscriptionLaneOverflow(req, nil, []string{stateClaudeModel}, nil))
}

func TestSubscriptionAttemptRequestFallsBackToLastResort(t *testing.T) {
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(nil), nil, nil, false, "", "", nil))
	ctx := requestcontext.WithClientIdentity(managedSubscriptionTestContext(), requestcontext.ClientIdentity{SessionID: "sess-last-resort"})
	markSubscriptionPoolUnavailable(ctx, subscriptions.ProviderCodex, svc.clock.Now())
	svc.holdSessionOffSubscriptionPool(ctx, providers.ProviderOpenAI, stateCodexModel)
	require.Equal(t, []string{stateClaudeModel}, svc.withoutHeldSubscriptionModels(ctx, []string{stateClaudeModel, stateCodexModel}))

	// When the only unheld model is excluded, subscriptionAttemptRequest falls
	// back to the held last-resort model rather than leaving AllowedModels empty.
	req := router.Request{
		Candidates: router.Candidates{
			ExcludedModels: candidates.ModelSet([]string{stateClaudeModel}),
		},
	}
	_, attemptReq, lastResort := subscriptionAttemptRequest(ctx, svc, req, nil, []string{stateClaudeModel, stateCodexModel}, false)
	require.Equal(t, []string{stateClaudeModel, stateCodexModel}, lastResort)
	require.Contains(t, attemptReq.Candidates.AllowedModels, stateCodexModel)
	require.NotContains(t, attemptReq.Candidates.AllowedModels, stateClaudeModel)

	// When the codex plan itself is spent, lastResort drops it so an overflow
	// check on the emptied lane does not misreport plan exhaustion as overflow.
	svc.credentials.SessionSpentPlans.Mark(sessionHoldOwner(ctx), subscriptions.ProviderCodex, svc.clock.Now().Add(time.Minute), svc.clock.Now().Add(time.Minute))
	_, _, spentLastResort := subscriptionAttemptRequest(ctx, svc, req, nil, []string{stateCodexModel}, false)
	require.Empty(t, spentLastResort)
}
