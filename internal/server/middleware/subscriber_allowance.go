package middleware

import (
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptionlane"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
)

type SubscriptionErrorCode string

const SubscriptionPlanConflict SubscriptionErrorCode = "subscription_plan_conflict"

func WithSubscriberAllowance(svc *entitlement.Service, coverage credentials.SubscriptionCoverage) gin.HandlerFunc {
	return func(c *gin.Context) {
		log := observability.FromGin(c)
		subscriberID := allowanceSubscriber(c)
		if subscriberID == "" {
			if withOwnerlessPoolAllowance(c, svc, true) && withInstallationPlanScope(c, svc) {
				c.Next()
			}
			return
		}

		admission, err := svc.Admit(c.Request.Context(), subscriberID)
		if err != nil {
			log.Error("Subscriber allowance check failed; refusing request", "err", err, "subscriber_id", subscriberID)
			abortBillingUnavailable(c)
			return
		}

		if admission.Plan != "" {
			c.Request = c.Request.WithContext(entitlement.WithProductScope(c.Request.Context(), admission.Plan))
		}
		if admission.Outcome == entitlement.AdmissionNotSubscribed {
			if withOwnerlessPoolAllowance(c, svc, false) && withInstallationPlanScope(c, svc) {
				c.Next()
			}
			return
		}
		if admission.Outcome == entitlement.AdmissionExhausted {
			c.Request = c.Request.WithContext(entitlement.WithSpentWindow(c.Request.Context(), entitlement.SpentWindow{
				Plan:     admission.Plan,
				Kind:     admission.ExhaustedPeriod,
				ResetsAt: admission.ResetsAt,
			}))
		}

		if _, shadow := requestcontext.AgentShadowEvalFromContext(c.Request.Context()); shadow {
			c.Next()
			return
		}

		if admission.Outcome == entitlement.AdmissionCovered {
			c.Request = c.Request.WithContext(entitlement.WithCoverage(c.Request.Context(), admission.Coverage))
		}

		if coverage(c.Request.Context(), c.Request.Header, c.FullPath()) {
			log.Info("Subscriber request prefers linked subscription funding", "reason", billing.SubscriptionOnlyLinkedFirst, "subscriber_id", subscriberID, "admission_outcome", admission.Outcome)
			ctx, _ := billing.StepSubscriptionLane(c.Request.Context(), subscriptionlane.LinkedPlanPreferred)
			c.Request = c.Request.WithContext(ctx)
			c.Next()
			return
		}

		c.Next()
	}
}

func withOwnerlessPoolAllowance(c *gin.Context, svc *entitlement.Service, discloseWindow bool) bool {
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
	admission, err := svc.Admit(c.Request.Context(), entitlement.SubscriberID(installation.PoolSubjectID))
	if err != nil {
		observability.FromGin(c).Error("Installation pool allowance check failed; refusing request", "err", err, "installation_id", installation.ID)
		abortBillingUnavailable(c)
		return false
	}
	ctx := c.Request.Context()
	if _, scoped := entitlement.ProductScopeFromContext(ctx); !scoped && admission.Plan != "" {
		ctx = entitlement.WithProductScope(ctx, admission.Plan)
	}
	if admission.Outcome == entitlement.AdmissionExhausted {
		window := entitlement.SpentWindow{}
		if discloseWindow {
			window = entitlement.SpentWindow{Plan: admission.Plan, Kind: admission.ExhaustedPeriod, ResetsAt: admission.ResetsAt}
		}
		ctx = entitlement.WithSpentWindow(ctx, window)
	}
	c.Request = c.Request.WithContext(ctx)
	return true
}

func subscriberAllowanceCovers(c *gin.Context) bool {
	if _, covered := entitlement.CoverageFromContext(c.Request.Context()); covered {
		return true
	}
	return false
}

func allowanceSubscriber(c *gin.Context) entitlement.SubscriberID {
	if _, internalTest := requestcontext.InternalTestIdentityFrom(c.Request.Context()); internalTest {
		return ""
	}
	return entitlement.SubscriberID(CallerSubscriberFrom(c))
}
