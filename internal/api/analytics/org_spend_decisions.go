package analytics

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"weave-os/router/internal/analytics"
	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
)

func abortInvalidAnalyticsQuery(c *gin.Context, err error) {
	c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_request", "message": err.Error()})
}

func writeAnalyticsExportPage[T any](c *gin.Context, errorCode string, err error, rows []T, nextCursorToken string) {
	if err != nil {
		observability.FromGin(c).Error("Analytics export failed", "err", err, "endpoint", c.FullPath())
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": errorCode})
		return
	}
	var nextCursor *string
	if nextCursorToken != "" {
		nextCursor = &nextCursorToken
	}
	c.JSON(http.StatusOK, gin.H{"rows": rows, "next_cursor": nextCursor})
}

type orgSpendDecisionRow struct {
	OrganizationID      string  `json:"organization_id"`
	APIKeyID            *string `json:"api_key_id"`
	RequestID           string  `json:"request_id"`
	Kind                string  `json:"kind"`
	Month               string  `json:"month"`
	BoundUSDMicros      int64   `json:"bound_usd_micros"`
	UnitUSDMicros       int64   `json:"unit_usd_micros"`
	SpentUSDMicros      int64   `json:"spent_usd_micros"`
	ReservedUSDMicros   int64   `json:"reserved_usd_micros"`
	LimitUSDMicros      *int64  `json:"limit_usd_micros"`
	HeadroomUSDMicros   int64   `json:"headroom_usd_micros"`
	CreatedAt           string  `json:"created_at"`
	ServedModel         *string `json:"served_model"`
	ServedProvider      *string `json:"served_provider"`
	RequestedModel      *string `json:"requested_model"`
	EstimatedInTokens   *int64  `json:"estimated_input_tokens"`
	InputTokens         *int64  `json:"input_tokens"`
	OutputTokens        *int64  `json:"output_tokens"`
	ActualCostUSDMicros *int64  `json:"actual_cost_usd_micros"`
}

func OrgSpendDecisionsHandler(svc *analytics.OrgSpendDecisionService) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, err := parseOrgSpendDecisionQuery(c)
		if err != nil {
			abortInvalidAnalyticsQuery(c, err)
			return
		}
		page, err := svc.Decisions(c.Request.Context(), query)
		writeAnalyticsExportPage(c, "org_spend_decisions_failed", err, mapOrgSpendDecisionRows(page.Decisions), page.NextCursor)
	}
}

func mapOrgSpendDecisionRows(rows []analytics.OrgSpendDecision) []orgSpendDecisionRow {
	out := make([]orgSpendDecisionRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, orgSpendDecisionRow{
			OrganizationID:      row.OrganizationID,
			APIKeyID:            row.APIKeyID,
			RequestID:           row.RequestID,
			Kind:                string(row.Kind),
			Month:               row.Month.Format("2006-01-02"),
			BoundUSDMicros:      row.BoundUSDMicros,
			UnitUSDMicros:       row.UnitUSDMicros,
			SpentUSDMicros:      row.SpentUSDMicros,
			ReservedUSDMicros:   row.ReservedUSDMicros,
			LimitUSDMicros:      row.LimitUSDMicros,
			HeadroomUSDMicros:   row.HeadroomUSDMicros,
			CreatedAt:           row.CreatedAt.UTC().Format(time.RFC3339),
			ServedModel:         row.ServedModel,
			ServedProvider:      row.ServedProvider,
			RequestedModel:      row.RequestedModel,
			EstimatedInTokens:   row.EstimatedInTokens,
			InputTokens:         row.InputTokens,
			OutputTokens:        row.OutputTokens,
			ActualCostUSDMicros: row.ActualCostMicros,
		})
	}
	return out
}

func parseOrgSpendDecisionQuery(c *gin.Context) (analytics.OrgSpendDecisionQuery, error) {
	orgID := strings.TrimSpace(c.Query("organization_id"))
	if orgID == "" {
		return analytics.OrgSpendDecisionQuery{}, errors.New("organization_id is required")
	}
	start, err := parseOrgSpendDate(c, "start")
	if err != nil {
		return analytics.OrgSpendDecisionQuery{}, err
	}
	end, err := parseOrgSpendDate(c, "end")
	if err != nil {
		return analytics.OrgSpendDecisionQuery{}, err
	}
	if err := analytics.ValidateOrgSpendDecisionWindow(start, end); err != nil {
		return analytics.OrgSpendDecisionQuery{}, err
	}
	cursor, err := analytics.ParseOrgSpendDecisionCursor(strings.TrimSpace(c.Query("cursor")))
	if err != nil {
		return analytics.OrgSpendDecisionQuery{}, err
	}
	limit := analytics.OrgSpendDecisionDefaultLimit
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || parsed <= 0 {
			return analytics.OrgSpendDecisionQuery{}, errors.New("limit must be a positive integer")
		}
		if parsed > analytics.OrgSpendDecisionMaxLimit {
			return analytics.OrgSpendDecisionQuery{}, errors.New("limit exceeds " + strconv.Itoa(analytics.OrgSpendDecisionMaxLimit))
		}
		limit = int(parsed)
	}
	return analytics.OrgSpendDecisionQuery{
		OrganizationID: orgID,
		Start:          start,
		End:            end,
		Cursor:         cursor,
		Limit:          limit,
	}, nil
}

func parseOrgSpendDate(c *gin.Context, name string) (time.Time, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return time.Time{}, errors.New(name + " is required (YYYY-MM-DD)")
	}
	parsed, err := time.ParseInLocation(time.DateOnly, raw, time.UTC)
	if err != nil {
		return time.Time{}, errors.New(name + " must be a YYYY-MM-DD UTC date")
	}
	return parsed, nil
}
