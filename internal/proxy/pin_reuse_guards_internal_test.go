package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/eligibility"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

type stubPinGuardProvider struct {
	respBody string
}

func (p *stubPinGuardProvider) Proxy(_ context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, err := io.WriteString(w, p.respBody)
	return err
}

func (p *stubPinGuardProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return nil
}

type seqPinGuardRouter struct {
	decisions []router.Decision
	idx       int
}

func (r *seqPinGuardRouter) Route(_ context.Context, _ router.Request) (router.Decision, error) {
	d := r.decisions[r.idx]
	if r.idx < len(r.decisions)-1 {
		r.idx++
	}
	return d, nil
}

type memPinGuardStore struct {
	pins map[string]sessionpin.Pin
}

func (s *memPinGuardStore) key(k [sessionpin.SessionKeyLen]byte, role string) string {
	return string(k[:]) + "|" + role
}

func (s *memPinGuardStore) Get(_ context.Context, k [sessionpin.SessionKeyLen]byte, role string) (sessionpin.Pin, bool, error) {
	p, ok := s.pins[s.key(k, role)]
	return p, ok, nil
}

func (s *memPinGuardStore) Upsert(_ context.Context, p sessionpin.Pin) error {
	if s.pins == nil {
		s.pins = map[string]sessionpin.Pin{}
	}
	s.pins[s.key(p.SessionKey, p.Role)] = p
	return nil
}

func (s *memPinGuardStore) UpdateUsage(_ context.Context, k [sessionpin.SessionKeyLen]byte, role string, u sessionpin.Usage) error {
	if p, ok := s.pins[s.key(k, role)]; ok {
		p.LastTurnEndedAt = u.EndedAt
		p.LastServedModel = u.ServedModel
		p.LastOutputTokens = u.OutputTokens
		s.pins[s.key(k, role)] = p
	}
	return nil
}

func (s *memPinGuardStore) IncrementUpstreamErrors(context.Context, [sessionpin.SessionKeyLen]byte, string, router.Strategy) (int, error) {
	return 0, nil
}
func (s *memPinGuardStore) ResetUpstreamErrors(context.Context, [sessionpin.SessionKeyLen]byte, string, router.Strategy) error {
	return nil
}
func (s *memPinGuardStore) IncrementOverloadErrors(context.Context, [sessionpin.SessionKeyLen]byte, string, router.Strategy) (int, error) {
	return 0, nil
}
func (s *memPinGuardStore) ResetOverloadErrors(context.Context, [sessionpin.SessionKeyLen]byte, string, router.Strategy) error {
	return nil
}
func (s *memPinGuardStore) ExpireAndDemoteModel(context.Context, sessionpin.Pin, string, sessionpin.DemotionReason) error {
	return nil
}
func (s *memPinGuardStore) DisableProvider(context.Context, [sessionpin.SessionKeyLen]byte, string, string, router.Strategy) error {
	return nil
}
func (s *memPinGuardStore) Consume(context.Context, [sessionpin.SessionKeyLen]byte, string, router.Strategy) (sessionpin.Pin, bool, error) {
	return sessionpin.Pin{}, false, nil
}
func (s *memPinGuardStore) SweepExpired(context.Context) error {
	return nil
}

