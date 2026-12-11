package middleware_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/refusal"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fundingDryRunPath = "/validate/funding/messages"

func runFundingDryRun(t *testing.T, creditsAllowed bool, funding credentials.CustomerFunding) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := billing.NewService(&stubBillingRepo{balance: -1})
	routeFunding := middleware.FundingForRoute(requestcontext.RoutePathMessages, funding)
	engine := gin.New()
	reached := false
	engine.GET(fundingDryRunPath, func(c *gin.Context) {
		c.Set("router_installation", &auth.Installation{ID: "00000000-0000-0000-0000-000000000001", ExternalID: "org_x", WeaveCreditInferenceEnabled: creditsAllowed})
		for _, handler := range []gin.HandlerFunc{middleware.WithBalanceCheck(svc, 0, routeFunding), middleware.RequireFundingWhenCreditsDenied(routeFunding)} {
			handler(c)
			if c.IsAborted() {
				return
			}
		}
		reached = true
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, fundingDryRunPath, nil))
	return w, reached
}

func TestFundingDryRun_CreditsDeniedWithoutCustomerFundingIsRefused(t *testing.T) {
	w, reached := runFundingDryRun(t, false, func(context.Context, http.Header, string, bool) bool { return false })

	require.False(t, reached)
	assert.Equal(t, http.StatusPaymentRequired, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, refusal.WeaveCreditsDisabled.Contract().Code, body["error"])
	assert.Equal(t, refusal.ProvidersURL, body["providers_url"])
}

func TestFundingDryRun_CreditsDeniedWithCustomerFundingIsServable(t *testing.T) {
	_, reached := runFundingDryRun(t, false, func(context.Context, http.Header, string, bool) bool { return true })

	assert.True(t, reached)
}

func TestFundingDryRun_FundingIsJudgedForTheInferenceSurface(t *testing.T) {
	var seen []string
	w, reached := runFundingDryRun(t, true, func(_ context.Context, _ http.Header, routePath string, _ bool) bool {
		seen = append(seen, routePath)
		return routePath == requestcontext.RoutePathMessages
	})

	assert.True(t, reached, "a linked plan that covers /v1/messages must pass the depleted-balance gate; got %d", w.Code)
	require.NotEmpty(t, seen)
	for _, routePath := range seen {
		assert.Equal(t, requestcontext.RoutePathMessages, routePath)
	}
}

func TestFundingDryRun_OwedByokFeeDoesNotDisqualifyByok(t *testing.T) {
	byokUnlessFeeOwed := func(_ context.Context, _ http.Header, _ string, byokFeeOwed bool) bool {
		return !byokFeeOwed
	}
	w, reached := runFundingDryRun(t, false, byokUnlessFeeOwed)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, reached)
}

