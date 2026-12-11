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

func concurrencyRequest(ctx context.Context) *http.Request {
	body := []byte(`{"model":"claude-haiku-4-5","max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`)
	return httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", bytes.NewReader(body))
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
	// Claims clamp into the remaining headroom until it is exhausted, so the live
	// reservations fill the cap exactly: one more and none is admitted, one fewer
	// and the gate refused too much.
	assert.Equal(t, concurrencyCapMicros, reserved,
		"live reservations must fill the cap exactly, never exceed it")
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
	// Recovery sits outside the cap middleware, exactly as in server.go, so a
	// downstream panic unwinds past c.Next() and only the deferred release frees
	// the hold.
	engine.Use(gin.Recovery())
	engine.POST("/v1/messages",
		func(c *gin.Context) {
			withInstallation(c, "org-panic")
			c.Next()
		},
		func(c *gin.Context) {
			middleware.WithOrgMonthlySpendCap(svc, credentials.RequestHasCustomerFunding)(c)
			if c.IsAborted() {
				return
			}
			panic("downstream handler failed")
		},
	)

	engine.ServeHTTP(httptest.NewRecorder(), concurrencyRequest(t.Context()))

	repo.mu.Lock()
	reserved := repo.orgMonthReserved
	repo.mu.Unlock()
	assert.Zero(t, reserved, "a recovered panic must still release the reservation")
}
