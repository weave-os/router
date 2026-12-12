package admin_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// sessionTurnsRepo serves one session's turns and records the scope it was
// asked for, so the handler's installation scoping is observable.
type sessionTurnsRepo struct {
	stubTelemetryRepo
	turns              []turnrecord.SessionTurn
	err                error
	seenInstallationID string
	seenSessionID      string
	seenLimit          int32
}

func (r *sessionTurnsRepo) GetSessionTurns(_ context.Context, installationID, sessionID string, limit int32) ([]turnrecord.SessionTurn, error) {
	r.seenInstallationID = installationID
	r.seenSessionID = sessionID
	r.seenLimit = limit
	return r.turns, r.err
}

func sessionTurnsEngine(t *testing.T, repo turnrecord.TelemetryRepository, installation *auth.Installation) *gin.Engine {
	t.Helper()
	engine := gin.New()
	engine.GET("/v1/sessions/:session_id/turns", func(c *gin.Context) {
		if installation != nil {
			c.Set("router_installation", installation)
		}
	}, admin.SessionTurnsHandler(turnrecord.Queries{Repo: repo}))
	return engine
}

type sessionTurnBody struct {
	Timestamp               string             `json:"timestamp"`
	RequestID               string             `json:"request_id"`
	TurnType                string             `json:"turn_type"`
	RequestedModel          string             `json:"requested_model"`
	DecisionModel           string             `json:"decision_model"`
	DecisionProvider        string             `json:"decision_provider"`
	DecisionReason          string             `json:"decision_reason"`
	ClassifierLabel         string             `json:"classifier_label"`
	ClassifierProbabilities map[string]float64 `json:"classifier_probabilities"`
	CandidateScores         map[string]float64 `json:"candidate_scores"`
	FallbackReason          string             `json:"fallback_reason"`
	StickyHit               bool               `json:"sticky_hit"`
	InputTokens             int32              `json:"input_tokens"`
	OutputTokens            int32              `json:"output_tokens"`
	ActualCostUSDMicros     int64              `json:"actual_cost_usd_micros"`
	ActualCostUSD           float64            `json:"actual_cost_usd"`
	RequestedCostUSDMicros  int64              `json:"requested_cost_usd_micros"`
	RequestedCostUSD        float64            `json:"requested_cost_usd"`
	TotalLatencyMs          int64              `json:"total_latency_ms"`
}

type sessionTurnsBody struct {
	SessionID string            `json:"session_id"`
	TurnCount int               `json:"turn_count"`
	Truncated bool              `json:"truncated"`
	Turns     []sessionTurnBody `json:"turns"`
}

func getSessionTurns(t *testing.T, engine *gin.Engine, sessionID string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/sessions/"+sessionID+"/turns", nil))
	return rec
}

func TestSessionTurnsHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("reports each turn's model and the reason behind it", func(t *testing.T) {
		repo := &sessionTurnsRepo{turns: []turnrecord.SessionTurn{
			{
				Timestamp:               time.Date(2026, 12, 10, 9, 0, 0, 0, time.FixedZone("PST", -8*60*60)),
				RequestID:               "req-1",
				TurnType:                "main_loop",
				RequestedModel:          "claude-opus",
				DecisionModel:           "deepseek-v4-flash",
				DecisionProvider:        providers.ProviderOpenRouter,
				DecisionReason:          "cluster_argmax",
				ClassifierLabel:         "simple",
				ClassifierProbabilities: []byte(`{"simple":0.7,"hard":0.3}`),
				CandidateScores:         []byte(`{"deepseek-v4-flash":0.82,"glm-5.1":0.79}`),
				InputTokens:             1200,
				OutputTokens:            300,
				ActualCostUSDMicros:     2_500,
				RequestedCostUSDMicros:  40_000,
				TotalLatencyMs:          850,
			},
			{
				Timestamp:       time.Date(2026, 12, 10, 9, 1, 0, 0, time.UTC),
				RequestID:       "req-2",
				DecisionModel:   "kimi-k3",
				DecisionReason:  "fallback",
				FallbackReason:  "provider_unavailable",
				StickyHit:       true,
				CandidateScores: []byte(`null`),
			},
		}}
		installationID := uuid.NewString()
		engine := sessionTurnsEngine(t, repo, &auth.Installation{ID: installationID})

		rec := getSessionTurns(t, engine, "session-1")

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		var body sessionTurnsBody
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, sessionTurnsBody{
			SessionID: "session-1",
			TurnCount: 2,
			Truncated: false,
			Turns: []sessionTurnBody{
				{
					Timestamp:               "2026-12-10T17:00:00Z",
					RequestID:               "req-1",
					TurnType:                "main_loop",
					RequestedModel:          "claude-opus",
					DecisionModel:           "deepseek-v4-flash",
					DecisionProvider:        providers.ProviderOpenRouter,
					DecisionReason:          "cluster_argmax",
					ClassifierLabel:         "simple",
					ClassifierProbabilities: map[string]float64{"simple": 0.7, "hard": 0.3},
					CandidateScores:         map[string]float64{"deepseek-v4-flash": 0.82, "glm-5.1": 0.79},
					InputTokens:             1200,
					OutputTokens:            300,
					ActualCostUSDMicros:     2_500,
					ActualCostUSD:           0.0025,
					RequestedCostUSDMicros:  40_000,
					RequestedCostUSD:        0.04,
					TotalLatencyMs:          850,
				},
				{
					Timestamp:      "2026-12-10T09:01:00Z",
					RequestID:      "req-2",
					DecisionModel:  "kimi-k3",
					DecisionReason: "fallback",
					FallbackReason: "provider_unavailable",
					StickyHit:      true,
				},
			},
		}, body)
		require.NotContains(t, rec.Body.String(), `"candidate_scores":null`)
		require.Equal(t, installationID, repo.seenInstallationID)
		require.Equal(t, "session-1", repo.seenSessionID)
		require.Equal(t, int32(turnrecord.MaxSessionTurns+1), repo.seenLimit)
	})

	t.Run("caps the response and reports truncation", func(t *testing.T) {
		turns := make([]turnrecord.SessionTurn, turnrecord.MaxSessionTurns+1)
		for i := range turns {
			turns[i] = turnrecord.SessionTurn{RequestID: "req", DecisionModel: "m"}
		}
		engine := sessionTurnsEngine(t, &sessionTurnsRepo{turns: turns}, &auth.Installation{ID: uuid.NewString()})

		rec := getSessionTurns(t, engine, "session-1")

		require.Equal(t, http.StatusOK, rec.Code)
		var body sessionTurnsBody
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.True(t, body.Truncated)
		require.Equal(t, turnrecord.MaxSessionTurns, body.TurnCount)
		require.Len(t, body.Turns, turnrecord.MaxSessionTurns)
	})

	t.Run("blind experiment sessions read as not found", func(t *testing.T) {
		repo := &sessionTurnsRepo{turns: []turnrecord.SessionTurn{
			{RequestID: "req-1", DecisionModel: "m"},
			{RequestID: "req-2", DecisionModel: "m", BlindExperiment: true},
		}}
		engine := sessionTurnsEngine(t, repo, &auth.Installation{ID: uuid.NewString()})

		rec := getSessionTurns(t, engine, "session-1")

		require.Equal(t, http.StatusNotFound, rec.Code)
		require.NotContains(t, rec.Body.String(), "decision_model")
	})

	t.Run("a blind arm outside the returned turns still hides the session", func(t *testing.T) {
		// The query reports blind_experiment session-wide, so an arm on an
		// auxiliary span or past the turn cap marks every returned row.
		turns := make([]turnrecord.SessionTurn, turnrecord.MaxSessionTurns+1)
		for i := range turns {
			turns[i] = turnrecord.SessionTurn{RequestID: "req", DecisionModel: "m", BlindExperiment: true}
		}
		engine := sessionTurnsEngine(t, &sessionTurnsRepo{turns: turns}, &auth.Installation{ID: uuid.NewString()})

		rec := getSessionTurns(t, engine, "session-1")

		require.Equal(t, http.StatusNotFound, rec.Code)
		require.NotContains(t, rec.Body.String(), "decision_model")
	})

	t.Run("unknown sessions read as not found", func(t *testing.T) {
		engine := sessionTurnsEngine(t, &sessionTurnsRepo{}, &auth.Installation{ID: uuid.NewString()})

		rec := getSessionTurns(t, engine, "session-1")

		require.Equal(t, http.StatusNotFound, rec.Code)
		decodePublicError(t, rec)
	})

	t.Run("rejects an oversized session id", func(t *testing.T) {
		repo := &sessionTurnsRepo{}
		engine := sessionTurnsEngine(t, repo, &auth.Installation{ID: uuid.NewString()})

		rec := getSessionTurns(t, engine, strings.Repeat("s", requestcontext.MaxClientIdentifierLen+1))

		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Empty(t, repo.seenSessionID)
	})

	t.Run("503s when the repository has no per-turn storage", func(t *testing.T) {
		engine := sessionTurnsEngine(t, stubTelemetryRepo{}, &auth.Installation{ID: uuid.NewString()})

		rec := getSessionTurns(t, engine, "session-1")

		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})

	t.Run("500s on a storage error without leaking it", func(t *testing.T) {
		repo := &sessionTurnsRepo{err: errors.New("connection reset by peer")}
		engine := sessionTurnsEngine(t, repo, &auth.Installation{ID: uuid.NewString()})

		rec := getSessionTurns(t, engine, "session-1")

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.NotContains(t, rec.Body.String(), "connection reset")
	})

	t.Run("401s without an authenticated installation", func(t *testing.T) {
		repo := &sessionTurnsRepo{}
		engine := sessionTurnsEngine(t, repo, nil)

		rec := getSessionTurns(t, engine, "session-1")

		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.Empty(t, repo.seenSessionID)
	})
}
