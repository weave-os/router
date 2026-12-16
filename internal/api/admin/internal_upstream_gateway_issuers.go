package admin

import (
	"errors"
	"net/http"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
)

type internalUpstreamGatewayIssuer struct {
	Issuer             string                        `json:"issuer" binding:"required"`
	Audience           string                        `json:"audience"`
	Subjects           []string                      `json:"subjects"`
	Algorithms         []string                      `json:"algorithms"`
	MaxLifetimeSeconds int                           `json:"max_lifetime_seconds"`
	LeewaySeconds      int                           `json:"leeway_seconds"`
	SessionIssuerKID   string                        `json:"session_issuer_kid"`
	SessionHeaders     []string                      `json:"session_headers"`
	Surfaces           []auth.UpstreamGatewaySurface `json:"surfaces"`
}

type internalUpstreamGatewayIssuerResponse struct {
	internalUpstreamGatewayIssuer
	Disabled      bool     `json:"disabled"`
	PublicKeyKIDs []string `json:"public_key_kids"`
}

type internalUpstreamGatewayIssuerRef struct {
	Issuer string `json:"issuer" binding:"required"`
}

type internalUpstreamGatewayPublicKeyRequest struct {
	Issuer       string `json:"issuer" binding:"required"`
	PublicKeyPEM string `json:"public_key_pem" binding:"required"`
}

type internalUpstreamGatewayPublicKeyRef struct {
	Issuer string `json:"issuer" binding:"required"`
	KID    string `json:"kid" binding:"required"`
}

func InternalListUpstreamGatewayIssuersHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		records, err := authSvc.ListUpstreamGatewayIssuers(c.Request.Context())
		if err != nil {
			writeUpstreamGatewayIssuerError(c, "list", err)
			return
		}
		issuers := make([]internalUpstreamGatewayIssuerResponse, 0, len(records))
		for _, record := range records {
			issuers = append(issuers, upstreamGatewayIssuerResponse(record))
		}
		c.JSON(http.StatusOK, gin.H{"issuers": issuers})
	}
}

func InternalUpsertUpstreamGatewayIssuerHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req internalUpstreamGatewayIssuer
		if err := c.ShouldBindJSON(&req); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Body must be a JSON gateway issuer with an issuer."})
			return
		}
		err := authSvc.UpsertUpstreamGatewayIssuer(c.Request.Context(), auth.UpstreamGatewayIssuerRecord{
			Issuer:           req.Issuer,
			Audience:         req.Audience,
			Subjects:         req.Subjects,
			Algorithms:       req.Algorithms,
			MaxLifetime:      time.Duration(req.MaxLifetimeSeconds) * time.Second,
			Leeway:           time.Duration(req.LeewaySeconds) * time.Second,
			SessionIssuerKID: req.SessionIssuerKID,
			SessionHeaders:   req.SessionHeaders,
			Surfaces:         req.Surfaces,
		})
		if err != nil {
			writeUpstreamGatewayIssuerError(c, "save", err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func InternalDisableUpstreamGatewayIssuerHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req internalUpstreamGatewayIssuerRef
		if err := c.ShouldBindJSON(&req); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Body must name an issuer."})
			return
		}
		if err := authSvc.DisableUpstreamGatewayIssuer(c.Request.Context(), req.Issuer); err != nil {
			writeUpstreamGatewayIssuerError(c, "disable", err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func InternalDeleteUpstreamGatewayIssuerHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req internalUpstreamGatewayIssuerRef
		if err := c.ShouldBindJSON(&req); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Body must name an issuer."})
			return
		}
		if err := authSvc.DeleteUpstreamGatewayIssuer(c.Request.Context(), req.Issuer); err != nil {
			writeUpstreamGatewayIssuerError(c, "delete", err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func InternalAddUpstreamGatewayPublicKeyHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req internalUpstreamGatewayPublicKeyRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Body must set issuer and public_key_pem."})
			return
		}
		kid, err := authSvc.AddUpstreamGatewayPublicKey(c.Request.Context(), req.Issuer, req.PublicKeyPEM)
		if err != nil {
			writeUpstreamGatewayIssuerError(c, "add a public key to", err)
			return
		}
		c.JSON(http.StatusOK, internalUpstreamGatewayPublicKeyRef{Issuer: req.Issuer, KID: kid})
	}
}

func InternalRevokeUpstreamGatewayPublicKeyHandler(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req internalUpstreamGatewayPublicKeyRef
		if err := c.ShouldBindJSON(&req); err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "Body must set issuer and kid."})
			return
		}
		if err := authSvc.RevokeUpstreamGatewayPublicKey(c.Request.Context(), req.Issuer, req.KID); err != nil {
			writeUpstreamGatewayIssuerError(c, "revoke a public key of", err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func writeUpstreamGatewayIssuerError(c *gin.Context, action string, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidUpstreamGatewayIssuer):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": publicAuthErrorMessage(err)})
	case errors.Is(err, auth.ErrUpstreamGatewayIssuerNotFound):
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "Gateway issuer not found."})
	case errors.Is(err, auth.ErrUpstreamGatewayPublicKeyNotFound):
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "Active public key not found."})
	default:
		observability.FromGin(c).Error("Failed to "+action+" upstream gateway issuer", "err", err)
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Failed to " + action + " the gateway issuer."})
	}
}

func upstreamGatewayIssuerResponse(record auth.UpstreamGatewayIssuerRecord) internalUpstreamGatewayIssuerResponse {
	kids := make([]string, 0, len(record.PublicKeys))
	for _, key := range record.PublicKeys {
		kids = append(kids, key.KID)
	}
	return internalUpstreamGatewayIssuerResponse{
		internalUpstreamGatewayIssuer: internalUpstreamGatewayIssuer{
			Issuer:             record.Issuer,
			Audience:           record.Audience,
			Subjects:           record.Subjects,
			Algorithms:         record.Algorithms,
			MaxLifetimeSeconds: int(record.MaxLifetime / time.Second),
			LeewaySeconds:      int(record.Leeway / time.Second),
			SessionIssuerKID:   record.SessionIssuerKID,
			SessionHeaders:     record.SessionHeaders,
			Surfaces:           record.Surfaces,
		},
		Disabled:      record.Disabled,
		PublicKeyKIDs: kids,
	}
}
