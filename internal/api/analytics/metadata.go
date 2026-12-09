package analytics

import (
	"net/http"

	"weave-os/router/internal/analytics"
	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
)

type schemaResponse struct {
	Version string             `json:"version"`
	Fields  []analytics.Field  `json:"fields"`
	Notes   schemaResponseNote `json:"notes"`
}

type schemaResponseNote struct {
	Grain          string `json:"grain"`
	Idempotency    string `json:"idempotency"`
	Ordering       string `json:"ordering"`
	HoldbackSecs   int    `json:"holdback_seconds"`
	MaxPageLimit   int    `json:"max_page_limit"`
	DefaultLimit   int    `json:"default_page_limit"`
	DecisionCaveat string `json:"decision_reason_caveat"`
}

func SchemaHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, schemaResponse{
			Version: analytics.SchemaVersion,
			Fields:  analytics.Schema(),
			Notes: schemaResponseNote{
				Grain:          "One row per upstream action, not per user-visible request. Retries, failovers, compaction, title generation, classifier calls and sub-agent turns each emit their own row.",
				Idempotency:    "Rows are written once and never updated. Deduplicate on id; a replayed page is a safe no-op merge.",
				Ordering:       "Ascending by recorded_at (ingest time), then id. requested_at (event time) is not monotonic within a page.",
				HoldbackSecs:   int(analytics.Holdback.Seconds()),
				MaxPageLimit:   analytics.MaxLimit,
				DefaultLimit:   analytics.DefaultLimit,
				DecisionCaveat: "decision_reason is free-form diagnostic text whose format changes between router versions. Do not parse it.",
			},
		})
	}
}

type modelsResponse struct {
	Models []analytics.ModelPrice `json:"models"`
}

func ModelsHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		models, err := analytics.PriceBook()
		if err != nil {
			observability.FromGin(c).Error("Price book build failed", "err", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "price_book_failed"})
			return
		}
		c.JSON(http.StatusOK, modelsResponse{Models: models})
	}
}
