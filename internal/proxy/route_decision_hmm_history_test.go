package proxy_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type historyRowPinStore struct {
	*fakePinStore
	rowsMu sync.Mutex
	rows   map[string]sessionpin.Pin
}

func newHistoryRowPinStore() *historyRowPinStore {
	return &historyRowPinStore{fakePinStore: newFakePinStore(), rows: map[string]sessionpin.Pin{}}
}

func (s *historyRowPinStore) Get(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string) (sessionpin.Pin, bool, error) {
	if !strings.HasSuffix(role, "_hmm_history") {
		return s.fakePinStore.Get(ctx, key, role)
	}
	s.rowsMu.Lock()
	defer s.rowsMu.Unlock()
	row, ok := s.rows[role]
	return row, ok, nil
}

func (s *historyRowPinStore) Upsert(ctx context.Context, p sessionpin.Pin) error {
	if strings.HasSuffix(p.Role, "_hmm_history") {
		s.rowsMu.Lock()
		existing := s.rows[p.Role]
		p.LastServedModel, p.LastTurnEndedAt = existing.LastServedModel, existing.LastTurnEndedAt
		p.LastInputTokens, p.LastCachedReadTokens, p.LastCachedWriteTokens, p.LastOutputTokens = existing.LastInputTokens, existing.LastCachedReadTokens, existing.LastCachedWriteTokens, existing.LastOutputTokens
		s.rows[p.Role] = p
		s.rowsMu.Unlock()
	}
	return s.fakePinStore.Upsert(ctx, p)
}

func (s *historyRowPinStore) UpdateUsage(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, usage sessionpin.Usage) error {
	s.rowsMu.Lock()
	defer s.rowsMu.Unlock()
	if row, ok := s.rows[role]; ok {
		if link := usage.ResponseLink; link != nil {
			if err := s.LinkResponseSession(ctx, link.InstallationID, link.Digest, key, link.TTL); err != nil {
				return err
			}
		}
		row.LastServedModel, row.LastTurnEndedAt = usage.ServedModel, usage.EndedAt
		row.LastInputTokens, row.LastCachedReadTokens, row.LastCachedWriteTokens, row.LastOutputTokens = usage.InputTokens, usage.CachedReadTokens, usage.CachedWriteTokens, usage.OutputTokens
		s.rows[role] = row
	}
	return s.fakePinStore.UpdateUsage(ctx, key, role, usage)
}

func (s *historyRowPinStore) historyRow() sessionpin.Pin {
	s.rowsMu.Lock()
	defer s.rowsMu.Unlock()
	for _, row := range s.rows {
		return row
	}
	return sessionpin.Pin{}
}

func hmmRouteDecision(model string, confidence float32) router.Decision {
	return router.Decision{Provider: providers.ProviderAnthropic, Model: model, Reason: "hmm_policy(classifier 'standard')", Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMM), ChosenScore: confidence}}
}

func newHMMRouteDecisionSvc(fr *fakeRouter, store sessionpin.Store) *proxy.Service {
	return proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())
}

func TestRouteAnthropicRequest_CompactHMMSessionStaysOnItsFirstTurnModel(t *testing.T) {
	store := newHistoryRowPinStore()
	fr := &fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}
	svc := newHMMRouteDecisionSvc(fr, store)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	first, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Equal(t, "claude-sonnet-5-5", first.Model)
	require.Eventually(t, func() bool { return store.historyRow().Role != "" }, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, "claude-sonnet-5-5", store.historyRow().LastServedModel)
	assert.False(t, store.historyRow().LastTurnEndedAt.IsZero())

	fr.decision = hmmRouteDecision("claude-opus-5-5", 0.2)
	second, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", second.Model)
}

func TestRouteAnthropicRequest_CompactHMMDecisionRecordsNoTokenUsage(t *testing.T) {
	store := newHistoryRowPinStore()
	svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}, store)
	ctx, headers := routeDecisionCtx(flags.RouteDecisionFormatCompact)

	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().Role != "" }, 2*time.Second, 10*time.Millisecond)
	row := store.historyRow()
	assert.Zero(t, row.LastInputTokens+row.LastCachedReadTokens+row.LastCachedWriteTokens+row.LastOutputTokens)
}
