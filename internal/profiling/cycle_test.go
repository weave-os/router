package profiling

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/google/pprof/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type storeFunc func(ctx context.Context, key string, payload []byte) error

func (f storeFunc) Write(ctx context.Context, key string, payload []byte) error {
	return f(ctx, key, payload)
}

func newTestCollector(t *testing.T, store Store, logs io.Writer) *Collector {
	t.Helper()
	collector, err := NewCollector(validConfig(), store, slog.New(slog.NewTextHandler(logs, nil)))
	require.NoError(t, err)
	collector.config.CPUDuration = 50 * time.Millisecond
	_, err = collector.advanceBaseline()
	require.NoError(t, err)
	return collector
}

func storedTypes(keys []string) []string {
	types := make([]string, 0, len(keys))
	for _, key := range keys {
		types = append(types, strings.Split(key, "/")[3])
	}
	return types
}

func TestCycleStoresOneObjectPerType(t *testing.T) {
	for name, tc := range map[string]struct {
		includeInuse bool
		want         []string
	}{
		"default":          {want: []string{"cpu", "alloc_space"}},
		"with inuse_space": {includeInuse: true, want: []string{"cpu", "alloc_space", "inuse_space"}},
	} {
		t.Run(name, func(t *testing.T) {
			store := &memoryStore{}
			collector := newTestCollector(t, store, io.Discard)
			collector.config.IncludeInuseSpace = tc.includeInuse
			collector.captureCycle(t.Context())
			require.Equal(t, tc.want, storedTypes(store.keys))
			for i, payload := range store.payloads {
				parsed, err := profile.ParseData(payload)
				require.NoError(t, err)
				window := time.Duration(parsed.DurationNanos)
				start := time.Unix(0, parsed.TimeNanos)
				assert.Equal(t, collector.config.Identity.objectKey(Type(tc.want[i]), start, window), store.keys[i], "the key and the profile must describe the same window")
				assert.Equal(t, tc.want[i], parsed.DefaultSampleType)
			}
		})
	}
}

func TestCycleWithoutCPUNeverStartsTheCPUProfiler(t *testing.T) {
	var logs bytes.Buffer
	store := &memoryStore{}
	collector := newTestCollector(t, store, &logs)
	collector.config.CPUDuration = 0
	collector.baseline.takenAt = collector.baseline.takenAt.Add(-time.Second)
	require.NoError(t, pprof.StartCPUProfile(io.Discard))
	collector.captureCycle(t.Context())
	pprof.StopCPUProfile()
	assert.Equal(t, []string{"alloc_space"}, storedTypes(store.keys))
	assert.Empty(t, logs.String(), "starting a second CPU profile would have been logged as a dropped profile")
}

func TestAllocationWindowsAreContiguous(t *testing.T) {
	store := &memoryStore{}
	collector := newTestCollector(t, store, io.Discard)
	collector.captureCycle(t.Context())
	collector.captureCycle(t.Context())
	var windows []*profile.Profile
	for i, profileType := range storedTypes(store.keys) {
		if profileType == string(TypeAllocSpace) {
			parsed, err := profile.ParseData(store.payloads[i])
			require.NoError(t, err)
			windows = append(windows, parsed)
		}
	}
	require.Len(t, windows, 2)
	gap := windows[1].TimeNanos - (windows[0].TimeNanos + windows[0].DurationNanos)
	assert.InDelta(t, 0, gap, float64(2*time.Millisecond))
}

func TestFailingStoreDoesNotStopLaterCaptures(t *testing.T) {
	var logs bytes.Buffer
	attempts := 0
	collector := newTestCollector(t, storeFunc(func(context.Context, string, []byte) error {
		attempts++
		return errors.New("store unavailable")
	}), &logs)
	collector.captureCycle(t.Context())
	collector.captureCycle(t.Context())
	assert.Equal(t, 4, attempts)
	assert.Equal(t, 4, strings.Count(logs.String(), "Profile dropped"))
}

func TestHungStoreIsAbandonedAtTheWriteTimeout(t *testing.T) {
	collector := newTestCollector(t, storeFunc(func(ctx context.Context, _ string, _ []byte) error {
		<-ctx.Done()
		return ctx.Err()
	}), io.Discard)
	collector.writeTimeout = 20 * time.Millisecond
	started := time.Now()
	collector.captureCycle(t.Context())
	assert.Less(t, time.Since(started), 5*time.Second)
}