func TestScreenPinContextWindow_DropsNonContextWindowExclusions(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	feats := env.RoutingFeatures()
	svc := NewService(nil, dispatch.NewClients(nil), nil, nil, false, "", "", nil)

	t.Run("customer excluded model is dropped instead of preserved", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), requestcontext.InstallationExcludedModelsContextKey{}, []string{"claude-sonnet-4-5"})
		req := router.Request{
			Candidates: router.Candidates{
				ExcludedModels:              map[string]struct{}{"claude-sonnet-4-5": {}},
				ContextWindowExcludedModels: map[string]struct{}{"claude-sonnet-4-5": {}},
			},
		}
		tp := turnPin{pin: sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic}, found: true}
		var res routingpolicy.TurnRoute

		screenPinContextWindow(ctx, svc, env, feats, &res, &req, &tp)

		assert.False(t, tp.found, "customer-excluded pin must be dropped")
		assert.Empty(t, tp.pin.Model)
		assert.Contains(t, req.Candidates.ExcludedModels, "claude-sonnet-4-5")
		assert.Contains(t, req.Candidates.ContextWindowExcludedModels, "claude-sonnet-4-5")
	})

	t.Run("unsigned-history safety exclusion is dropped and not readmitted", func(t *testing.T) {
		origSafety := map[string]struct{}{"gemini-3-pro-preview": {}}
		req := router.Request{
			Candidates: router.Candidates{
				ExcludedModels:                map[string]struct{}{"gemini-3-pro-preview": {}},
				SafetyExcludedModels:          origSafety,
				UnsignedHistoryExcludedModels: map[string]struct{}{"gemini-3-pro-preview": {}},
			},
		}
		tp := turnPin{pin: sessionpin.Pin{Model: "gemini-3-pro-preview", Provider: providers.ProviderGoogle}, found: true}
		var res routingpolicy.TurnRoute

		screenPinContextWindow(context.Background(), svc, env, feats, &res, &req, &tp)

		assert.False(t, tp.found, "unsigned-history excluded pin must be dropped")
		assert.Contains(t, req.Candidates.ExcludedModels, "gemini-3-pro-preview", "unsigned-history model must remain excluded")
		assert.Contains(t, req.Candidates.SafetyExcludedModels, "gemini-3-pro-preview", "unsigned-history model must remain safety-excluded")
		assert.Contains(t, origSafety, "gemini-3-pro-preview", "caller SafetyExcludedModels map must not be mutated")
	})

	t.Run("image-limit exclusion is dropped and not readmitted for scorer", func(t *testing.T) {
		origSafety := map[string]struct{}{"claude-sonnet-4-5": {}}
		req := router.Request{
			HasImages:  true,
			ImageCount: 50,
			Candidates: router.Candidates{
				ExcludedModels:              map[string]struct{}{"claude-sonnet-4-5": {}},
				SafetyExcludedModels:        origSafety,
				ContextWindowExcludedModels: map[string]struct{}{"claude-sonnet-4-5": {}},
				ImageLimitExcludedModels:    map[string]struct{}{"claude-sonnet-4-5": {}},
			},
		}
		tp := turnPin{pin: sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic}, found: true}
		var res routingpolicy.TurnRoute

		screenPinContextWindow(context.Background(), svc, env, feats, &res, &req, &tp)

		assert.False(t, tp.found, "image-limit excluded pin must be dropped")
		assert.Empty(t, tp.pin.Model)
		assert.Contains(t, req.Candidates.ExcludedModels, "claude-sonnet-4-5", "image-limit model must stay excluded for scorer")
		assert.Contains(t, req.Candidates.ContextWindowExcludedModels, "claude-sonnet-4-5")
		assert.Contains(t, req.Candidates.SafetyExcludedModels, "claude-sonnet-4-5")
		assert.Contains(t, origSafety, "claude-sonnet-4-5")
	})

	t.Run("combined context-window and unsigned-history exclusion is dropped", func(t *testing.T) {
		origSafety := map[string]struct{}{"gemini-3-pro-preview": {}}
		req := router.Request{
			Candidates: router.Candidates{
				ExcludedModels:                map[string]struct{}{"gemini-3-pro-preview": {}},
				SafetyExcludedModels:          origSafety,
				ContextWindowExcludedModels:   map[string]struct{}{"gemini-3-pro-preview": {}},
				UnsignedHistoryExcludedModels: map[string]struct{}{"gemini-3-pro-preview": {}},
			},
		}
		tp := turnPin{pin: sessionpin.Pin{Model: "gemini-3-pro-preview", Provider: providers.ProviderGoogle}, found: true}
		var res routingpolicy.TurnRoute

		screenPinContextWindow(context.Background(), svc, env, feats, &res, &req, &tp)

		assert.False(t, tp.found, "unsigned-history exclusion must block context-window readmission")
		assert.Contains(t, req.Candidates.ExcludedModels, "gemini-3-pro-preview")
		assert.Contains(t, req.Candidates.SafetyExcludedModels, "gemini-3-pro-preview")
		assert.Contains(t, origSafety, "gemini-3-pro-preview")
	})
}

