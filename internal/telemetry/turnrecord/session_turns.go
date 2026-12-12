package turnrecord

import (
	"context"
	"time"

	"weave-os/router/internal/requestcontext"
)

// MaxSessionTurns caps how many turns one session-turns read returns. Readers
// fetch one extra row to report truncation.
const MaxSessionTurns = 500

// SessionTurn is one turn-serving span of a client session and the routing
// decision behind it.
type SessionTurn struct {
	Timestamp               time.Time
	RequestID               string
	TurnType                string
	RequestedModel          string
	DecisionModel           string
	DecisionProvider        string
	DecisionReason          string
	ClassifierLabel         string
	FallbackReason          string
	StickyHit               bool
	ClassifierProbabilities []byte
	CandidateScores         []byte
	InputTokens             int32
	OutputTokens            int32
	ActualCostUSDMicros     int64
	RequestedCostUSDMicros  int64
	TotalLatencyMs          int64
	// BlindExperiment is session-wide: true on every row when any upstream or
	// auxiliary span of the session carries a blind-experiment arm.
	BlindExperiment bool
}

// SessionTurnsRepository reads one session's turns. It is separate from
// TelemetryRepository so repositories without per-turn storage need no stub.
type SessionTurnsRepository interface {
	GetSessionTurns(ctx context.Context, installationID, sessionID string, limit int32) ([]SessionTurn, error)
}

// SessionTurns returns up to limit turns of one session, oldest first, scoped
// to the installation.
func (q Queries) SessionTurns(ctx context.Context, installationID, sessionID string, limit int32) ([]SessionTurn, error) {
	if sessionID == "" || len(sessionID) > requestcontext.MaxClientIdentifierLen {
		return nil, ErrInvalidSessionID
	}
	repo, ok := q.Repo.(SessionTurnsRepository)
	if !ok {
		return nil, ErrSessionCostUnavailable
	}
	return repo.GetSessionTurns(ctx, installationID, sessionID, limit)
}
