package proxy_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
)

var errSyntheticResponseSessionLink = errors.New("synthetic response-link write failure")

type failOnceResponseLinkStore struct {
	*historyRowPinStore
	linkAttempts   int
	usageUpdateCnt int
}

func (s *failOnceResponseLinkStore) LinkResponseSession(ctx context.Context, installationID uuid.UUID, digest [sessionpin.ResponseDigestLen]byte, key [sessionpin.SessionKeyLen]byte, ttl time.Duration) error {
	s.linkAttempts++
	if s.linkAttempts == 1 {
		return errSyntheticResponseSessionLink
	}
	return s.historyRowPinStore.LinkResponseSession(ctx, installationID, digest, key, ttl)
}

func (s *failOnceResponseLinkStore) UpdateUsage(ctx context.Context, key [sessionpin.SessionKeyLen]byte, role string, usage sessionpin.Usage) error {
	s.usageUpdateCnt++
	return s.historyRowPinStore.UpdateUsage(ctx, key, role, usage)
}

func TestRecordRouteUsage_RetriesFailedResponseSessionLink(t *testing.T) {
	h, ctx := newResponsesContinuationHarness(t)
	store := &failOnceResponseLinkStore{historyRowPinStore: h.store}
	h.svc = newOpenModelRouteDecisionSvc(h.fr, store).WithPiHandoffSecret(routeUsageTestSecret)

	first, firstRow := h.route(ctx, routeDecisionResponsesBody)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)
	initialUpdates := store.usageUpdateCnt

	report := router.RouteUsageReport{
		Model:        first.Model,
		InputTokens:  120,
		OutputTokens: 30,
		ResponseID:   "resp_link_retry",
	}
	usage := proxy.NewRouteUsageRecorder(h.svc)

	// First callback fails on response-session link write: claim must be released and history left untouched.
	applied, err := usage.RecordRouteUsage(ctx, first.UsageToken, report)
	require.ErrorIs(t, err, errSyntheticResponseSessionLink)
	assert.False(t, applied)
	assert.Equal(t, 1, store.linkAttempts)
	assert.Equal(t, initialUpdates, store.usageUpdateCnt, "failed link write must not apply usage before retry")
	assert.Zero(t, store.historyRow().LastInputTokens)

	// Retry with the same token succeeds, writes the link, and applies usage once.
	applied, err = usage.RecordRouteUsage(ctx, first.UsageToken, report)
	require.NoError(t, err)
	assert.True(t, applied)
	assert.Equal(t, 2, store.linkAttempts)
	assert.Equal(t, initialUpdates+1, store.usageUpdateCnt, "usage must be applied exactly once across retry")
	row := store.historyRow()
	assert.Equal(t, []int{120, 30}, []int{row.LastInputTokens, row.LastOutputTokens})

	// Subsequent duplicate delivery is a completed no-op.
	applied, err = usage.RecordRouteUsage(ctx, first.UsageToken, report)
	require.NoError(t, err)
	assert.False(t, applied)
	assert.Equal(t, 2, store.linkAttempts)
	assert.Equal(t, initialUpdates+1, store.usageUpdateCnt)

	// Continuation with previous_response_id resumes the original session under the same scope only.
	_, continuedRow := h.route(ctx, responsesContinuationBody(report.ResponseID))
	assert.Equal(t, firstRow.SessionKey, continuedRow.SessionKey)

	otherCredentialCtx := context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "key-2")
	_, otherCredentialRow := h.route(otherCredentialCtx, responsesContinuationBody(report.ResponseID))
	assert.NotEqual(t, firstRow.SessionKey, otherCredentialRow.SessionKey, "stored response scope must still isolate other credentials")
}
