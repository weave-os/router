package credentials_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/subscriptions"
)

func TestSpentPlanKeepsTheLaterResetWhenAnEarlierOneIsWrittenLast(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	var plans credentials.SessionSpentPlans
	plans.Mark("session", subscriptions.ProviderCodex, now.Add(24*time.Hour), now.Add(2*time.Hour))
	plans.Mark("session", subscriptions.ProviderCodex, now.Add(24*time.Hour), now.Add(time.Hour))

	resetAt, recorded := plans.RecordedReset("session", subscriptions.ProviderCodex)
	require.True(t, recorded)
	require.Equal(t, now.Add(2*time.Hour), resetAt)
}