func TestCancelDuringCPUCaptureStoresNothingAndReleasesTheProfiler(t *testing.T) {
	var logs bytes.Buffer
	store := &memoryStore{}
	collector := newTestCollector(t, store, &logs)
	collector.config.CPUDuration = time.Minute
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	collector.captureCycle(ctx)
	assert.Less(t, time.Since(started), 5*time.Second)
	assert.Empty(t, store.keys)
	assert.Empty(t, logs.String(), "a shutdown is not a dropped profile")
	require.NoError(t, pprof.StartCPUProfile(io.Discard))
	pprof.StopCPUProfile()
}

func TestBusyCPUProfilerStillStoresAllocations(t *testing.T) {
	var logs bytes.Buffer
	store := &memoryStore{}
	collector := newTestCollector(t, store, &logs)
	collector.baseline.takenAt = collector.baseline.takenAt.Add(-time.Second)
	require.NoError(t, pprof.StartCPUProfile(io.Discard))
	collector.captureCycle(t.Context())
	pprof.StopCPUProfile()
	assert.Equal(t, []string{"alloc_space"}, storedTypes(store.keys), logs.String())
	assert.Contains(t, logs.String(), "cpu profiling already in use")
}

func TestExhaustedBudgetSkipsTheWholeCycle(t *testing.T) {
	store := &memoryStore{}
	collector := newTestCollector(t, store, io.Discard)
	collector.budget.limit = 1
	collector.captureCycle(t.Context())
	assert.Empty(t, store.keys)
	collector.budget.limit = 0
	started := time.Now()
	collector.captureCycle(t.Context())
	assert.Less(t, time.Since(started), collector.config.CPUDuration, "no CPU capture runs once the budget is spent")
}

func TestCaptureDropsPprofLabels(t *testing.T) {
	store := &memoryStore{}
	collector := newTestCollector(t, store, io.Discard)
	collector.config.CPUDuration = 500 * time.Millisecond
	done := make(chan struct{})
	go func() {
		defer close(done)
		pprof.Do(t.Context(), pprof.Labels("installation_id", "synthetic-installation"), func(context.Context) {
			captureSink = burnForCapture(time.Now().Add(700 * time.Millisecond))
		})
	}()
	collector.captureCycle(t.Context())
	<-done
	parsed, err := profile.ParseData(store.payloads[0])
	require.NoError(t, err)
	require.True(t, hasFunction(parsed, "spinForCapture"), "the labelled work must be in the profile for this test to mean anything")
	for _, payload := range store.payloads {
		raw := string(gunzipRaw(t, payload))
		assert.NotContains(t, raw, "installation_id")
		assert.NotContains(t, raw, "synthetic-installation")
	}
}

func TestWindowsOverAnHourAreDropped(t *testing.T) {
	var logs bytes.Buffer
	store := &memoryStore{}
	collector := newTestCollector(t, store, &logs)
	collector.config.CPUDuration = 0
	collector.baseline.takenAt = time.Now().Add(-maxWindow - time.Minute)
	collector.captureCycle(t.Context())
	assert.Empty(t, store.keys)
	assert.Contains(t, logs.String(), "profile window")
}

func TestWindowLimits(t *testing.T) {
	require.NoError(t, checkWindow(minWindow))
	require.NoError(t, checkWindow(maxWindow))
	require.ErrorContains(t, checkWindow(minWindow-1), "profile window")
	require.ErrorContains(t, checkWindow(maxWindow+1), "profile window")
}

func TestOversizedRuntimeProfileIsRejectedBeforeParsing(t *testing.T) {
	_, err := parseRuntimeProfile(make([]byte, maxCompressedBytes+1))
	require.ErrorContains(t, err, "bytes compressed, limit")
}

func TestOversizedProfilesAreDropped(t *testing.T) {
	random := make([]byte, maxCompressedBytes)
	_, err := rand.Read(random)
	require.NoError(t, err)
	for limit, functionName := range map[string]string{
		"bytes uncompressed, limit": strings.Repeat("a", maxUncompressedBytes+1),
		"bytes compressed, limit":   hex.EncodeToString(random),
	} {
		source := syntheticSource()
		source.Function[0].Name = functionName
		samples, err := stacksOnly(source, TypeAllocSpace)
		require.NoError(t, err)
		_, err = validIdentity().encode(capture{profileType: TypeAllocSpace, start: time.Now(), window: time.Minute, samples: samples})
		require.ErrorContains(t, err, limit)
	}
}
