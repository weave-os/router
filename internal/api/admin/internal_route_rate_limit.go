package admin

import (
	"errors"
	"net/http"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
)

type internalRouteRateLimitRequest struct {
	RequestsPerMinute *int `json:"requests_per_minute"`
}

type internalRouteRateLimitResponse struct {
	InstallationID    string `json:"installation_id"`
	RequestsPerMinute *int   `json:"requests_per_minute"`
}

func InternalSetRouteRateLimitHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		installationID := c.Param("installationID")
		var req internalRouteRateLimitRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Invalid request body."})
			return
		}
		err := authSvc.SetInstallationRouteRequestsPerMinute(c.Request.Context(), installationID, req.RequestsPerMinute)
		switch {
		case errors.Is(err, auth.ErrInvalidRouteRequestsPerMinute):
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		case errors.Is(err, auth.ErrInstallationNotFound):
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "Installation not found."})
		case err != nil:
			observability.FromGin(c).Error("Failed to set installation route rate limit", "installation_id", installationID, "err", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to set installation route rate limit."})
		default:
			c.JSON(http.StatusOK, internalRouteRateLimitResponse{InstallationID: installationID, RequestsPerMinute: req.RequestsPerMinute})
		}
	}
}
