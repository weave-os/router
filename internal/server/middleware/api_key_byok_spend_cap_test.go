package middleware_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func covNone(context.Context, http.Header, string) bool { return false }
func covAll(context.Context, http.Header, string) bool  { return true }

// runByokSpendCap drives WithAPIKeySpendCap (which also enforces the BYOK cap)
// with a synthetic api key and an injected subscription-coverage predicate,
// mirroring runSpendCap in api_key_spend_cap_test.go. The credit-cap fields on
// the stub are left unset, so the credit branch is a no-op and the BYOK branch
// is what the request reaches.
func runByokSpendCap(t *testing.T, keyID string, repo *stubBillingRepo, coverage credentials.SubscriptionCoverage) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := billing.NewService(repo)
	engine := gin.New()
	reached := false
	engine.GET("/v1/messages", func(c *gin.Context) {
		if keyID != "" {
			c.Set("router_api_key", &auth.APIKey{ID: keyID})
		}
		middleware.WithAPIKeySpendCap(svc, credentials.RequestHasCustomerFunding, coverage)(c)
		if c.IsAborted() {
			return
		}
		reached = true
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/messages", nil)
	engine.ServeHTTP(w, req)
	return w, reached
}

func TestAPIKeyByokSpendCap_UncappedPassesThrough(t *testing.T) {
	// Found key, nil BYOK cap → never blocked regardless of BYOK spend. This is
	// the default for every key until an operator sets a cap, so the gate is
	// inert out of the box.
	w, reached := runByokSpendCap(t, "k1", &stubBillingRepo{byokSpendFound: true, byokCapMicros: nil, byokSpendMicros: 999_999_999}, covNone)
	assert.True(t, reached, "a key with no BYOK cap is never blocked")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAPIKeyByokSpendCap_UnderCapPassesThrough(t *testing.T) {
	w, reached := runByokSpendCap(t, "k2", &stubBillingRepo{byokSpendFound: true, byokCapMicros: capPtr(1_000_000), byokSpendMicros: 999_999}, covNone)
	assert.True(t, reached, "BYOK spend just under the cap still routes")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAPIKeyByokSpendCap_AtCapNoSubscriptionRejected(t *testing.T) {
	// A BYOK key at its cap with no covering subscription is refused. The
	// exemption is subscription coverage only, so the BYOK credential cannot
	// exempt its own over-cap request.
	w, reached := runByokSpendCap(t, "k3", &stubBillingRepo{byokSpendFound: true, byokCapMicros: capPtr(1_000_000), byokSpendMicros: 1_000_000}, covNone)
	assert.False(t, reached, "BYOK spend at the cap blocks the request when no subscription covers it")
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
	assert.Contains(t, w.Body.String(), "key_spend_cap_reached")
	assert.Contains(t, w.Body.String(), "byok_spend_cap_usd_micros")
}

func TestAPIKeyByokSpendCap_AtCapCoveringSubscriptionServes(t *testing.T) {
	// A covering subscription exempts the over-cap turn: it serves on the
	// subscription rather than 402, matching the credit cap's behaviour.
	w, reached := runByokSpendCap(t, "k4", &stubBillingRepo{byokSpendFound: true, byokCapMicros: capPtr(1_000_000), byokSpendMicros: 1_000_000}, covAll)
	assert.True(t, reached, "a subscription-covered turn passes even at the BYOK cap")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAPIKeyByokSpendCap_KeyNotFoundPassesThrough(t *testing.T) {
	// Key deleted mid-request (found=false) → no cap to enforce, allow through.
	w, reached := runByokSpendCap(t, "k5", &stubBillingRepo{byokSpendFound: false}, covNone)
	assert.True(t, reached)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAPIKeyByokSpendCap_ReadErrorFailsClosed(t *testing.T) {
	// A repo read error must fail closed (503), like the credit cap gate — a cap
	// that lets requests through on read errors is an unbounded-spend hole.
	w, reached := runByokSpendCap(t, "k6", &stubBillingRepo{byokSpendErr: errors.New("conn refused")}, covNone)
	assert.False(t, reached)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestAPIKeyByokSpendCap_NoKeyPassesThrough(t *testing.T) {
	// Admin/cookie paths carry no api key on context; the check is a no-op.
	w, reached := runByokSpendCap(t, "", &stubBillingRepo{}, covNone)
	assert.True(t, reached)
	assert.Equal(t, http.StatusOK, w.Code)
}
