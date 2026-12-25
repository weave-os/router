package admin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"

	"github.com/gin-gonic/gin"
)

type ProviderExclusionOverrideSource interface {
	HasExcludedProvidersOverride() bool
	ExcludedProvidersOverride() []string
}

type excludedProvidersResponse struct {
	Available         []string `json:"available"`
	Excluded          []string `json:"excluded"`
	EnvOverrideActive bool     `json:"env_override_active"`
}

type updateExcludedProvidersRequest struct {
	Excluded []string `json:"excluded"`
}

func deployedProvidersDTO(ctx context.Context, models HMMRosterSource) ([]string, error) {
	entries, err := models.HMMDeployedModels(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	for _, e := range entries {
		for _, provider := range catalog.ServingProviders(e.Model, e.Provider) {
			seen[provider] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for provider := range seen {
		out = append(out, provider)
	}
	sort.Strings(out)
	return out, nil
}

func GetExcludedProvidersHandler(authSvc *auth.Service, models HMMRosterSource, override ProviderExclusionOverrideSource) gin.HandlerFunc {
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

		envActive := override != nil && override.HasExcludedProvidersOverride()
		var excluded []string
		if envActive {
			excluded = override.ExcludedProvidersOverride()
		} else {
			excluded = append([]string{}, installation.ExcludedProviders...)
			excluded = slices.DeleteFunc(excluded, providers.IsRetired)
			sort.Strings(excluded)
		}
		if excluded == nil {
			excluded = []string{}
		}

		c.JSON(http.StatusOK, excludedProvidersResponse{
			Available:         available,
			Excluded:          excluded,
			EnvOverrideActive: envActive,
		})
	}
}

func UpdateExcludedProvidersHandler(authSvc *auth.Service, models HMMRosterSource, override ProviderExclusionOverrideSource) gin.HandlerFunc {
	return func(c *gin.Context) {
		log := observability.FromGin(c)
		installation, ok := resolveInstallation(c, authSvc)
		if !ok {
			return
		}
		if override != nil && override.HasExcludedProvidersOverride() {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "Exclusion list is pinned by ROUTER_EXCLUDED_PROVIDERS; clear the env var to edit.",
			})
			return
		}

		var req updateExcludedProvidersRequest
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

		req.Excluded = slices.DeleteFunc(req.Excluded, func(provider string) bool {
			return providers.IsRetired(provider) && slices.Contains(installation.ExcludedProviders, provider)
		})
		stored, err := authSvc.SetInstallationExcludedProviders(c.Request.Context(), installation.ExternalID, installation.ID, req.Excluded, allowed)
		if err != nil {
			if errors.Is(err, auth.ErrUnknownProvider) {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "unknown provider in exclusion list"})
				return
			}
			log.Error("Failed to update excluded providers", "err", err, "installation_id", installation.ID)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to update excluded providers."})
			return
		}

		sort.Strings(stored)
		c.JSON(http.StatusOK, excludedProvidersResponse{
			Available: available,
			Excluded:  stored,
		})
	}
}

func abortRosterUnavailable(c *gin.Context, err error) {
	observability.FromGin(c).Error("Serving model roster unavailable", "err", err)
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Model roster unavailable; retry shortly."})
}
