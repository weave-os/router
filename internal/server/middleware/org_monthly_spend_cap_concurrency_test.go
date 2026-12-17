package middleware_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

// The org monthly spend cap is a "hard cap" on the org's total inference spend
// per UTC month (migration 0037). The gate used to be a check-then-act: it read
// the month-to-date total while the debit landed post-response, so N concurrent
// requests all read the same pre-debit total, all passed, and all debited --
// overshooting the cap by N x a request's cost, unbounded in concurrency.
//
// The fix claims a per-request cost bound and clamps it to the remaining
// headroom, so spent + reserved <= cap at every admission. This drives a burst
// of concurrent admissions whose reservations are all live at once and asserts
// the claimed total never exceeds the cap, and that the burst is refused once
// the headroom is gone rather than all passing.
const (
	concurrencyCapMicros = int64(1_000_000)
	concurrencyRequests  = 200
)

const concurrencyBody = `{"model":"claude-haiku-4-5","max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`

func concurrencyRequest(ctx context.Context) *http.Request {
	return httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", bytes.NewReader([]byte(concurrencyBody)))
}

// concurrencyBoundMicros is the per-request cost bound the cap middleware
// derives for concurrencyBody, computed through the same public estimator so
// the assertions track the pricing instead of a hardcoded figure.
func concurrencyBoundMicros() int64 {
	return billing.EstimateOrgMonthlySpendBoundMicros("claude-haiku-4-5", 4096, len(concurrencyBody)/4)
}

func TestOrgMonthlySpendCap_ConcurrentAdmissionsStayWithinCap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	limit := concurrencyCapMicros
	repo := &stubBillingRepo{orgMonthSpent: 0, orgMonthLimit: &limit}
	svc := billing.NewService(repo)

	engine := gin.New()
	var admitted, rejected atomic.Int32
	settled := make(chan struct{}, concurrencyRequests)
	release := make(chan struct{})

	capGate := middleware.WithOrgMonthlySpendCap(svc, credentials.RequestHasCustomerFunding)
	engine.POST("/v1/messages",
		func(c *gin.Context) {
			withInstallation(c, "org-concurrent")
			c.Next()
		},
		func(c *gin.Context) {
			capGate(c)
			if c.IsAborted() {
				rejected.Add(1)
				settled <- struct{}{}
			}
		},
		func(c *gin.Context) {
			admitted.Add(1)
			settled <- struct{}{}
			<-release
			c.Status(http.StatusOK)
		},
	)

	var wg sync.WaitGroup
	for i := 0; i < concurrencyRequests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			engine.ServeHTTP(httptest.NewRecorder(), concurrencyRequest(t.Context()))
		}()
	}

	for i := 0; i < concurrencyRequests; i++ {
		<-settled
	}
	// Every admitted handler is still blocked on <-release, so its hold is live.
	// Read the reserved counter now, before releasing, to observe the peak.
	repo.mu.Lock()
	reserved := repo.orgMonthReserved
	repo.mu.Unlock()

	close(release)
	wg.Wait()

	admittedN, rejectedN := int(admitted.Load()), int(rejected.Load())
	assert.Positive(t, admittedN, "an org with room under the cap must still admit requests")
	assert.Positive(t, rejectedN, "a burst larger than the cap must be refused once headroom is gone")
	assert.Less(t, admittedN, concurrencyRequests,
		"concurrent admissions must be bounded by the remaining budget, not all pass the check-then-act")
	assert.Equal(t, concurrencyRequests, admittedN+rejectedN,
		"every request is either admitted or refused")
	// Each admitted claim holds the whole request bound, and a claim that could
	// only be funded by clamping into the leftover headroom is refused while
	// another hold is outstanding. So the peak live total is a whole multiple of
	// the bound: it never exceeds the cap, and it never leaves a sliver that a
	// later settlement could not back.
	bound := concurrencyBoundMicros()
	assert.LessOrEqual(t, reserved, concurrencyCapMicros,
		"live reservations must never exceed the cap")
	assert.Zero(t, reserved%bound,
		"live reservations must be whole request bounds, not clamped slivers")
	assert.Equal(t, (concurrencyCapMicros/bound)*bound, reserved,
		"the burst admits whole bounds until the headroom can no longer fund one")
	repo.mu.Lock()
	assert.Zero(t, repo.orgMonthReserved, "every hold is released once the turn completes")
	repo.mu.Unlock()
}

func TestOrgMonthlySpendCap_RecoveredPanicReleasesHold(t *testing.T) {
	gin.SetMode(gin.TestMode)
	limit := concurrencyCapMicros
	repo := &stubBillingRepo{orgMonthSpent: 0, orgMonthLimit: &limit}
	svc := billing.NewService(repo)

	engine := gin.New()
	// Recovery sits outside the cap middleware, exactly as in server.go. The cap
	// middleware and the panicking handler are separate Gin handlers, so the
	// panic unwinds through the middleware's c.Next() and only its deferred
	// release frees the hold.
	engine.Use(gin.Recovery())
	engine.POST("/v1/messages",
		func(c *gin.Context) {
			withInstallation(c, "org-panic")
			c.Next()
		},
		middleware.WithOrgMonthlySpendCap(svc, credentials.RequestHasCustomerFunding),
		func(c *gin.Context) {
			panic("downstream handler failed")
		},
	)

	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, concurrencyRequest(t.Context()))
	assert.Equal(t, http.StatusInternalServerError, recorder.Code, "a panicking downstream handler returns 500")

	repo.mu.Lock()
	reserved := repo.orgMonthReserved
	repo.mu.Unlock()
	assert.Zero(t, reserved, "a recovered panic must still release the reservation")

	// The released headroom must be claimable by a later turn.
	follow, err := svc.ReserveOrgMonthlySpend(t.Context(), "org-panic", limit)
	if err != nil {
		t.Fatalf("reserve after the panic: %v", err)
	}
	assert.True(t, follow.Reserved, "a later turn must claim the capacity the panic released")
}