func runSharedKeyFundingDryRun(t *testing.T, poolPlan entitlement.Plan, credentialSubjectID, email string, entitlements entitlement.EntitlementRepository, allowances *stubAllowances) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	const routerToken = "rk_shared_funding_dry_run"
	hash, prefix, suffix := auth.APITokenFingerprint(routerToken)
	poolSubjectID := ""
	if poolPlan != "" {
		poolSubjectID = callerPoolSubjectID
	}
	apiKey := &auth.APIKey{
		ID:                  "key-shared-funding",
		InstallationID:      callerInstallationID,
		CredentialSubjectID: credentialSubjectID,
		KeyHash:             hash,
		KeyPrefix:           prefix,
		KeySuffix:           suffix,
	}
	installation := &auth.Installation{
		ID:                          callerInstallationID,
		ExternalID:                  "org_shared_plan",
		PoolSubjectID:               poolSubjectID,
		WeaveCreditInferenceEnabled: false,
	}
	repo := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{hash: {apiKey: apiKey, installation: installation}}}
	authSvc := auth.NewService(fakeInstallationRepository{}, repo, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now).
		WithCredentialSubjectLookup(teamEmails())
	if allowances == nil {
		allowances = &stubAllowances{}
	}
	allowanceSvc := entitlement.NewService(entitlements, allowances).WithClock(func() time.Time { return allowanceNow })
	billingSvc := billing.NewService(&stubBillingRepo{balance: -1})
	noFunding := middleware.FundingForRoute(requestcontext.RoutePathMessages, func(context.Context, http.Header, string, bool) bool { return false })

	engine := gin.New()
	engine.GET(fundingDryRunPath,
		middleware.WithAuth(authSvc, false),
		middleware.WithCallerSubscriber(authSvc),
		middleware.WithSubscriberAllowance(allowanceSvc, middleware.CoverageForRoute(requestcontext.RoutePathMessages, credentials.RequestPresentsCoveringSubscription)),
		middleware.WithBalanceCheck(billingSvc, 0, noFunding),
		middleware.RequireFundingWhenCreditsDenied(noFunding),
		func(c *gin.Context) { c.Status(http.StatusOK) },
	)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, fundingDryRunPath, nil)
	req.Header.Set(middleware.RouterKeyHeader, routerToken)
	if email != "" {
		req.Header.Set("X-Weave-User-Email", email)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func TestFundingDryRun_UnresolvedSharedKeySubscriberNamesHeader(t *testing.T) {
	for _, plan := range []struct {
		plan entitlement.Plan
		name string
	}{
		{plan: entitlement.PlanMax, name: "Max"},
		{plan: entitlement.PlanBoost, name: "Boost"},
	} {
		for _, tc := range []struct {
			label string
			email string
		}{
			{label: "missing email", email: ""},
			{label: "unmatched email", email: "stranger@example.test"},
		} {
			t.Run(plan.name+"/"+tc.label, func(t *testing.T) {
				plans := plansBySubject{plans: map[string]entitlement.Plan{callerPoolSubjectID: plan.plan}}
				w := runSharedKeyFundingDryRun(t, plan.plan, "", tc.email, plans, nil)

				assert.Equal(t, http.StatusPaymentRequired, w.Code)
				var body map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
				assert.Equal(t, refusal.WeaveCreditsDisabled.Contract().Code, body["error"])
				assert.Equal(t, refusal.ProvidersURL, body["providers_url"])
				msg, _ := body["message"].(string)
				assert.Contains(t, msg, "X-Weave-User-Email")
				assert.Contains(t, msg, "personal router key")
				assert.Contains(t, msg, plan.name)
			})
		}
	}
}

func TestFundingDryRun_ResolvedOrNonSubscriberKeepsGenericCreditsMessage(t *testing.T) {
	t.Run("non-subscriber installation", func(t *testing.T) {
		w := runSharedKeyFundingDryRun(t, "", "", "", plansBySubject{}, nil)

		assert.Equal(t, http.StatusPaymentRequired, w.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		msg, _ := body["message"].(string)
		assert.NotContains(t, msg, "X-Weave-User-Email")
		assert.Contains(t, msg, "Weave credits are turned off for your organization")
	})

	t.Run("personal key without plan on Max installation", func(t *testing.T) {
		plans := plansBySubject{plans: map[string]entitlement.Plan{callerPoolSubjectID: entitlement.PlanMax}}
		w := runSharedKeyFundingDryRun(t, entitlement.PlanMax, keyOwnerSubjectID, "", plans, nil)

		assert.Equal(t, http.StatusPaymentRequired, w.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		msg, _ := body["message"].(string)
		assert.NotContains(t, msg, "X-Weave-User-Email")
		assert.Contains(t, msg, "Weave credits are turned off for your organization")
	})

	t.Run("shared key with matched subscriber whose allowance is spent", func(t *testing.T) {
		plans := plansBySubject{plans: map[string]entitlement.Plan{callerPoolSubjectID: entitlement.PlanMax, aliceSubjectID: entitlement.PlanMax}}
		spent := &stubAllowances{sixHourConsumed: 1_000_000_000}
		w := runSharedKeyFundingDryRun(t, entitlement.PlanMax, "", "alice@example.test", plans, spent)

		assert.Equal(t, http.StatusPaymentRequired, w.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		msg, _ := body["message"].(string)
		assert.NotContains(t, msg, "X-Weave-User-Email")
		assert.Contains(t, msg, "Weave credits are turned off for your organization")
	})
}
