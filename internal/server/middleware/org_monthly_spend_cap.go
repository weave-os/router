package middleware

import (
	"context"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptionlane"

	"github.com/gin-gonic/gin"
)

const reservationReleaseTimeout = 2 * time.Second

const orgSpendDecisionWriteTimeout = 5 * time.Second

func WithOrgMonthlySpendCap(svc *billing.Service, funding credentials.CustomerFunding) gin.HandlerFunc {
	requireCustomerFunding(funding)
	return func(c *gin.Context) {
		log := observability.FromGin(c)
		if _, ok := billing.InternalTestOwnerFrom(c.Request.Context()); ok {
			c.Next()
			return
		}
		if _, ok := requestcontext.AgentShadowEvalFromContext(c.Request.Context()); ok {
			c.Next()
			return
		}

		if subscriberAllowanceCovers(c) {
			c.Next()
			return
		}

		installation := InstallationFrom(c)
		if installation == nil || installation.ExternalID == "" {
			log.Debug("Org monthly spend cap check skipped: no installation on request context")
			c.Next()
			return
		}
		orgID := installation.ExternalID

		if billing.HasOverrideFromContext(c.Request.Context()) {
			c.Next()
			return
		}

		subscriptionExempt := funding(c.Request.Context(), c.Request.Header, c.FullPath(), svc.ByokFeeOwed(c.Request.Context()))

		boundMicros := orgMonthlySpendBoundMicros(c)
		reservation, err := svc.ReserveOrgMonthlySpend(c.Request.Context(), orgID, boundMicros)
		if err != nil {
			log.Error("Org monthly spend cap check failed; refusing request", "err", err, "organization_id", orgID)
			abortBillingUnavailable(c)
			return
		}

		if reservation.LimitReached() {
			kind, refused := tripSubscriptionLane(c, svc, subscriptionlane.OrgMonthlySpendCapGate, subscriptionExempt)
			if !refused {
				log.Info("Org monthly cap reached but subscription covers the route: serving subscription-only",
					"organization_id", orgID,
					"monthly_limit_usd_micros", reservation.LimitMicros,
				)
				c.Next()
				return
			}
			recordOrgSpendDecision(c, svc, reservation, billing.OrgSpendDecisionRefused)
			log.Info("Request rejected: org monthly spend cap reached",
				"organization_id", orgID,
				"spent_usd_micros", reservation.SpentMicros,
				"monthly_limit_usd_micros", reservation.LimitMicros,
			)
			abortRefusal(c, kind, orgSpendRefusalFields(reservation))
			return
		}

		if !reservation.Capped {
			c.Next()
			return
		}

		recordOrgSpendDecision(c, svc, reservation, billing.OrgSpendDecisionAdmitted)

		orgID, amount, reservationID := reservation.OrganizationID, reservation.ClaimedMicros, reservation.ReservationID
		defer func() {
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), reservationReleaseTimeout)
			defer cancel()
			if err := svc.ReleaseOrgMonthlySpend(releaseCtx, reservationID); err != nil {
				log.Warn("Org monthly spend reservation release failed; the sweeper reclaims the hold",
					"err", err,
					"organization_id", orgID,
					"reserved_usd_micros", amount,
				)
			}
		}()
		c.Next()
	}
}

const (
	orgSpendCapReachedMessage = "Your organization has reached its monthly Weave Router spend limit. An org admin can raise the limit, or it resets next month."
	orgSpendCommittedMessage  = "Your organization's monthly Weave Router spend limit is fully committed by in-flight requests. Retry shortly; an org admin can raise the limit, or it resets next month."
)

func orgSpendRefusalFields(reservation billing.OrgMonthlySpendReservation) gin.H {
	message := orgSpendCapReachedMessage
	if reservation.SpentMicros < reservation.LimitMicros {
		message = orgSpendCommittedMessage
	}
	return gin.H{
		"spent_usd_micros":         reservation.SpentMicros,
		"monthly_limit_usd_micros": reservation.LimitMicros,
		"message":                  message,
	}
}

func recordOrgSpendDecision(c *gin.Context, svc *billing.Service, reservation billing.OrgMonthlySpendReservation, kind string) {
	ctx := c.Request.Context()
	installation := InstallationFrom(c)
	record := billing.OrgSpendDecisionRecord{
		OrganizationID:    reservation.OrganizationID,
		RequestID:         observability.RequestIDFromContext(ctx),
		Kind:              kind,
		UnitUSDMicros:     reservation.ClaimedMicros,
		SpentUSDMicros:    reservation.SpentMicros,
		ReservedUSDMicros: reservation.ClaimedMicros,
		LimitUSDMicros:    reservation.LimitMicros,
		HeadroomUSDMicros: reservation.LimitMicros - reservation.SpentMicros - reservation.ClaimedMicros,
	}
	if installation != nil {
		record.InstallationID = installation.ID
	}
	if apiKey := APIKeyFrom(c); apiKey != nil {
		record.APIKeyID = apiKey.ID
	}
	log := observability.FromGin(c)
	observability.SafeGoContext(ctx, log, orgSpendDecisionWriteTimeout, "recordOrgSpendDecision", func(ctx context.Context) {
		if err := svc.RecordOrgSpendDecision(ctx, record); err != nil {
			log.Warn("Org spend decision record failed", "err", err, "organization_id", record.OrganizationID)
		}
	})
}
