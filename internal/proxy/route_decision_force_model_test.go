package proxy_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	routeForceFollowUp = `{"model":"weave-auto","system":"sys","messages":[{"role":"user","content":"first task"},{"role":"assistant","content":"done"},{"role":"user","content":"next task"}]}`
	routeForceCommand  = `{"model":"weave-auto","system":"sys","messages":[{"role":"user","content":"/force-model claude-opus-5-5"}]}`
)

// forceControlPinStore persists force-model control rows by role so later
// turns can load what an earlier command or header stored.
type forceControlPinStore struct {
	*fakePinStore
	controlMu sync.Mutex
	control   map[string]sessionpin.Pin
}

func forceControlKey(key [sessionpin.SessionKeyLen]byte, role string) string {
	return string(key[:]) + role
}

func isForceControlRole(role string) bool {
	return role == "force_model" || strings.HasSuffix(role, "_force_hist")
}

func (s *forceControlPinStore) Get(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string) (sessionpin.Pin, bool, error) {
	if !isForceControlRole(role) {
		return s.fakePinStore.Get(ctx, key, role)
	}
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	pin, ok := s.control[forceControlKey(key, role)]
	return pin, ok, nil
}

func (s *forceControlPinStore) Upsert(ctx context.Context, p sessionpin.Pin) error {
	if isForceControlRole(p.Role) {
		s.controlMu.Lock()
		s.control[forceControlKey(p.SessionKey, p.Role)] = p
		s.controlMu.Unlock()
	}
	return s.fakePinStore.Upsert(ctx, p)
}

// UpdateUsage applies usage to a force-model history row with the store's
// replace-if-unchanged rule, so a repeated callback is superseded.
func (s *forceControlPinStore) UpdateUsage(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, usage sessionpin.Usage) error {
	if !isForceControlRole(role) {
		return s.fakePinStore.UpdateUsage(ctx, key, role, usage)
	}
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	pin, ok := s.control[forceControlKey(key, role)]
	if !ok {
		return nil
	}
	if !usage.ReplacesTurnEndedAt.IsZero() && (!pin.LastTurnEndedAt.Equal(usage.ReplacesTurnEndedAt) || pin.LastServedModel != usage.ReplacesServedModel) {
		return sessionpin.ErrUsageSuperseded
	}
	pin.LastInputTokens, pin.LastCachedReadTokens, pin.LastCachedWriteTokens, pin.LastOutputTokens = usage.InputTokens, usage.CachedReadTokens, usage.CachedWriteTokens, usage.OutputTokens
	pin.LastServedModel, pin.LastTurnEndedAt = usage.ServedModel, usage.EndedAt
	s.control[forceControlKey(key, role)] = pin
	return nil
}

func (s *forceControlPinStore) forceHistoryRow() (sessionpin.Pin, bool) {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	for _, pin := range s.control {
		if strings.HasSuffix(pin.Role, "_force_hist") {
			return pin, true
		}
	}
	return sessionpin.Pin{}, false
}

func routeForceModelSetup() (*proxy.Service, context.Context) {
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}
	ctx := flags.WithOverrides(authedCtx(uuid.New().String()), flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}})
	store := &forceControlPinStore{fakePinStore: newFakePinStore(), control: map[string]sessionpin.Pin{}}
	return newHMMRouteDecisionSvc(fr, store), ctx
}

func routeForceModelContractCtx(models string) context.Context {
	return flags.WithOverrides(authedCtx(uuid.New().String()), flags.Overrides{Strings: map[flags.Key]string{
		flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact),
		flags.KeyRouteDecisionModels: models,
	}})
}

func routeForceHeaders() http.Header {
	h := http.Header{}
	h.Set(requestcontext.ClaudeCodeSessionHeader, "route-force-session")
	return h
}

func TestRouteDecision_ForceModelHeaderServesForcedModelAndPinsSession(t *testing.T) {
	svc, ctx := routeForceModelSetup()
	forced := routeForceHeaders()
	forced.Set(requestcontext.ForceModelHeader, "claude-opus-5-5")

	first, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), forced)
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-5-5", first.Model, "x-weave-force-model serves the forced model without scoring")

	later, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-5-5", later.Model, "the header stores the session force pin for later turns")

	otherSessionHeaders := http.Header{}
	otherSessionHeaders.Set(requestcontext.ClaudeCodeSessionHeader, "another-route-session")
	unrelated, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), otherSessionHeaders)
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", unrelated.Model, "another session does not inherit the force pin")
}

