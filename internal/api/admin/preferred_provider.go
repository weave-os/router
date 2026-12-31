package admin

import (
	"errors"
	"net/http"
	"slices"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
)

type preferredProviderResponse struct {
	Available []string `json:"available"`
	Preferred string   `json:"preferred"`
}

type updatePreferredProviderRequest struct {
	Preferred string `json:"preferred"`
}

func GetPreferredProviderHandler(authSvc *auth.Service, models HMMRosterSource) gin.HandlerFunc {
	return func(c *gin.Context) {
		installation, ok := resolveInstallation(c, authSvc)
		if !ok {
			return
		}
		available, err := deployedProvidersDTO(c.Request.Context(), models)
		if err != nil {
			abortRosterUnavailable(c, err)
			return
		}
		c.JSON(http.StatusOK, preferredProviderResponse{
			Available: available,
			Preferred: installation.PreferredProvider,
		})
	}
}

func UpdatePreferredProviderHandler(authSvc *auth.Service, models HMMRosterSource, exclusionOverrides ProviderExclusionOverrideSource) gin.HandlerFunc {
	return func(c *gin.Context) {
		log := observability.FromGin(c)
		installation, ok := resolveInstallation(c, authSvc)
		if !ok {
			return
		}

		var req updatePreferredProviderRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Invalid request body."})
			return
		}

		available, err := deployedProvidersDTO(c.Request.Context(), models)
		if err != nil {
			abortRosterUnavailable(c, err)
			return
		}
		allowed := make(map[string]struct{}, len(available))
		for _, p := range available {
			allowed[p] = struct{}{}
		}

		pinnedOut := exclusionOverrides != nil && exclusionOverrides.HasExcludedProvidersOverride() && slices.Contains(exclusionOverrides.ExcludedProvidersOverride(), req.Preferred)
		if req.Preferred != "" && (pinnedOut || slices.Contains(installation.ExcludedProviders, req.Preferred)) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Preferred provider is excluded for this installation."})
			return
		}

		if err := authSvc.SetInstallationPreferredProvider(c.Request.Context(), installation.ExternalID, installation.ID, req.Preferred, allowed); err != nil {
			if errors.Is(err, auth.ErrUnknownProvider) {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": publicAuthErrorMessage(err)})
				return
			}
			if errors.Is(err, auth.ErrPreferredProviderExcluded) {
				log.Warn("Preferred provider rejected: installation excluded the provider during save", "installation_id", installation.ID, "provider", req.Preferred)
				c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "Preferred provider is excluded for this installation."})
				return
			}
			if errors.Is(err, auth.ErrInstallationNotFound) {
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "Installation not found."})
				return
			}
			log.Error("Failed to update preferred provider", "err", err, "installation_id", installation.ID)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to update preferred provider."})
			return
		}

		c.JSON(http.StatusOK, preferredProviderResponse{
			Available: available,
			Preferred: req.Preferred,
		})
	}
}
