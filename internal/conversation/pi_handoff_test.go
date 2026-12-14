package conversation_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/breaker"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

func testPiHandoff() (conversation.PiHandoff, time.Time) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	return conversation.PiHandoff{
		Secret: []byte("synthetic-pi-handoff-test-secret-32b"),
		Now:    func() time.Time { return now },
	}, now
}

func TestPiHandoffMintAndParseOmitsRuntimeProbes(t *testing.T) {
	handoff, now := testPiHandoff()
	installationID := uuid.New()
	claims := conversation.HandoffClaims{
		Purpose:        conversation.HandoffContinuation,
		APIKeyID:       "synthetic-key",
		SessionID:      "synthetic-session",
		RequestedModel: "claude-opus-5-5",
		Route: routingpolicy.TurnRoute{
			InstallationID:        installationID,
			SessionKey:            [sessionpin.SessionKeyLen]byte{1, 2, 3},
			Decision:              router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5-5", Reason: "hmm_policy"},
			CooldownProbes:        map[string]time.Time{"claude-opus-5-5": now.Add(time.Minute)},
			CooldownProbeReleases: []func(){func() {}},
			OverloadProbe:         &breaker.Probe{Model: "claude-opus-5-5"},
		},
	}

	token, err := handoff.Mint(claims)
	require.NoError(t, err, "minting a Pi handoff with active probe releases must not fail JSON marshaling")

	parts := strings.Split(token, ".")
	require.Len(t, parts, 3)
	rawPayload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var payload struct {
		Route map[string]any `json:"route"`
	}
	require.NoError(t, json.Unmarshal(rawPayload, &payload))
	assert.NotContains(t, payload.Route, "CooldownProbeReleases")
	assert.NotContains(t, payload.Route, "OverloadProbe")

	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, claims.APIKeyID)
	body, err := json.Marshal(map[string]any{conversation.PiHandoffField: token, "model": "claude-opus-5-5"})
	require.NoError(t, err)

	parsedCtx, clean, err := handoff.Parse(ctx, body, installationID)
	require.NoError(t, err)
	assert.NotContains(t, string(clean), conversation.PiHandoffField)
	decoded := conversation.HandoffFromContext(parsedCtx)
	require.NotNil(t, decoded)
	assert.Equal(t, claims.Route.Decision, decoded.Route.Decision)
	assert.Equal(t, claims.Route.CooldownProbes, decoded.Route.CooldownProbes)
	assert.Nil(t, decoded.Route.CooldownProbeReleases)
	assert.Nil(t, decoded.Route.OverloadProbe)
}

func TestPiHandoffMintOmitsOverloadProbeWithoutCooldownReleases(t *testing.T) {
	handoff, _ := testPiHandoff()
	installationID := uuid.New()
	claims := conversation.HandoffClaims{
		Purpose:        conversation.HandoffContinuation,
		APIKeyID:       "synthetic-key",
		SessionID:      "synthetic-session",
		RequestedModel: "claude-opus-5-5",
		Route: routingpolicy.TurnRoute{
			InstallationID: installationID,
			Decision:       router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5-5"},
			OverloadProbe:  &breaker.Probe{Model: "claude-opus-5-5"},
		},
	}

	token, err := handoff.Mint(claims)
	require.NoError(t, err)

	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, claims.APIKeyID)
	body, err := json.Marshal(map[string]any{conversation.PiHandoffField: token})
	require.NoError(t, err)

	parsedCtx, _, err := handoff.Parse(ctx, body, installationID)
	require.NoError(t, err)
	decoded := conversation.HandoffFromContext(parsedCtx)
	require.NotNil(t, decoded)
	assert.Nil(t, decoded.Route.OverloadProbe, "OverloadProbe must not round-trip with a nil internal circuit")
}

func TestPiHandoffParseIgnoresLegacyProbeFields(t *testing.T) {
	handoff, now := testPiHandoff()
	installationID := uuid.New()
	legacyToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss":             "weave-pi-handoff-v1",
		"exp":             now.Add(5 * time.Minute).Unix(),
		"purpose":         string(conversation.HandoffContinuation),
		"key":             "synthetic-key",
		"session":         "synthetic-session",
		"requested_model": "claude-opus-5-5",
		"route": map[string]any{
			"InstallationID":        installationID.String(),
			"Decision":              map[string]any{"Provider": providers.ProviderAnthropic, "Model": "claude-opus-5-5"},
			"CooldownProbeReleases": nil,
			"OverloadProbe":         map[string]any{"Model": "claude-opus-5-5"},
		},
	}).SignedString(handoff.Secret)
	require.NoError(t, err)

	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, "synthetic-key")
	body, err := json.Marshal(map[string]any{conversation.PiHandoffField: legacyToken})
	require.NoError(t, err)

	parsedCtx, _, err := handoff.Parse(ctx, body, installationID)
	require.NoError(t, err)
	decoded := conversation.HandoffFromContext(parsedCtx)
	require.NotNil(t, decoded)
	assert.Equal(t, "claude-opus-5-5", decoded.Route.Decision.Model)
	assert.Nil(t, decoded.Route.CooldownProbeReleases)
	assert.Nil(t, decoded.Route.OverloadProbe)
}
