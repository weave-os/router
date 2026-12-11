package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/gin-gonic/gin"
)

type sessionTurnResponse struct {
	Timestamp               string          `json:"timestamp"`
	RequestID               string          `json:"request_id"`
	TurnType                string          `json:"turn_type,omitempty"`
	RequestedModel          string          `json:"requested_model,omitempty"`
	DecisionModel           string          `json:"decision_model"`
	DecisionProvider        string          `json:"decision_provider,omitempty"`
	DecisionReason          string          `json:"decision_reason,omitempty"`
	ClassifierLabel         string          `json:"classifier_label,omitempty"`
	ClassifierProbabilities json.RawMessage `json:"classifier_probabilities,omitempty"`
	CandidateScores         json.RawMessage `json:"candidate_scores,omitempty"`
	FallbackReason          string          `json:"fallback_reason,omitempty"`
	StickyHit               bool            `json:"sticky_hit"`
	InputTokens             int32           `json:"input_tokens"`
	OutputTokens            int32           `json:"output_tokens"`
	ActualCostUSDMicros     int64           `json:"actual_cost_usd_micros"`
	ActualCostUSD           float64         `json:"actual_cost_usd"`
	RequestedCostUSDMicros  int64           `json:"requested_cost_usd_micros"`
	RequestedCostUSD        float64         `json:"requested_cost_usd"`
	TotalLatencyMs          int64           `json:"total_latency_ms"`
}

type sessionTurnsResponse struct {
	SessionID string                `json:"session_id"`
	TurnCount int                   `json:"turn_count"`
	Truncated bool                  `json:"truncated"`
	Turns     []sessionTurnResponse `json:"turns"`
}

// SessionTurnsHandler serves GET /v1/sessions/:session_id/turns: each turn of
// one session with the model the router chose and why, scoped to the calling
// key's installation. Blind-experiment sessions read as not found, matching
// the session-cost endpoint.
func SessionTurnsHandler(queries turnrecord.Queries) gin.HandlerFunc {
	return func(c *gin.Context) {
		installation := middleware.InstallationFrom(c)
		if installation == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"message": "Unauthorized"})
			return
		}

		sessionID := c.Param("session_id")
		turns, err := queries.SessionTurns(c.Request.Context(), installation.ID, sessionID, turnrecord.MaxSessionTurns+1)
		if errors.Is(err, turnrecord.ErrInvalidSessionID) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"message": "Invalid session id", "description": err.Error()})
			return
		}
		if errors.Is(err, turnrecord.ErrSessionCostUnavailable) {
			observability.FromGin(c).Warn("Session turns requested but telemetry storage is not configured", "installation_id", installation.ID)
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"message": "WeaveRouter is not available on this deployment"})
			return
		}
		if err != nil {
			observability.FromGin(c).Error("Failed to fetch session turns", "installation_id", installation.ID, "err", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"message": "Failed to retrieve router session turns"})
			return
		}
		if len(turns) == 0 || anyBlindExperiment(turns) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"message": "No router turns found for this session. It may not exist, or its telemetry may not be recorded yet."})
			return
		}

		truncated := len(turns) > turnrecord.MaxSessionTurns
		if truncated {
			turns = turns[:turnrecord.MaxSessionTurns]
		}
		out := make([]sessionTurnResponse, 0, len(turns))
		for _, t := range turns {
			out = append(out, sessionTurnFromRecord(t))
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, sessionTurnsResponse{
			SessionID: sessionID,
			TurnCount: len(out),
			Truncated: truncated,
			Turns:     out,
		})
	}
}

func anyBlindExperiment(turns []turnrecord.SessionTurn) bool {
	for _, t := range turns {
		if t.BlindExperiment {
			return true
		}
	}
	return false
}

func sessionTurnFromRecord(t turnrecord.SessionTurn) sessionTurnResponse {
	return sessionTurnResponse{
		Timestamp:               t.Timestamp.UTC().Format(time.RFC3339Nano),
		RequestID:               t.RequestID,
		TurnType:                t.TurnType,
		RequestedModel:          t.RequestedModel,
		DecisionModel:           t.DecisionModel,
		DecisionProvider:        t.DecisionProvider,
		DecisionReason:          t.DecisionReason,
		ClassifierLabel:         t.ClassifierLabel,
		ClassifierProbabilities: rawJSONOrNil(t.ClassifierProbabilities),
		CandidateScores:         rawJSONOrNil(t.CandidateScores),
		FallbackReason:          t.FallbackReason,
		StickyHit:               t.StickyHit,
		InputTokens:             t.InputTokens,
		OutputTokens:            t.OutputTokens,
		ActualCostUSDMicros:     t.ActualCostUSDMicros,
		ActualCostUSD:           float64(t.ActualCostUSDMicros) / usdMicrosPerUSD,
		RequestedCostUSDMicros:  t.RequestedCostUSDMicros,
		RequestedCostUSD:        float64(t.RequestedCostUSDMicros) / usdMicrosPerUSD,
		TotalLatencyMs:          t.TotalLatencyMs,
	}
}

// rawJSONOrNil passes stored JSONB through untouched and drops values that are
// empty, null or malformed so the field is omitted rather than invalid.
func rawJSONOrNil(b []byte) json.RawMessage {
	if len(b) == 0 || string(b) == "null" || !json.Valid(b) {
		return nil
	}
	return json.RawMessage(b)
}
