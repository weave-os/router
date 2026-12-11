package proxy_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
)

type ctxAwareHistoryPinStore struct {
	*historyRowPinStore
	pinsMu sync.Mutex
	pins   map[string]sessionpin.Pin
}

func newCtxAwareHistoryPinStore() *ctxAwareHistoryPinStore {
	s := newHistoryRowPinStore()
	return &ctxAwareHistoryPinStore{historyRowPinStore: s, pins: map[string]sessionpin.Pin{}}
}

func (s *ctxAwareHistoryPinStore) Get(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string) (sessionpin.Pin, bool, error) {
	if err := ctx.Err(); err != nil {
		return sessionpin.Pin{}, false, err
	}
	if !strings.HasSuffix(role, "_hmm_history") {
		s.pinsMu.Lock()
		pin, ok := s.pins[role]
		s.pinsMu.Unlock()
		return pin, ok, nil
	}
	return s.historyRowPinStore.Get(ctx, key, role)
}

func (s *ctxAwareHistoryPinStore) Upsert(ctx context.Context, p sessionpin.Pin) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !strings.HasSuffix(p.Role, "_hmm_history") {
		s.pinsMu.Lock()
		s.pins[p.Role] = p
		s.pinsMu.Unlock()
	}
	return s.historyRowPinStore.Upsert(ctx, p)
}

func (s *ctxAwareHistoryPinStore) UpdateUsage(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, usage sessionpin.Usage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.historyRowPinStore.UpdateUsage(ctx, key, role, usage)
}

type blockingDeadlineRouter struct {
	fallbackAfter int
	calls         int
	decision      router.Decision
}

func (r *blockingDeadlineRouter) Route(ctx context.Context, _ router.Request) (router.Decision, error) {
	r.calls++
	if r.calls <= r.fallbackAfter {
		return r.decision, nil
	}
	<-ctx.Done()
	return router.Decision{}, fmt.Errorf("hmm_embedding: sidecar decide: %w: %w", ctx.Err(), router.ErrHMMUnavailable)
}

func newDeadlineFallbackSvc(strategy router.Strategy, strategyRouter router.Router, store sessionpin.Store, defaultModel string) *proxy.Service {
	return newHMMRouteDecisionSvc(&fakeRouter{}, store).
		WithPiHandoffSecret(routeUsageTestSecret).
		WithPolicyDeadlineFallback(true).
		WithPolicyDeadlineDefaultModel(defaultModel).
		WithPolicyStrategy(policy.StrategySpec{
			Strategy: strategy,
			Router:   strategyRouter,
			Capabilities: policy.Capabilities{
				SchemaVersion:                 policy.SchemaVersionV1,
				AuthoritativePerTurnSelection: strategy == router.StrategyDecisionModel,
			},
		})
}

func TestRouteAnthropicRequest_ExpiredDeadlineFallbackStillPersistsHistoryAndMintsUsageToken(t *testing.T) {
	t.Run("tier-3 default fallback", func(t *testing.T) {
		store := newCtxAwareHistoryPinStore()
		svc := newDeadlineFallbackSvc(router.StrategyHMMEmbedding, &blockingDeadlineRouter{}, store, "claude-sonnet-5-5")
		baseCtx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
		baseCtx = router.WithStrategy(baseCtx, router.StrategyHMMEmbedding)

		deadlineCtx, cancel := context.WithTimeout(baseCtx, 20*time.Millisecond)
		defer cancel()

		routed, err := svc.RouteAnthropicRequest(deadlineCtx, []byte(pinTestBody), headers)
		require.NoError(t, err)
		require.ErrorIs(t, deadlineCtx.Err(), context.DeadlineExceeded)
		assert.Equal(t, "claude-sonnet-5-5", routed.Model)
		require.NotEmpty(t, routed.UsageToken, "compact route deadline fallback must still mint x-weave-route-token")
		assert.Equal(t, "claude-sonnet-5-5", store.historyRow().LastServedModel)

		applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(baseCtx, routed.UsageToken, router.RouteUsageReport{
			Model:       routed.Model,
			InputTokens: 250,
		})
		require.NoError(t, err)
		assert.True(t, applied)
		assert.Equal(t, 250, store.historyRow().LastInputTokens)
	})

	t.Run("session pin fallback", func(t *testing.T) {
		store := newCtxAwareHistoryPinStore()
		firstDecision := hmmRouteDecision("claude-sonnet-5-5", 0.9)
		firstDecision.Metadata.Strategy = string(router.StrategyHMMEmbedding)
		r := &blockingDeadlineRouter{fallbackAfter: 1, decision: firstDecision}
		svc := newDeadlineFallbackSvc(router.StrategyHMMEmbedding, r, store, "")
		baseCtx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)
		baseCtx = router.WithStrategy(baseCtx, router.StrategyHMMEmbedding)

		first, err := svc.RouteAnthropicRequest(baseCtx, []byte(pinTestBody), headers)
		require.NoError(t, err)
		require.Equal(t, "claude-sonnet-5-5", first.Model)
		require.NotEmpty(t, first.UsageToken)
		firstHist := store.historyRow()
		firstEnded := firstHist.LastTurnEndedAt
		require.NoError(t, store.Upsert(baseCtx, sessionpin.Pin{
			SessionKey:      firstHist.SessionKey,
			Role:            "default_high",
			Model:           "claude-sonnet-5-5",
			Provider:        "anthropic",
			Strategy:        router.StrategyHMMEmbedding,
			PinnedUntil:     time.Now().Add(time.Hour),
			LastTurnEndedAt: firstEnded,
		}))

		time.Sleep(2 * time.Millisecond)
		deadlineCtx, cancel := context.WithTimeout(baseCtx, 20*time.Millisecond)
		defer cancel()

		second, err := svc.RouteAnthropicRequest(deadlineCtx, []byte(pinTestBody), headers)
		require.NoError(t, err)
		require.ErrorIs(t, deadlineCtx.Err(), context.DeadlineExceeded)
		assert.Equal(t, "claude-sonnet-5-5", second.Model)
		require.NotEmpty(t, second.UsageToken, "compact route pin fallback must still mint x-weave-route-token")
		assert.Equal(t, "claude-sonnet-5-5", store.historyRow().LastServedModel)
		assert.True(t, store.historyRow().LastTurnEndedAt.After(firstEnded))

		applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(baseCtx, second.UsageToken, router.RouteUsageReport{
			Model:       second.Model,
			InputTokens: 410,
		})
		require.NoError(t, err)
		assert.True(t, applied)
		assert.Equal(t, 410, store.historyRow().LastInputTokens)
	})
}
