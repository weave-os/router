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
	assert.Zero(t, records[0].ReservedUSDMicros, "no other reservation was outstanding before this claim")
	assert.Equal(t, int64(1_000_000-100_000), records[0].HeadroomUSDMicros,
		"headroom is the space before this claim, not after it")
	assert.Equal(t, records[0].LimitUSDMicros-records[0].SpentUSDMicros, records[0].HeadroomUSDMicros)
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

// runDecisionCap drives one request through the cap middleware against repo and
// returns the single decision it recorded.
func runDecisionCap(t *testing.T, repo *stubBillingRepo, recorder *capturingDecisionRecorder, orgID string) billing.OrgSpendDecisionRecord {
	t.Helper()
	svc := billing.NewService(repo).WithOrgSpendDecisionRecorder(recorder)
	engine := gin.New()
	engine.POST("/v1/messages", func(c *gin.Context) {
		withInstallation(c, orgID)
		middleware.WithOrgMonthlySpendCap(svc, credentials.RequestHasCustomerFunding)(c)
		if c.IsAborted() {
			return
		}
		c.Status(http.StatusOK)
	})
	engine.ServeHTTP(httptest.NewRecorder(), concurrencyRequest(t.Context()))
	require.Eventually(t, func() bool { return len(recorder.snapshot()) == 1 }, waitForDecision, pollDecision)
	return recorder.snapshot()[0]
}

// A decision row must describe the state admission was decided against: the
// outstanding reservations and headroom *before* this request's claim, not the
// post-claim totals. Logging ClaimedMicros as the org's outstanding reservations
// reports a headroom the org never had, so a replay cannot tell how close the
// cap actually was.
func TestOrgMonthlySpendCap_DecisionRecordsPreAdmissionReservationsAndHeadroom(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const (
		capMicros      = int64(1_000_000)
		spentMicros    = int64(100_000)
		reservedBefore = int64(600_000)
	)
	limit := capMicros
	recorder := &capturingDecisionRecorder{}
	repo := &stubBillingRepo{orgMonthSpent: spentMicros, orgMonthReserved: reservedBefore, orgMonthLimit: &limit}

	record := runDecisionCap(t, repo, recorder, "org-outstanding-admitted")

	require.Equal(t, billing.OrgSpendDecisionAdmitted, record.Kind)
	assert.Equal(t, reservedBefore, record.ReservedUSDMicros,
		"an admitted row records the reservations outstanding before its own claim")
	assert.Equal(t, capMicros-spentMicros-reservedBefore, record.HeadroomUSDMicros,
		"headroom is limit - spent - reservations outstanding before admission")
	assert.Equal(t, record.LimitUSDMicros-record.SpentUSDMicros-record.ReservedUSDMicros, record.HeadroomUSDMicros,
		"headroom must reconcile with the recorded limit, spend and reservations")
}

func TestOrgMonthlySpendCap_RefusedDecisionRecordsOutstandingReservations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const (
		capMicros      = int64(1_000_000)
		spentMicros    = int64(900_000)
		reservedBefore = int64(95_000)
	)
	limit := capMicros
	recorder := &capturingDecisionRecorder{}
	repo := &stubBillingRepo{orgMonthSpent: spentMicros, orgMonthReserved: reservedBefore, orgMonthLimit: &limit}

	record := runDecisionCap(t, repo, recorder, "org-outstanding-refused")

	require.Equal(t, billing.OrgSpendDecisionRefused, record.Kind)
	assert.Equal(t, reservedBefore, record.ReservedUSDMicros,
		"a refused row records the reservations still outstanding, not zero")
	assert.Equal(t, capMicros-spentMicros-reservedBefore, record.HeadroomUSDMicros,
		"a refused row's headroom reflects the holds that caused the refusal")
}

// Regression: a refused request's unit reservation is 0 (nothing was claimed),
// so unit_usd_micros alone cannot tell a tuner what that request was estimated
// to cost. The original cost bound must be preserved on every row, admitted or
// refused, or the refused counterfactual is unusable.
func TestOrgMonthlySpendCap_DecisionPreservesOriginalBound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const capMicros = int64(1_000_000)
	limit := capMicros
	bound := concurrencyBoundMicros()

	admittedRecorder := &capturingDecisionRecorder{}
	admittedRepo := &stubBillingRepo{orgMonthSpent: 0, orgMonthLimit: &limit}
	admitted := runDecisionCap(t, admittedRepo, admittedRecorder, "org-bound-admitted")
	require.Equal(t, billing.OrgSpendDecisionAdmitted, admitted.Kind)
	assert.Equal(t, bound, admitted.BoundUSDMicros, "the estimate is the bound the middleware computed")

	refusedRecorder := &capturingDecisionRecorder{}
	refusedRepo := &stubBillingRepo{orgMonthSpent: 900_000, orgMonthReserved: 95_000, orgMonthLimit: &limit}
	refused := runDecisionCap(t, refusedRepo, refusedRecorder, "org-bound-refused")
	require.Equal(t, billing.OrgSpendDecisionRefused, refused.Kind)
	assert.Equal(t, bound, refused.BoundUSDMicros, "a refused row keeps the estimate even though its unit is 0")
	assert.Zero(t, refused.UnitUSDMicros, "a refused claim reserved nothing")
}

// Regression: the decision row's month must be the reservation's own bucket, so
// a decision admitted just before a UTC month rollover but written afterwards
// (the write is asynchronous) is not misfiled into the next month.
func TestOrgMonthlySpendCap_DecisionCarriesReservationMonth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	limit := int64(1_000_000)
	recorder := &capturingDecisionRecorder{}
	repo := &stubBillingRepo{orgMonthSpent: 0, orgMonthLimit: &limit}
	repo.orgMonthBucket = time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	record := runDecisionCap(t, repo, recorder, "org-bucket")
	assert.True(t, record.Month.Equal(repo.orgMonthBucket),
		"the decision carries the reservation's bucket, not the write-time month")
}
