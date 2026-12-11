package middleware_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithSubscriberAllowance_ReportsRemainingAllowanceHeaders(t *testing.T) {
	entitlements := &stubEntitlements{current: activeSubscriberEntitlement(), found: true}
	allowances := &stubAllowances{billingConsumed: 12_500_000, weeklyConsumed: 2_500_000, sixHourConsumed: 400_000}
	w, reached, _ := runAllowanceMiddleware(t, entitlements, allowances, subscriberAPIKey())

	require.True(t, reached)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "boost", w.Header().Get("x-router-allowance-plan"))
	assert.Equal(t, "37.500000", w.Header().Get("x-router-allowance-monthly-remaining-usd"))
	assert.Equal(t, "2026-04-01T00:00:00Z", w.Header().Get("x-router-allowance-monthly-resets-at"))
	assert.Equal(t, "7.500000", w.Header().Get("x-router-allowance-weekly-remaining-usd"))
	assert.Equal(t, "1.212904", w.Header().Get("x-router-allowance-six-hour-remaining-usd"))
	assert.Equal(t, "2026-03-14T12:00:00Z", w.Header().Get("x-router-allowance-six-hour-resets-at"))
}

func TestWithSubscriberAllowance_ReportsZeroRemainingWhenAWindowIsSpent(t *testing.T) {
	entitlements := &stubEntitlements{current: activeSubscriberEntitlement(), found: true}
	allowances := &stubAllowances{sixHourConsumed: sixHourAllowance + 1}
	w, _, _ := runAllowanceMiddleware(t, entitlements, allowances, subscriberAPIKey())

	assert.Equal(t, "0.000000", w.Header().Get("x-router-allowance-six-hour-remaining-usd"))
	assert.Equal(t, "2026-03-14T12:00:00Z", w.Header().Get("x-router-allowance-six-hour-resets-at"))
}

func TestWithSubscriberAllowance_OmitsAllowanceHeadersForNonSubscribers(t *testing.T) {
	w, _, _ := runAllowanceMiddleware(t, &stubEntitlements{}, &stubAllowances{}, subscriberAPIKey())

	assert.Empty(t, w.Header().Get("x-router-allowance-plan"))
	assert.Empty(t, w.Header().Get("x-router-allowance-six-hour-remaining-usd"))
}
