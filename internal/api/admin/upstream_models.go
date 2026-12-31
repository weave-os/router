package admin

import (
	"errors"
	"net/http"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"

	"github.com/gin-gonic/gin"
)

type discoverModelsRequest struct {
	Provider string  `json:"provider" binding:"required"`
	Key      string  `json:"key" binding:"required"`
	BaseURL  *string `json:"base_url"`
}

func DiscoverModelsHandler(lister dispatch.UpstreamModelLister) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req discoverModelsRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Provider and key are required."})
			return
		}
		baseURL, err := auth.NormalizeBaseURL(req.BaseURL)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Base URL must be an absolute http(s) URL."})
			return
		}
		key := &auth.ExternalAPIKey{Provider: req.Provider, Plaintext: []byte(req.Key)}
		if baseURL != nil {
			key.BaseURL = *baseURL
		}
		creds := credentials.BuildCredentialsMap([]*auth.ExternalAPIKey{key})[req.Provider]
		models, err := lister.ListUpstreamModels(c.Request.Context(), req.Provider, creds)
		if err != nil {
			abortForListingError(c, req.Provider, "", err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"models": models})
	}
}

func ListUpstreamModelsHandler(authSvc *auth.Service, lister dispatch.UpstreamModelLister) gin.HandlerFunc {
	return func(c *gin.Context) {
		installation, ok := resolveInstallation(c, authSvc)
		if !ok {
			return
		}
		id := c.Param("id")
		if id == "" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Missing ID."})
			return
		}
		key, err := authSvc.ExternalAPIKeyWithCredential(c.Request.Context(), installation.ID, id)
		if err != nil {
			if errors.Is(err, auth.ErrExternalAPIKeyNotFound) {
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "Provider key not found."})
				return
			}
			if errors.Is(err, auth.ErrAnthropicFederationUnavailable) {
				observability.FromGin(c).Error("Anthropic federation failed during model discovery", "external_api_key_id", id, "err", err)
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Could not obtain an Anthropic workload token. Check operator approval, federation settings, and Claude Console authentication history."})
				return
			}
			if errors.Is(err, auth.ErrUpstreamCredentialUnavailable) {
				c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{"error": "Could not resolve this key's upstream credential."})
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to load provider key."})
			return
		}
		creds := credentials.BuildCredentialsMap([]*auth.ExternalAPIKey{key})[key.Provider]
		models, err := lister.ListUpstreamModels(c.Request.Context(), key.Provider, creds)
		if err != nil {
			abortForListingError(c, key.Provider, key.ID, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"models": models})
	}
}

func abortForListingError(c *gin.Context, provider, keyID string, err error) {
	if errors.Is(err, dispatch.ErrModelListingUnsupported) || errors.Is(err, dispatch.ErrProviderNotConfigured) {
		c.AbortWithStatusJSON(http.StatusNotImplemented, gin.H{"error": "This provider does not support model listing; enter aliases manually."})
		return
	}
	if errors.Is(err, providers.ErrModelDiscoveryDestination) {
		observability.FromGin(c).Warn("Upstream model listing refused a destination",
			"external_api_key_id", keyID, "provider", provider, "err", err)
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "The model discovery destination is not allowed."})
		return
	}
	observability.FromGin(c).Warn("Upstream model listing failed",
		"external_api_key_id", keyID, "provider", provider, "err", err)
	c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{"error": "The endpoint did not return a model list."})
}
