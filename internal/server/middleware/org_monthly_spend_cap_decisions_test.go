package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	waitForDecision = 2 * time.Second
	pollDecision    = 5 * time.Millisecond
)

type capturingDecisionRecorder struct {
	mu      sync.Mutex
	records []billing.OrgSpendDecisionRecord
}

func (r *capturingDecisionRecorder) RecordOrgSpendDecision(_ context.Context, in billing.OrgSpendDecisionRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, in)
	return nil
}

func (r *capturingDecisionRecorder) snapshot() []billing.OrgSpendDecisionRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]billing.OrgSpendDecisionRecord(nil), r.records...)
}

func TestOrgMonthlySpendCap_RecordsAdmittedAndRefusedDecisions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := &capturingDecisionRecorder{}
	limit := int64(1_000_000)
	repo := &stubBillingRepo{orgMonthSpent: 1_000_000, orgMonthLimit: &limit}
	svc := billing.NewService(repo).WithOrgSpendDecisionRecorder(recorder)

	run := func() *httptest.ResponseRecorder {
		engine := gin.New()
		engine.Use(observability.Middleware())
		engine.GET("/v1/messages", func(c *gin.Context) {
			withInstallation(c, "org-decisions")
			middleware.WithOrgMonthlySpendCap(svc, credentials.RequestHasCustomerFunding)(c)
			if c.IsAborted() {
				return
			}
			c.Status(http.StatusOK)
		})
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil))
		return w
	}

	// spend at the cap leaves zero headroom, so the claim is refused; the
	// refusal is still recorded because it is the counterfactual a tuner needs.
	refused := run()
	require.Equal(t, http.StatusPaymentRequired, refused.Code)

	// The record is written on a background goroutine so it never delays the
	// response; wait for it.
	require.Eventually(t, func() bool { return len(recorder.snapshot()) == 1 }, waitForDecision, pollDecision)
	records := recorder.snapshot()
	require.Len(t, records, 1)
	assert.Equal(t, billing.OrgSpendDecisionRefused, records[0].Kind)
	assert.Equal(t, "org-decisions", records[0].OrganizationID)
	assert.Equal(t, int64(1_000_000), records[0].LimitUSDMicros)
	assert.Equal(t, int64(1_000_000), records[0].SpentUSDMicros)
	assert.Equal(t, int64(0), records[0].HeadroomUSDMicros)
	assert.Equal(t, int64(0), records[0].UnitUSDMicros, "a refused claim holds nothing")
	assert.NotEmpty(t, records[0].RequestID)
}

func TestOrgMonthlySpendCap_RecordsAdmittedWithHeadroom(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := &capturingDecisionRecorder{}
	limit := int64(1_000_000)
	repo := &stubBillingRepo{orgMonthSpent: 100_000, orgMonthLimit: &limit}
	svc := billing.NewService(repo).WithOrgSpendDecisionRecorder(recorder)

	engine := gin.New()
	engine.GET("/v1/messages", func(c *gin.Context) {
		withInstallation(c, "org-admitted")
		middleware.WithOrgMonthlySpendCap(svc, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil))
	require.Equal(t, http.StatusOK, w.Code)

	require.Eventually(t, func() bool { return len(recorder.snapshot()) == 1 }, waitForDecision, pollDecision)
	records := recorder.snapshot()
	require.Len(t, records, 1)
	assert.Equal(t, billing.OrgSpendDecisionAdmitted, records[0].Kind)
	assert.Equal(t, int64(100_000), records[0].SpentUSDMicros)
	assert.Positive(t, records[0].UnitUSDMicros, "an admitted claim holds a positive amount")
	assert.Equal(t, int64(1_000_000-100_000)-records[0].UnitUSDMicros, records[0].HeadroomUSDMicros)
}

func TestOrgMonthlySpendCap_SubscriptionServedCapReachedRecordsNoRefusal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := &capturingDecisionRecorder{}
	limit := int64(1_000_000)
	repo := &stubBillingRepo{orgMonthSpent: 1_000_000, orgMonthLimit: &limit}
	svc := billing.NewService(repo).WithOrgSpendDecisionRecorder(recorder)

	engine := gin.New()
	engine.GET("/v1/messages", func(c *gin.Context) {
		withUsageBypassInstallation(c, "org-subscribed")
		middleware.WithOrgMonthlySpendCap(svc, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil)
	req.Header.Set("Authorization", "Bearer sk-ant-oat-abc123")
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "the subscription lane serves the cap-reached turn")

	// The turn was served, so it must not be logged as a refusal: a refused row
	// is the counterfactual a tuner replays, and this one was not refused.
	require.Never(t, func() bool { return len(recorder.snapshot()) > 0 }, waitForDecision, pollDecision,
		"a subscription-served turn is not a refusal")
}

func TestOrgMonthlySpendCap_UncappedRecordsNothing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := &capturingDecisionRecorder{}
	repo := &stubBillingRepo{orgMonthSpent: 5_000_000, orgMonthLimit: nil}
	svc := billing.NewService(repo).WithOrgSpendDecisionRecorder(recorder)

	engine := gin.New()
	engine.GET("/v1/messages", func(c *gin.Context) {
		withInstallation(c, "org-uncapped")
		middleware.WithOrgMonthlySpendCap(svc, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil))
	require.Equal(t, http.StatusOK, w.Code)
	// Decision records are written on a background goroutine; watch a bounded
	// window so a regression that records uncapped orgs cannot land after an
	// immediate Empty check.
	require.Never(t, func() bool { return len(recorder.snapshot()) > 0 }, waitForDecision, pollDecision,
		"an uncapped org contributes no decision rows")
}
