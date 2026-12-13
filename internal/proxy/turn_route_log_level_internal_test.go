package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/routingpolicy"
)

func TestRouteTurnLogsRequestLimitRejectionsAtWarn(t *testing.T) {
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
			log := slog.New(slog.NewJSONHandler(&logs, nil))
			now := time.Now()

			_, _, err := routeTurn(context.Background(), &Service{}, func() time.Time { return now }, log,
				routeTurnRequest{Started: now, FailureMessage: "Routing failed"},
				func(context.Context) (routingpolicy.TurnRoute, error) { return routingpolicy.TurnRoute{}, test.err })
			require.ErrorIs(t, err, test.err)

			var entry map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
			assert.Equal(t, "Routing failed", entry["msg"])
			assert.Equal(t, test.level, entry["level"])
		})
	}
}

func TestRouteTurnLogsHandoffDeadlineBelowRoutingFailure(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	now := time.Now()
	ctx := conversation.WithHandoffPreparation(context.Background())

	_, _, err := routeTurn(ctx, &Service{}, func() time.Time { return now }, log,
		routeTurnRequest{Started: now, FailureMessage: "Routing failed"},
		func(context.Context) (routingpolicy.TurnRoute, error) {
			return routingpolicy.TurnRoute{}, context.DeadlineExceeded
		})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	var entry map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
	assert.Equal(t, "WARN", entry["level"])
	assert.Equal(t, "handoff preparation deadline exceeded", entry["msg"])
}

func TestRouteTurnStillLogsDeadlineOutsideHandoff(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	now := time.Now()

	_, _, err := routeTurn(context.Background(), &Service{}, func() time.Time { return now }, log,
		routeTurnRequest{Started: now, FailureMessage: "Routing failed"},
		func(context.Context) (routingpolicy.TurnRoute, error) {
			return routingpolicy.TurnRoute{}, context.DeadlineExceeded
		})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	var entry map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
	assert.Equal(t, "ERROR", entry["level"])
	assert.Equal(t, "Routing failed", entry["msg"])
}