func TestRouteDecision_ForceModelHeaderOutsideRouteDecisionModelsIsRefusedWithoutPinning(t *testing.T) {
	svc, _ := routeForceModelSetup()
	ctx := routeForceModelContractCtx("claude-sonnet-5-5")
	headers := routeForceHeaders()
	headers.Set(requestcontext.ForceModelHeader, "claude-opus-5-5")

	_, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), headers)
	require.ErrorIs(t, err, proxy.ErrForcedModelExcluded, "the compact response cannot return a model outside the route decision models")

	later, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", later.Model, "a refused force does not pin the session")
}

func TestRouteDecision_ForceModelCommandOutsideRouteDecisionModelsIsIgnored(t *testing.T) {
	svc, _ := routeForceModelSetup()
	ctx := routeForceModelContractCtx("claude-sonnet-5-5")

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceCommand), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", decision.Model, "a command the compact response cannot honour is routed normally")

	later, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", later.Model, "an ignored command does not pin the session")
}

func TestRouteDecision_ForceModelCommandPinsLaterTurns(t *testing.T) {
	svc, ctx := routeForceModelSetup()

	command, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceCommand), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-5-5", command.Model, "the command turn is routed to the forced model")

	later, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-5-5", later.Model, "/force-model stores the session force pin for later turns")
}

func TestRouteDecision_UnforceModelCommandClearsPin(t *testing.T) {
	svc, ctx := routeForceModelSetup()
	_, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceCommand), routeForceHeaders())
	require.NoError(t, err)

	unforce := `{"model":"weave-auto","system":"sys","messages":[{"role":"user","content":"/unforce-model"}]}`
	_, err = svc.RouteAnthropicRequest(ctx, []byte(unforce), routeForceHeaders())
	require.NoError(t, err)

	later, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", later.Model, "/unforce-model returns the session to scored routing")
}

func TestRouteDecision_UnknownForceModelHeaderIsRejected(t *testing.T) {
	svc, ctx := routeForceModelSetup()
	headers := routeForceHeaders()
	headers.Set(requestcontext.ForceModelHeader, "not-a-real-model")

	_, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), headers)
	require.ErrorIs(t, err, proxy.ErrForcedModelUnknown)
}

func TestRouteDecision_RouterFeedbackCommandIsRecorded(t *testing.T) {
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5", Reason: "cluster:v0.2"}}
	feedbackStore := &fakeFeedbackStore{}
	svc := newHMMRouteDecisionSvc(fr, newFakePinStore()).WithRouterFeedbackStore(feedbackStore)
	installationID := uuid.New().String()
	ctx := flags.WithOverrides(authedCtx(installationID), flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}})
	body := `{"model":"weave-auto","system":"sys","messages":[{"role":"user","content":"/router-feedback got stuck on the wrong model"}]}`

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(body), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", decision.Model, "the gateway still needs a model for the feedback turn")
	require.Len(t, feedbackStore.events, 1, "/router-feedback is recorded on /v1/route as on /v1/messages")
	assert.Equal(t, installationID, feedbackStore.events[0].InstallationID)
	assert.Equal(t, "got stuck on the wrong model", feedbackStore.events[0].Feedback)
}

func TestRouteDecision_RejectedForceModelCommandLeavesTheHeaderInCharge(t *testing.T) {
	svc, ctx := routeForceModelSetup()
	command := `{"model":"weave-auto","system":"sys","messages":[{"role":"user","content":"/force-model not-a-real-model"}]}`
	headers := routeForceHeaders()
	headers.Set(requestcontext.ForceModelHeader, "claude-opus-5-5")

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(command), headers)

	require.NoError(t, err)
	assert.Equal(t, "claude-opus-5-5", decision.Model, "a rejected command is ignored and the header still forces the turn")
}

func withRequestAllowedModels(ctx context.Context, models ...string) context.Context {
	return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, proxy.RequestAllowedModels{Requested: models, Effective: models, Caller: models})
}

