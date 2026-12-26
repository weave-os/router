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
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSharedKeyFundingDryRun_NamesMemberIdentityWhenPlanNeedsSeat(t *testing.T) {
	for _, plan := range []entitlement.Plan{entitlement.PlanMax, entitlement.PlanBoost} {
		t.Run(string(plan), func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			const routerToken = "rk_shared_allowance"
			hash, prefix, suffix := auth.APITokenFingerprint(routerToken)
			apiKey := &auth.APIKey{ID: "key-shared-allowance", InstallationID: callerInstallationID, KeyHash: hash, KeyPrefix: prefix, KeySuffix: suffix}
			installation := &auth.Installation{ID: callerInstallationID, ExternalID: "org_shared_allowance", PoolSubjectID: callerPoolSubjectID}
			repo := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{hash: {apiKey: apiKey, installation: installation}}}
			authSvc := auth.NewService(fakeInstallationRepository{}, repo, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now).
				WithCredentialSubjectLookup(teamEmails())
			current := activeSubscriberEntitlement()
			current.Plan = plan
			allowanceSvc := entitlement.NewService(&stubEntitlements{current: current, found: true}, &stubAllowances{}).
				WithClock(func() time.Time { return allowanceNow })
			billingSvc := billing.NewService(&stubBillingRepo{balance: -1})
			routeFunding := middleware.FundingForRoute(requestcontext.RoutePathMessages, func(context.Context, http.Header, string, bool) bool { return false })

			engine := gin.New()
			engine.Use(
				middleware.WithAuth(authSvc, false),
				middleware.WithCallerSubscriber(authSvc),
				middleware.WithSubscriberAllowance(allowanceSvc, credentials.RequestPresentsCoveringSubscription),
				middleware.WithBalanceCheck(billingSvc, 0, routeFunding),
				middleware.RequireFundingWhenCreditsDenied(routeFunding),
			)
			engine.GET(fundingDryRunPath, func(c *gin.Context) { c.Status(http.StatusOK) })

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, fundingDryRunPath, nil)
			req.Header.Set(middleware.RouterKeyHeader, routerToken)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)

			require.Equal(t, http.StatusPaymentRequired, recorder.Code)
			var body map[string]any
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
			message, _ := body["message"].(string)
			assert.Contains(t, message, "X-Weave-User-Email")
			assert.Contains(t, message, "personal router key")
		})
	}
}

func TestSharedKeyBalanceGate_NamesMemberIdentityWhenPlanNeedsSeat(t *testing.T) {
	for _, plan := range []entitlement.Plan{entitlement.PlanMax, entitlement.PlanBoost} {
		t.Run(string(plan), func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			const routerToken = "rk_shared_allowance"
			hash, prefix, suffix := auth.APITokenFingerprint(routerToken)
			apiKey := &auth.APIKey{ID: "key-shared-allowance", InstallationID: callerInstallationID, KeyHash: hash, KeyPrefix: prefix, KeySuffix: suffix}
			installation := &auth.Installation{
				ID:                          callerInstallationID,
				ExternalID:                  "org_shared_allowance",
				PoolSubjectID:               callerPoolSubjectID,
				WeaveCreditInferenceEnabled: true,
			}
			repo := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{hash: {apiKey: apiKey, installation: installation}}}
			authSvc := auth.NewService(fakeInstallationRepository{}, repo, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now).
				WithCredentialSubjectLookup(teamEmails())
			current := activeSubscriberEntitlement()
			current.Plan = plan
			allowanceSvc := entitlement.NewService(&stubEntitlements{current: current, found: true}, &stubAllowances{}).
				WithClock(func() time.Time { return allowanceNow })
			billingSvc := billing.NewService(&stubBillingRepo{balance: -1})
			routeFunding := middleware.FundingForRoute(requestcontext.RoutePathMessages, func(context.Context, http.Header, string, bool) bool { return false })

			engine := gin.New()
			engine.Use(
				middleware.WithAuth(authSvc, false),
				middleware.WithCallerSubscriber(authSvc),
				middleware.WithSubscriberAllowance(allowanceSvc, credentials.RequestPresentsCoveringSubscription),
				middleware.WithBalanceCheck(billingSvc, 0, routeFunding),
			)
			engine.GET(fundingDryRunPath, func(c *gin.Context) { c.Status(http.StatusOK) })

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, fundingDryRunPath, nil)
			req.Header.Set(middleware.RouterKeyHeader, routerToken)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)

			require.Equal(t, http.StatusPaymentRequired, recorder.Code)
			var body map[string]any
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
			message, _ := body["message"].(string)
			assert.Contains(t, message, "X-Weave-User-Email")
			assert.Contains(t, message, "personal router key")
			assert.NotContains(t, message, "prepaid credits are depleted")
		})
	}
}
