package routingpolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
)

type failingScorer struct{ err error }

func (s failingScorer) Route(context.Context, router.Request) (router.Decision, error) {
	return router.Decision{}, s.err
}

type noScorerFallback struct{ SessionServing }

func (noScorerFallback) TryServeScorerFallback(context.Context, *TurnRoute, error, router.Request) bool {
	return false
}

func TestSessionTurnScoreLogsRequestLimitRejectionsAtWarn(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		level string
	}{
		{name: "image limit", err: fmt.Errorf("hmm: no eligible candidate: %w", policy.ErrImageLimitExceeded), level: "WARN"},
		{name: "context window", err: fmt.Errorf("hmm: no eligible candidate: %w", policy.ErrContextWindowExceeded), level: "WARN"},
		{name: "no provider credentials", err: fmt.Errorf("hmm: no eligible candidate: %w", policy.ErrNoProviderCredentials), level: "ERROR"},
		{name: "unscorable strategy unavailable", err: fmt.Errorf("hmm: unscorable escalation has no valid floor: %w: %w", policy.ErrNoEligibleArm, router.ErrHMMUnavailable), level: "ERROR"},
		{name: "unclassified", err: errors.New("sidecar unavailable"), level: "ERROR"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
			turn := SessionTurn{Scorer: failingScorer{err: test.err}, Serving: noScorerFallback{}}

			_, fellBack, err := turn.score(ctx, &TurnRoute{})
			require.ErrorIs(t, err, test.err)
			assert.False(t, fellBack)

			var entry map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
			assert.Equal(t, "turnloop scorer failed", entry["msg"])
			assert.Equal(t, test.level, entry["level"])
		})
	}
}
