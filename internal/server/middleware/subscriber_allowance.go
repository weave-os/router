package middleware

import (
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptionlane"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/timing"

	"github.com/gin-gonic/gin"
)

type SubscriptionErrorCode string

const SubscriptionPlanConflict SubscriptionErrorCode = "subscription_plan_conflict"

func WithSubscriberAllowance(svc *entitlement.Service, coverage credentials.SubscriptionCoverage) gin.HandlerFunc {
	return func(c *gin.Context) {
		stage := timing.PathFrom(c.Request.Context()).Start(timing.Billing)
		defer stage.End()
		log := observability.FromGin(c)
		subscriberID := allowanceSubscriber(c)
		if subscriberID == "" {
			if withInstallationPlanScope(c, svc) {
				stage.End()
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

		c.Request = c.Request.WithContext(entitlement.WithAdmission(c.Request.Context(), subscriberID, admission))
		if admission.Plan != "" {
			c.Request = c.Request.WithContext(entitlement.WithProductScope(c.Request.Context(), admission.Plan))
		}
		if admission.Outcome == entitlement.AdmissionNotSubscribed {
			if withInstallationPlanScope(c, svc) {
				stage.End()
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
			stage.End()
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
			stage.End()
			c.Next()
			return
		}

		stage.End()
		c.Next()
	}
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
