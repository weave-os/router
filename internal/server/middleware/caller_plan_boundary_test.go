package middleware_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/router/eligibility"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// plansBySubject projects an entitlement only for the subjects it lists.
type plansBySubject struct {
	plans map[string]entitlement.Plan
	err   error
}

func (plansBySubject) Project(context.Context, entitlement.Entitlement) error { return nil }

func (p plansBySubject) Get(_ context.Context, subscriberID entitlement.SubscriberID) (entitlement.Entitlement, error) {
	if p.err != nil {
		return entitlement.Entitlement{}, p.err
	}
	plan, ok := p.plans[string(subscriberID)]
	if !ok {
		return entitlement.Entitlement{}, entitlement.ErrEntitlementNotFound
	}
	current := activeSubscriberEntitlement()
	current.SubscriberID = subscriberID
	current.Plan = plan
	return current, nil
}

type callerScopeResult struct {
	status     int
	plan       entitlement.Plan
	scoped     bool
	boundary   eligibility.Boundary
	usageReads int
	writes     int
}

func runCallerScope(t *testing.T, gate func(*entitlement.Service) gin.HandlerFunc, plans plansBySubject, credentialSubjectID, email string) callerScopeResult {
	t.Helper()
	gin.SetMode(gin.TestMode)
	const routerToken = "rk_caller_plan_boundary"
	hash, prefix, suffix := auth.APITokenFingerprint(routerToken)
	apiKey := &auth.APIKey{ID: "key-caller-plan-boundary", InstallationID: callerInstallationID, CredentialSubjectID: credentialSubjectID, KeyHash: hash, KeyPrefix: prefix, KeySuffix: suffix}
	installation := &auth.Installation{ID: callerInstallationID, PoolSubjectID: callerPoolSubjectID}
	repo := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{hash: {apiKey: apiKey, installation: installation}}}
	svc := auth.NewService(fakeInstallationRepository{}, repo, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now).
		WithCredentialSubjectLookup(teamEmails())
	allowances := &stubAllowances{}
	allowance := entitlement.NewService(plans, allowances).WithClock(func() time.Time { return allowanceNow })

	var result callerScopeResult
	engine := gin.New()
	engine.Use(middleware.WithAuth(svc, false), middleware.WithCallerSubscriber(svc), gate(allowance))
	engine.POST("/v1/messages", func(c *gin.Context) {
		result.plan, result.scoped = entitlement.ProductScopeFromContext(c.Request.Context())
		result.boundary = entitlement.ModelBoundaryFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})

	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	request.Header.Set(middleware.RouterKeyHeader, routerToken)
	if email != "" {
		request.Header.Set("X-Weave-User-Email", email)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	result.status = recorder.Code
	result.usageReads = allowances.usageReads
	result.writes = allowances.writes
	return result
}

func callerScopeGates() map[string]func(*entitlement.Service) gin.HandlerFunc {
	return map[string]func(*entitlement.Service) gin.HandlerFunc{
		"allowance": func(svc *entitlement.Service) gin.HandlerFunc {
			return middleware.WithSubscriberAllowance(svc, credentials.RequestPresentsCoveringSubscription)
		},
		"product scope": middleware.WithSubscriberProductScope,
	}
}

// A shared key on a Max installation keeps Max's model boundary when the
// caller has no plan of their own, even though credits pay for the turn.
func TestSharedKeyCallerWithoutOwnPlanKeepsTheInstallationPlanBoundary(t *testing.T) {
	plans := plansBySubject{plans: map[string]entitlement.Plan{callerPoolSubjectID: entitlement.PlanMax}}
	for gateName, gate := range callerScopeGates() {
		for name, email := range map[string]string{
			"no email":                        "",
			"unprojected email":               "stranger@example.test",
			"email from another installation": "outsider@example.test",
			"member without a seat":           "alice@example.test",
		} {
			t.Run(gateName+"/"+name, func(t *testing.T) {
				result := runCallerScope(t, gate, plans, "", email)
				require.Equal(t, http.StatusOK, result.status)
				require.True(t, result.scoped)
				assert.Equal(t, entitlement.PlanMax, result.plan)
				assert.False(t, result.boundary.PermitsSource(eligibility.SourceClosedSource))
				wantUsageReads := 0
				if gateName == "allowance" && name != "member without a seat" {
					wantUsageReads = 1
				}
				assert.Equal(t, wantUsageReads, result.usageReads)
				assert.Zero(t, result.writes)
			})
		}
	}
}

func TestSharedKeyCallerWithOwnPlanUsesTheirPlan(t *testing.T) {
	plans := plansBySubject{plans: map[string]entitlement.Plan{callerPoolSubjectID: entitlement.PlanMax, aliceSubjectID: entitlement.PlanBoost}}
	for gateName, gate := range callerScopeGates() {
		t.Run(gateName, func(t *testing.T) {
			result := runCallerScope(t, gate, plans, "", "alice@example.test")
			require.Equal(t, http.StatusOK, result.status)
			assert.Equal(t, entitlement.PlanBoost, result.plan)
		})
	}
}

func TestPersonalKeyWithoutPlanIgnoresTheInstallationPlan(t *testing.T) {
	plans := plansBySubject{plans: map[string]entitlement.Plan{callerPoolSubjectID: entitlement.PlanMax}}
	for gateName, gate := range callerScopeGates() {
		t.Run(gateName, func(t *testing.T) {
			result := runCallerScope(t, gate, plans, keyOwnerSubjectID, "")
			require.Equal(t, http.StatusOK, result.status)
			assert.False(t, result.scoped)
		})
	}
}

func TestSharedKeyRefusesWhenTheInstallationPlanIsUnreadable(t *testing.T) {
	plans := plansBySubject{err: errors.New("entitlements unavailable")}
	for gateName, gate := range callerScopeGates() {
		t.Run(gateName, func(t *testing.T) {
			result := runCallerScope(t, gate, plans, "", "")
			assert.Equal(t, http.StatusServiceUnavailable, result.status)
		})
	}
}
