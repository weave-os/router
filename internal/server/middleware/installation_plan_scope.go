package middleware

import (
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
)

func withInstallationPlanScope(c *gin.Context, svc *entitlement.Service) bool {
	if _, scoped := entitlement.ProductScopeFromContext(c.Request.Context()); scoped {
		return true
	}
	if _, internalTest := requestcontext.InternalTestIdentityFrom(c.Request.Context()); internalTest {
		return true
	}
	if SubscriptionOwnerFrom(c).SubscriberID != "" {
		return true
	}
	installation := InstallationFrom(c)
	if installation == nil || installation.PoolSubjectID == "" {
		return true
	}
	plan, err := svc.ProductScope(c.Request.Context(), entitlement.SubscriberID(installation.PoolSubjectID))
	if err != nil {
		observability.FromGin(c).Error("Installation plan scope check failed; refusing request", "err", err, "installation_id", installation.ID)
		abortBillingUnavailable(c)
		return false
	}
	if plan != "" {
		ctx := c.Request.Context()
		if CallerSubscriberFrom(c) == "" {
			ctx = entitlement.WithUnresolvedCallerProductScope(ctx, plan)
		} else {
			ctx = entitlement.WithProductScope(ctx, plan)
		}
		c.Request = c.Request.WithContext(ctx)
	}
	return true
}
