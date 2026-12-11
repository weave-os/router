package usage_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"weave-os/router/internal/credentials/usage"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAnthropicUnified_NegativeRemainingClampedToOne(t *testing.T) {
	h := http.Header{}
	h.Set("anthropic-ratelimit-unified-5h-limit", "1000")
	h.Set("anthropic-ratelimit-unified-5h-remaining", "-250")

	snap, ok := usage.ParseAnthropicUnifiedHeaders(h)
	require.True(t, ok)
	assert.InDelta(t, 1.0, snap.Primary.UsedPercent, 1e-9)
	assert.True(t, snap.Exhausted())
}

func TestParseHeaders_RejectsNonFiniteFloats(t *testing.T) {
	badValues := []string{"NaN", "Inf", "-Inf", "infinity"}
	for _, bad := range badValues {
		t.Run(bad, func(t *testing.T) {
			codex := http.Header{}
			codex.Set("x-codex-primary-used-percent", bad)
			_, ok := usage.ParseCodexHeaders(codex)
			assert.False(t, ok)

			anthUtil := http.Header{}
			anthUtil.Set("anthropic-ratelimit-unified-5h-utilization", bad)
			_, ok = usage.ParseAnthropicUnifiedHeaders(anthUtil)
			assert.False(t, ok)

			anthLimit := http.Header{}
			anthLimit.Set("anthropic-ratelimit-unified-5h-limit", bad)
			anthLimit.Set("anthropic-ratelimit-unified-5h-remaining", "100")
			_, ok = usage.ParseAnthropicUnifiedHeaders(anthLimit)
			assert.False(t, ok)
		})
	}
}

func TestObserver_NonFiniteReadingDoesNotClobberExhaustedWindow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	obs := usage.NewObserver([]byte("salt"), 10*time.Minute, func() time.Time { return now })
	key := obs.Key([]byte("sk-ant-oat01-exhausted"))
	obs.Record(key, usage.Snapshot{
		Primary: usage.Window{UsedPercent: 1.0, WindowMinutes: 300, ResetAt: now.Add(time.Hour)},
	})

	h := http.Header{}
	h.Set("anthropic-ratelimit-unified-5h-utilization", "NaN")
	if snap, ok := usage.ParseAnthropicUnifiedHeaders(h); ok {
		obs.Record(key, snap)
	}

	got, ok := obs.Snapshot(key)
	require.True(t, ok)
	assert.True(t, got.ExhaustedAsOf(now))
}

func TestParseResetTime_BoundsUnixSeconds(t *testing.T) {
	cases := []struct {
		raw      string
		wantOK   bool
		wantUnix int64
	}{
		{raw: "0.5", wantOK: false},
		{raw: "NaN", wantOK: false},
		{raw: "Inf", wantOK: false},
		{raw: "-Inf", wantOK: false},
		{raw: "253402300800", wantOK: false},
		{raw: "1e20", wantOK: false},
		{raw: "9223372036854774784", wantOK: false},
		{raw: "1", wantOK: true, wantUnix: 1},
		{raw: "1782702000", wantOK: true, wantUnix: 1782702000},
		{raw: "253402300799", wantOK: true, wantUnix: 253402300799},
		{raw: "9999-12-31T23:59:59-01:00", wantOK: false},
		{raw: "0000-01-01T00:00:00+01:00", wantOK: false},
		{raw: "9999-12-31T23:59:59Z", wantOK: true, wantUnix: 253402300799},
	}

	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			got, ok := usage.ParseResetTime(tc.raw)
			assert.Equal(t, tc.wantOK, ok)
			if !tc.wantOK {
				assert.True(t, got.IsZero())
				return
			}
			assert.Equal(t, tc.wantUnix, got.Unix())
			_, err := json.Marshal(got)
			assert.NoError(t, err)
		})
	}
}