func TestScreenPinContextWindow_GuardsMarkerAndSecondaryExclusions(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	feats := env.RoutingFeatures()
	svc := NewService(nil, dispatch.NewClients(nil), nil, nil, false, "", "", nil)

	tests := []struct {
		name     string
		ctx      context.Context
		req      router.Request
		pin      sessionpin.Pin
		hasCWKey bool
	}{
		{
			name: "missing context-window marker alone drops pin",
			ctx:  context.Background(),
			req: router.Request{
				Candidates: router.Candidates{
					ExcludedModels: map[string]struct{}{"claude-sonnet-4-5": {}},
				},
			},
			pin: sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic},
		},
		{
			name: "customer exclusion without context-window marker drops pin",
			ctx:  context.WithValue(context.Background(), requestcontext.InstallationExcludedModelsContextKey{}, []string{"claude-sonnet-4-5"}),
			req: router.Request{
				Candidates: router.Candidates{
					ExcludedModels: map[string]struct{}{"claude-sonnet-4-5": {}},
				},
			},
			pin: sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic},
		},
		{
			name: "image-limit exclusion without context-window marker drops pin",
			ctx:  context.Background(),
			req: router.Request{
				HasImages:  true,
				ImageCount: 50,
				Candidates: router.Candidates{
					ExcludedModels:           map[string]struct{}{"claude-sonnet-4-5": {}},
					ImageLimitExcludedModels: map[string]struct{}{"claude-sonnet-4-5": {}},
				},
			},
			pin: sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic},
		},
		{
			name: "allowlist exclusion blocks context-window readmission",
			ctx:  context.Background(),
			req: router.Request{
				Candidates: router.Candidates{
					AllowedModels:               map[string]struct{}{"claude-haiku-4-5": {}},
					ExcludedModels:              map[string]struct{}{"claude-sonnet-4-5": {}},
					ContextWindowExcludedModels: map[string]struct{}{"claude-sonnet-4-5": {}},
				},
			},
			pin:      sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic},
			hasCWKey: true,
		},
		{
			name: "compatibility exclusion blocks context-window readmission",
			ctx:  context.Background(),
			req: router.Request{
				TranslationRequirements: router.TranslationRequirements{Images: true},
				Candidates: router.Candidates{
					ExcludedModels:              map[string]struct{}{"qwen/qwen3-coder": {}},
					ContextWindowExcludedModels: map[string]struct{}{"qwen/qwen3-coder": {}},
				},
			},
			pin:      sessionpin.Pin{Model: "qwen/qwen3-coder", Provider: providers.ProviderOpenRouter},
			hasCWKey: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := tc.req
			tp := turnPin{pin: tc.pin, found: true}
			var res routingpolicy.TurnRoute

			screenPinContextWindow(tc.ctx, svc, env, feats, &res, &req, &tp)

			assert.False(t, tp.found)
			assert.Empty(t, tp.pin.Model)
			assert.Contains(t, req.Candidates.ExcludedModels, tc.pin.Model)
			if tc.hasCWKey {
				assert.Contains(t, req.Candidates.ContextWindowExcludedModels, tc.pin.Model)
			}
		})
	}
}

func TestScreenPinContextWindow_ReadmitsContextWindowOnlyWhenProviderFits(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	feats := env.RoutingFeatures()
	svc := NewService(nil, dispatch.NewClients(nil), nil, nil, false, "", "", nil)

	origSafety := map[string]struct{}{"claude-sonnet-4-5": {}}
	req := router.Request{
		Candidates: router.Candidates{
			ExcludedModels:              map[string]struct{}{"claude-sonnet-4-5": {}},
			SafetyExcludedModels:        origSafety,
			ContextWindowExcludedModels: map[string]struct{}{"claude-sonnet-4-5": {}},
		},
	}
	tp := turnPin{
		pin:   sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic},
		found: true,
	}
	var res routingpolicy.TurnRoute

	screenPinContextWindow(context.Background(), svc, env, feats, &res, &req, &tp)

	assert.True(t, tp.found, "context-window-only pin that fits its provider window should be preserved")
	assert.NotContains(t, req.Candidates.ExcludedModels, "claude-sonnet-4-5")
	assert.NotContains(t, req.Candidates.SafetyExcludedModels, "claude-sonnet-4-5")
	assert.NotContains(t, req.Candidates.ContextWindowExcludedModels, "claude-sonnet-4-5")
	assert.Contains(t, origSafety, "claude-sonnet-4-5", "ReadmitPinnedModel must clone SafetyExcludedModels")
}

