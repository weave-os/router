package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfiguredByokFeeRate(t *testing.T) {
	for _, raw := range []string{"NaN", "+Inf", "-Inf", "invalid", "1e999"} {
		t.Setenv("BYOK_FEE_RATE", raw)
		_, err := configuredByokFeeRate()
		require.EqualError(t, err, "BYOK_FEE_RATE must be a finite number")
	}
	for _, raw := range []string{"1.000001", "1e300"} {
		t.Setenv("BYOK_FEE_RATE", raw)
		_, err := configuredByokFeeRate()
		require.EqualError(t, err, "BYOK_FEE_RATE must not exceed 1 (100%)")
	}
	t.Setenv("BYOK_FEE_RATE", "-0.05")
	_, err := configuredByokFeeRate()
	require.EqualError(t, err, "BYOK_FEE_RATE must not be negative")

	for raw, want := range map[string]float64{"": 0, "0": 0, "0.01234": 0.01234, "1": 1} {
		t.Setenv("BYOK_FEE_RATE", raw)
		rate, err := configuredByokFeeRate()
		require.NoError(t, err)
		assert.InDelta(t, want, rate, 0)
	}
}

func TestParseEnvFloatAcceptsZeroAndNegative(t *testing.T) {
	const key = "ROUTER_TEST_FLOAT"
	t.Setenv(key, "-0.5")
	assert.InDelta(t, -0.5, parseEnvFloat(key, 1), 0)
	t.Setenv(key, "0")
	assert.InDelta(t, 0.0, parseEnvFloat(key, 1), 0)
	t.Setenv(key, "x")
	assert.InDelta(t, 1.0, parseEnvFloat(key, 1), 0)
}

func TestParseEnvDurationMsRejectsZero(t *testing.T) {
	const key = "ROUTER_TEST_DURATION_MS"
	t.Setenv(key, "0")
	assert.Equal(t, time.Second, parseEnvDurationMs(key, time.Second))
	t.Setenv(key, "250")
	assert.Equal(t, 250*time.Millisecond, parseEnvDurationMs(key, time.Second))
}

func TestFeedbackLinkTTLZeroMeansNeverExpire(t *testing.T) {
	t.Setenv("ROUTER_FEEDBACK_LINK_TTL_SEC", "")
	assert.Equal(t, 30*24*time.Hour, feedbackLinkTTL())
	t.Setenv("ROUTER_FEEDBACK_LINK_TTL_SEC", "0")
	assert.Equal(t, time.Duration(0), feedbackLinkTTL())
	t.Setenv("ROUTER_FEEDBACK_LINK_TTL_SEC", "-1")
	assert.Equal(t, 30*24*time.Hour, feedbackLinkTTL())
}

func TestSSEKeepaliveIntervalZeroDisables(t *testing.T) {
	t.Setenv("ROUTER_SSE_KEEPALIVE_INTERVAL_SECONDS", "")
	assert.Equal(t, 15*time.Second, sseKeepaliveInterval())
	t.Setenv("ROUTER_SSE_KEEPALIVE_INTERVAL_SECONDS", "0")
	assert.Equal(t, time.Duration(0), sseKeepaliveInterval())
	t.Setenv("ROUTER_SSE_KEEPALIVE_INTERVAL_SECONDS", "-3")
	assert.Equal(t, 15*time.Second, sseKeepaliveInterval())
}
