package admin

import (
	"errors"
	"net/http"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
)

type routeDecisionModelsPayload struct {
	ModelAliases map[string]string `json:"model_aliases"`
}

func routeDecisionModelsResponse(aliases map[string]string) routeDecisionModelsPayload {
	if aliases == nil {
		aliases = map[string]string{}
	}
	return routeDecisionModelsPayload{ModelAliases: aliases}
}

func GetRouteDecisionModelsHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		installation, ok := resolveInstallation(c, authSvc)
		if !ok {
			return
		}
		c.JSON(http.StatusOK, routeDecisionModelsResponse(installation.RouteDecisionModelAliases))
	}
}

func UpdateRouteDecisionModelsHandler(authSvc *auth.Service, models HMMRosterSource, resolveModel auth.ModelNameResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		installation, ok := resolveInstallation(c, authSvc)
		if !ok {
			return
		}
		var req routeDecisionModelsPayload
		if err := c.ShouldBindJSON(&req); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Invalid request body."})
			return
		}
		allowed, err := deployedModelIDs(c.Request.Context(), models)
		if err != nil {
			abortRosterUnavailable(c, err)
			return
		}
		stored, err := authSvc.SetInstallationRouteDecisionModelAliases(c.Request.Context(), installation.ExternalID, installation.ID, req.ModelAliases, allowed, resolveModel)
		if err != nil {
			if errors.Is(err, auth.ErrUnknownModel) || errors.Is(err, auth.ErrInvalidModelAlias) {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": publicAuthErrorMessage(err)})
				return
			}
			observability.FromGin(c).Error("Failed to update route decision models", "err", err, "installation_id", installation.ID)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to update route decision models."})
			return
		}
		c.JSON(http.StatusOK, routeDecisionModelsResponse(stored))
	}
}