func TestScreenPinForRequest_DropsIneligibleAndZeroesOutOfSubsetPin(t *testing.T) {
	tp := turnPin{
		pin:   sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic},
		found: true,
	}
	ctx := context.WithValue(context.Background(), requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{
		Requested: []string{"claude-haiku-4-5"},
		Effective: []string{"claude-haiku-4-5"},
	})
	screenPinForRequest(ctx, router.Request{}, &tp)
	assert.False(t, tp.found)
	assert.Empty(t, tp.pin.Model, "out-of-subset pin drop must clear pin state")

	ossPin := turnPin{
		pin:   sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic},
		found: true,
	}
	screenPinForRequest(context.Background(), router.Request{ProductEligibility: eligibility.MaxOpenSourceOnly}, &ossPin)
	assert.False(t, ossPin.found, "proprietary pin must be dropped under MaxOpenSourceOnly boundary")
	assert.Empty(t, ossPin.pin.Model)

	allowlistPin := turnPin{
		pin:   sessionpin.Pin{Model: "claude-sonnet-4-5", Provider: providers.ProviderAnthropic},
		found: true,
	}
	screenPinForRequest(context.Background(), router.Request{
		Candidates: router.Candidates{AllowedModels: map[string]struct{}{"claude-haiku-4-5": {}}},
	}, &allowlistPin)
	assert.False(t, allowlistPin.found, "pin outside Candidates.AllowedModels must be dropped")
	assert.Empty(t, allowlistPin.pin.Model)
}

func TestProxyMessages_ExcludedHigherTierPinDoesNotServeExcludedModel(t *testing.T) {
	pins := &memPinGuardStore{}
	up := &stubPinGuardProvider{
		respBody: `{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`,
	}
	rtr := &seqPinGuardRouter{
		decisions: []router.Decision{
			{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-5", Reason: "test_turn1"},
			{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "test_turn2"},
		},
	}
	svc := WithStrategyPorts(
		NewService(rtr, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: up}), nil, pins, false, providers.ProviderAnthropic, "claude-sonnet-4-5", nil),
		hmm.ServingPorts(),
	).
		WithAvailableModels(map[string]struct{}{"claude-sonnet-4-5": {}, "claude-haiku-4-5": {}}).
		EditContinuityConfig(func(c *continuity.Config) { c.PlannerEnabled = true })

	instID := uuid.New()
	baseCtx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, instID.String())
	baseCtx = context.WithValue(baseCtx, requestcontext.APIKeyIDContextKey{}, "key-test")
	baseCtx = router.WithStrategy(baseCtx, router.StrategyHMMEmbedding)

	// Turn 1: pins claude-sonnet-4-5 (Mid tier).
	turn1Body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hello"}]}`)
	req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(string(turn1Body)))
	rec1 := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(baseCtx, turn1Body, rec1, req1))
	require.Equal(t, "claude-sonnet-4-5", rec1.Header().Get(requestcontext.HeaderRouterModel))

	// Turn 2: customer excludes claude-sonnet-4-5; fresh scorer picks lower-tier claude-haiku-4-5.
	turn2Ctx := context.WithValue(baseCtx, requestcontext.InstallationExcludedModelsContextKey{}, []string{"claude-sonnet-4-5"})
	turn2Body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"ok"},{"role":"user","content":"now do step 2"}]}`)
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(string(turn2Body)))
	rec2 := httptest.NewRecorder()
	require.NoError(t, svc.ProxyMessages(turn2Ctx, turn2Body, rec2, req2))

	assert.Equal(t, "claude-haiku-4-5", rec2.Header().Get(requestcontext.HeaderRouterModel), "must never serve a customer-excluded session pin")
}
