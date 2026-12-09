package subscriptions

import (
	"errors"
	"net/http"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

type accountResponse struct {
	ID                  string                        `json:"id"`
	Provider            auth.SubscriptionProvider     `json:"provider"`
	ExternalAccountID   string                        `json:"external_account_id"`
	DisplayName         string                        `json:"display_name,omitempty"`
	Enabled             bool                          `json:"enabled"`
	State               auth.SubscriptionAccountState `json:"state"`
	CooldownUntil       *time.Time                    `json:"cooldown_until,omitempty"`
	CredentialExpiresAt *time.Time                    `json:"credential_expires_at,omitempty"`
	CreatedAt           time.Time                     `json:"created_at"`
}

type poolAccountResponse struct {
	Provider      auth.SubscriptionProvider     `json:"provider"`
	Tier          auth.SubscriptionTier         `json:"tier"`
	Enabled       bool                          `json:"enabled"`
	State         auth.SubscriptionAccountState `json:"state"`
	CooldownUntil *time.Time                    `json:"cooldown_until,omitempty"`
}

type createAccountRequest struct {
	Provider          auth.SubscriptionProvider `json:"provider" binding:"required"`
	ExternalAccountID string                    `json:"external_account_id"`
	DisplayName       string                    `json:"display_name,omitempty"`
	RefreshToken      string                    `json:"refresh_token"`
	AccessToken       string                    `json:"access_token"`
	ExpiresAt         *time.Time                `json:"expires_at"`
}

func (r createAccountRequest) credential() (auth.SubscriptionCredentialKind, []byte, bool) {
	switch {
	case r.RefreshToken != "" && r.AccessToken == "" && r.ExpiresAt == nil && r.ExternalAccountID != "":
		return auth.SubscriptionCredentialOAuth, []byte(r.RefreshToken), true
	case r.AccessToken != "" && r.RefreshToken == "" && r.ExpiresAt != nil:
		return auth.SubscriptionCredentialAccessToken, []byte(r.AccessToken), true
	default:
		return "", nil, false
	}
}

type updateAccountRequest struct {
	Enabled       *bool      `json:"enabled"`
	CooldownUntil *time.Time `json:"cooldown_until"`
}

func Register(group *gin.RouterGroup, authSvc *auth.Service) {
	group.GET("/subscriptions/accounts", listAccountsHandler(authSvc))
	group.GET("/subscriptions/pool", listPoolHandler(authSvc))
	group.POST("/subscriptions/accounts", createAccountHandler(authSvc))
	group.PATCH("/subscriptions/accounts/:id", updateAccountHandler(authSvc))
	group.DELETE("/subscriptions/accounts/:id", deleteAccountHandler(authSvc))
}

func listPoolHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := middleware.APIKeyFrom(c)
		if key == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "router_key_required"})
			return
		}
		owner := auth.SubscriptionOwnerForKey(key)
		accounts, err := authSvc.ListSubscriptionCandidates(c.Request.Context(), owner)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "subscription_pool_unavailable"})
			return
		}
		response := make([]poolAccountResponse, 0, len(accounts))
		for _, account := range accounts {
			response = append(response, poolAccountResponse{
				Provider: account.Provider, Tier: account.Tier, Enabled: account.Enabled,
				State: account.State, CooldownUntil: account.CooldownUntil,
			})
		}
		c.JSON(http.StatusOK, response)
	}
}

func listAccountsHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := middleware.APIKeyFrom(c)
		if key == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "router_key_required"})
			return
		}
		owner, err := middleware.SubscriptionOwnerLive(c, authSvc)
		if err != nil {
			abortSubscriptionOwnerError(c, key, err)
			return
		}
		accounts, err := authSvc.ListSubscriptionAccounts(c.Request.Context(), owner)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "subscription_accounts_unavailable"})
			return
		}
		response := make([]accountResponse, 0, len(accounts))
		for _, account := range accounts {
			response = append(response, accountResponse{ID: account.ID, Provider: account.Provider, ExternalAccountID: account.ExternalAccountID, DisplayName: account.DisplayName, Enabled: account.Enabled, State: account.State, CooldownUntil: account.CooldownUntil, CredentialExpiresAt: account.CredentialExpiresAt, CreatedAt: account.CreatedAt})
		}
		c.JSON(http.StatusOK, response)
	}
}

func createAccountHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := middleware.APIKeyFrom(c)
		installation := middleware.InstallationFrom(c)
		if key == nil || installation == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "router_key_required"})
			return
		}
		var request createAccountRequest
		if err := c.ShouldBindJSON(&request); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_subscription_account"})
			return
		}
		credentialKind, credential, ok := request.credential()
		if !ok {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_subscription_account"})
			return
		}
		owner, err := middleware.SubscriptionOwnerLive(c, authSvc)
		if err != nil {
			abortSubscriptionOwnerError(c, key, err)
			return
		}
		account, err := authSvc.AddSubscriptionAccount(c.Request.Context(), auth.CreateSubscriptionAccountParams{Owner: owner, Provider: request.Provider, ExternalAccountID: request.ExternalAccountID, DisplayName: request.DisplayName, RefreshToken: credential, CredentialKind: credentialKind, CredentialExpiresAt: request.ExpiresAt, InstallationExternalID: installation.ExternalID})
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "subscription_account_rejected"})
			return
		}
		c.JSON(http.StatusCreated, accountResponse{ID: account.ID, Provider: account.Provider, ExternalAccountID: account.ExternalAccountID, DisplayName: account.DisplayName, Enabled: account.Enabled, State: account.State, CredentialExpiresAt: account.CredentialExpiresAt, CreatedAt: account.CreatedAt})
	}
}

func updateAccountHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := middleware.APIKeyFrom(c)
		if key == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "router_key_required"})
			return
		}
		var request updateAccountRequest
		if err := c.ShouldBindJSON(&request); err != nil || request.Enabled == nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "enabled_is_required"})
			return
		}
		owner, err := middleware.SubscriptionOwnerLive(c, authSvc)
		if err != nil {
			abortSubscriptionOwnerError(c, key, err)
			return
		}
		if err := authSvc.UpdateSubscriptionAccountState(c.Request.Context(), owner, c.Param("id"), *request.Enabled, request.CooldownUntil); err != nil {
			if errors.Is(err, auth.ErrSubscriptionAccountNotFound) {
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "subscription_account_not_found"})
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "subscription_account_update_failed"})
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func deleteAccountHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := middleware.APIKeyFrom(c)
		if key == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "router_key_required"})
			return
		}
		owner, err := middleware.SubscriptionOwnerLive(c, authSvc)
		if err != nil {
			abortSubscriptionOwnerError(c, key, err)
			return
		}
		if err := authSvc.DeleteSubscriptionAccount(c.Request.Context(), owner, c.Param("id")); err != nil {
			if errors.Is(err, auth.ErrSubscriptionAccountNotFound) {
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "subscription_account_not_found"})
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "subscription_account_delete_failed"})
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func abortSubscriptionOwnerError(c *gin.Context, key *auth.APIKey, err error) {
	if key.CredentialSubjectID == "" && errors.Is(err, auth.ErrPersonalCredentialRequired) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "personal_identity_required"})
		return
	}
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "subscription_owner_unavailable"})
}
