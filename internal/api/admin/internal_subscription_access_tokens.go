package admin

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
)

type internalAddSubscriptionAccessTokenRequest struct {
	Provider    auth.SubscriptionProvider `json:"provider" binding:"required"`
	AccessToken string                    `json:"access_token" binding:"required"`
	ExpiresAt   *time.Time                `json:"expires_at"`
	DisplayName string                    `json:"display_name"`
}

func InternalAddSubscriptionAccessTokenHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		owner, ok := internalSubscriptionOwner(c)
		if !ok {
			return
		}
		var request internalAddSubscriptionAccessTokenRequest
		if err := c.ShouldBindJSON(&request); err != nil || request.Provider != auth.SubscriptionProviderCodex {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_subscription_access_token"})
			return
		}
		token := strings.TrimSpace(request.AccessToken)
		if token == "" || (request.ExpiresAt != nil && !request.ExpiresAt.After(time.Now())) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_subscription_access_token"})
			return
		}
		log := observability.FromGin(c).With("provider", request.Provider, "subscriber_id", owner.SubscriberID)
		enrollmentOwner, err := authSvc.SubscriberEnrollmentOwner(c.Request.Context(), owner.SubscriberID)
		if errors.Is(err, auth.ErrSubscriptionEnrollmentMembershipNotFound) {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "installation_membership_required"})
			return
		}
		if err != nil {
			log.Error("Failed to resolve subscription access token owner", "err", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "subscription_login_unavailable"})
			return
		}
		account, err := authSvc.AddSubscriptionAccount(c.Request.Context(), auth.CreateSubscriptionAccountParams{
			Owner:               enrollmentOwner,
			Provider:            request.Provider,
			DisplayName:         strings.TrimSpace(request.DisplayName),
			RefreshToken:        []byte(token),
			CredentialKind:      auth.SubscriptionCredentialAccessToken,
			CredentialExpiresAt: request.ExpiresAt,
		})
		if err != nil {
			log.Warn("Subscription access token enrollment rejected", "err", err)
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "subscription_account_rejected"})
			return
		}
		log.Info("Subscription connected from access token", "account_id", account.ID)
		c.JSON(http.StatusCreated, toInternalSubscriptionAccountResponse(*account))
	}
}