func TestCompactRouteHeaderOnlyModelRequiresOptInOnEveryTurn(t *testing.T) {
	const base, optional = "claude-sonnet-5-5", "claude-opus-5-6"
	svc, _ := routeForceModelSetup()
	ctx := routeForceModelContractCtx(base + ",header:" + optional)
	subset, err := proxy.ParseAllowedModelsHeader("opus,"+optional, []string{base, optional}, nil, nil)
	require.NoError(t, err)
	optedIn := context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, subset)
	aliases, err := proxy.ParseAllowedModelsHeader("opus,"+base, []string{base, optional}, nil, nil)
	require.NoError(t, err)
	aliased := context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, aliases)
	forced := routeForceHeaders()
	forced.Set(requestcontext.ForceModelHeader, optional)

	first, err := svc.RouteAnthropicRequest(optedIn, []byte(routeForceFollowUp), forced)
	require.NoError(t, err)
	require.Equal(t, optional, first.Model)

	for _, restricted := range []context.Context{aliased, withRequestAllowedModels(ctx, base), ctx} {
		next, err := svc.RouteAnthropicRequest(restricted, []byte(routeForceFollowUp), routeForceHeaders())
		require.NoError(t, err)
		require.Equal(t, base, next.Model)
		require.Equal(t, []string{base}, next.DecisionModels)
		_, err = svc.RouteAnthropicRequest(restricted, []byte(routeForceFollowUp), forced)
		require.ErrorIs(t, err, proxy.ErrForcedModelExcluded)
	}
	pinned, err := svc.RouteAnthropicRequest(optedIn, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	require.Equal(t, optional, pinned.Model)
}

func TestCompactRouteHeaderOnlyEntryKeepsGatewayForceAndPinForPlainModels(t *testing.T) {
	const base, plain, optional = "claude-sonnet-5-5", "claude-opus-5-6", "claude-sonnet-5-6"
	svc, _ := routeForceModelSetup()
	ctx := flags.WithOverrides(gatewayAllowlistCtx([]string{base}, base, plain, optional), flags.Overrides{Strings: map[flags.Key]string{
		flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact),
		flags.KeyRouteDecisionModels: base + "," + plain + ",header:" + optional,
	}})
	forced := routeForceHeaders()
	forced.Set(requestcontext.ForceModelHeader, plain)
	first, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), forced)
	require.NoError(t, err)
	require.Equal(t, plain, first.Model)
	require.Contains(t, first.DecisionModels, plain)

	subset, err := proxy.ParseAllowedModelsHeader("opus,"+base, []string{base}, nil, nil)
	require.NoError(t, err)
	aliased := context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, subset)
	pinned, err := svc.RouteAnthropicRequest(aliased, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	require.Equal(t, plain, pinned.Model)
	require.Contains(t, pinned.DecisionModels, plain)

	_, err = svc.RouteAnthropicRequest(withRequestAllowedModels(ctx, base), []byte(routeForceFollowUp), forced)
	require.ErrorIs(t, err, proxy.ErrForcedModelExcluded)
	forced.Set(requestcontext.ForceModelHeader, optional)
	_, err = svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), forced)
	require.ErrorIs(t, err, proxy.ErrForcedModelExcluded)
}

func TestRouteDecision_RequestAllowedModelsOverrideStoredForcePinForTheTurn(t *testing.T) {
	svc, ctx := routeForceModelSetup()

	command, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceCommand), routeForceHeaders())
	require.NoError(t, err)
	require.Equal(t, "claude-opus-5-5", command.Model)

	restricted, err := svc.RouteAnthropicRequest(withRequestAllowedModels(ctx, "claude-sonnet-5-5"), []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", restricted.Model, "x-weave-allowed-models wins over the session's force pin")

	later, err := svc.RouteAnthropicRequest(ctx, []byte(routeForceFollowUp), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-5-5", later.Model, "the force pin survives a restricted turn")
}

func TestRouteDecision_ForceModelOutsideRequestAllowedModelsIsNotServed(t *testing.T) {
	svc, ctx := routeForceModelSetup()
	restrictedCtx := withRequestAllowedModels(ctx, "claude-sonnet-5-5")

	command, err := svc.RouteAnthropicRequest(restrictedCtx, []byte(routeForceCommand), routeForceHeaders())
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", command.Model, "a /force-model outside x-weave-allowed-models is not served")

	headers := routeForceHeaders()
	headers.Set(requestcontext.ForceModelHeader, "claude-opus-5-5")
	_, err = svc.RouteAnthropicRequest(restrictedCtx, []byte(routeForceFollowUp), headers)
	require.ErrorIs(t, err, proxy.ErrForcedModelExcluded, "a header force outside x-weave-allowed-models is refused")
}
