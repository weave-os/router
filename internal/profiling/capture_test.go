package profiling

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/pprof/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memoryStore struct {
	keys     []string
	payloads [][]byte
}

func (m *memoryStore) Write(_ context.Context, key string, payload []byte) error {
	m.keys = append(m.keys, key)
	m.payloads = append(m.payloads, payload)
	return nil
}

func gunzipRaw(t *testing.T, payload []byte) []byte {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(payload))
	require.NoError(t, err)
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	return raw
}

func sampleTypeNames(p *profile.Profile) []string {
	names := make([]string, 0, len(p.SampleType))
	for _, sampleType := range p.SampleType {
		names = append(names, sampleType.Type)
	}
	return names
}

func hasFunction(p *profile.Profile, substring string) bool {
	for _, location := range p.Location {
		for _, line := range location.Line {
			if strings.Contains(line.Function.Name, substring) {
				return true
			}
		}
	}
	return false
}

func syntheticSource() *profile.Profile {
	function := &profile.Function{ID: 1, Name: "example.allocate", Filename: "allocate.go"}
	location := &profile.Location{ID: 1, Line: []profile.Line{{Function: function, Line: 7}}}
	return &profile.Profile{
		SampleType: []*profile.ValueType{
			{Type: "inuse_objects", Unit: "count"},
			{Type: "alloc_space", Unit: "bytes"},
			{Type: "alloc_objects", Unit: "count"},
			{Type: "inuse_space", Unit: "bytes"},
		},
		PeriodType: &profile.ValueType{Type: "space", Unit: "bytes"},
		Period:     524288,
		Function:   []*profile.Function{function},
		Location:   []*profile.Location{location},
		Sample: []*profile.Sample{{
			Location: []*profile.Location{location},
			Value:    []int64{3, 4096, 2, 9},
			Label:    map[string][]string{"request_id": {"req-secret"}},
			NumLabel: map[string][]int64{"tenant_number": {31337}},
		}},
	}
}

func TestStacksOnlyKeepsNamedColumnsAndDropsLabels(t *testing.T) {
	selected, err := stacksOnly(syntheticSource(), TypeAllocSpace)
	require.NoError(t, err)
	assert.Equal(t, []string{"alloc_objects", "alloc_space"}, sampleTypeNames(selected))
	require.Len(t, selected.Sample, 1)
	assert.Equal(t, []int64{2, 4096}, selected.Sample[0].Value)
	assert.Empty(t, selected.Sample[0].Label)
	assert.Empty(t, selected.Sample[0].NumLabel)
	assert.True(t, hasFunction(selected, "example.allocate"))
}

func TestEncodeWritesSchemaAndStripsLabels(t *testing.T) {
	selected, err := stacksOnly(syntheticSource(), TypeAllocSpace)
	require.NoError(t, err)
	payload, err := validIdentity().encode(capture{
		profileType: TypeAllocSpace,
		start:       time.Date(2026, 12, 28, 21, 5, 12, 0, time.UTC),
		window:      time.Minute,
		samples:     selected,
	})
	require.NoError(t, err)
	raw := gunzipRaw(t, payload)
	assert.NotContains(t, string(raw), "req-secret")
	assert.NotContains(t, string(raw), "tenant_number")
	parsed, err := profile.ParseUncompressed(raw)
	require.NoError(t, err)
	assert.Equal(t, "alloc_space", parsed.DefaultSampleType)
	assert.Equal(t, []string{"alloc_objects", "alloc_space"}, sampleTypeNames(parsed))
	assert.Equal(t, time.Minute.Nanoseconds(), parsed.DurationNanos)
	assert.Contains(t, parsed.Comments, "schema=weave.router.profile.v1")
	assert.Contains(t, parsed.Comments, "service=router")
	assert.Contains(t, parsed.Comments, "instance=4f2c9a1b")
}

//go:noinline
func spinForCapture(seed int) int {
	for i := 0; i < 20000; i++ {
		seed = seed*31 + i
	}
	return seed
}

var captureSink int

func burnForCapture(until time.Time) int {
	total := 0
	for time.Now().Before(until) {
		total += spinForCapture(total)
	}
	return total
}

func TestCaptureCPUReturnsSymbolizedSamples(t *testing.T) {
	until := time.Now().Add(1500 * time.Millisecond)
	done := make(chan struct{})
	go func() {
		defer close(done)
		captureSink = burnForCapture(until)
	}()
	captured, err := captureCPU(context.Background(), time.Second)
	require.NoError(t, err)
	<-done
	assert.Equal(t, TypeCPU, captured.profileType)
	assert.GreaterOrEqual(t, captured.window, time.Second)
	assert.Equal(t, []string{"samples", "cpu"}, sampleTypeNames(captured.samples))
	require.NotEmpty(t, captured.samples.Sample)
	assert.True(t, hasFunction(captured.samples, "spinForCapture") || hasFunction(captured.samples, "burnForCapture"))
}

var allocationSink [][]byte

//go:noinline
func allocateBeforeWindow(count int) {
	for i := 0; i < count; i++ {
		allocationSink = append(allocationSink, make([]byte, 1024))
	}
}

//go:noinline
func allocateForCapture(count int) {
	for i := 0; i < count; i++ {
		allocationSink = append(allocationSink, make([]byte, 1024))
	}
}

func TestAllocationWindowCountsOnlyNewAllocations(t *testing.T) {
	t.Cleanup(func() { allocationSink = nil })
	collector, err := NewCollector(validConfig(), &memoryStore{}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	allocateBeforeWindow(32768)
	_, err = collector.advanceBaseline()
	require.NoError(t, err)
	previous := collector.baseline
	require.True(t, hasFunction(previous.allocations, "allocateBeforeWindow"))
	allocateForCapture(32768)
	_, err = collector.advanceBaseline()
	require.NoError(t, err)
	window, err := allocationsBetween(previous, collector.baseline)
	require.NoError(t, err)
	assert.Equal(t, TypeAllocSpace, window.profileType)
	require.NotEmpty(t, window.samples.Sample)
	var allocatedBytes int64
	for _, sample := range window.samples.Sample {
		assert.GreaterOrEqual(t, sample.Value[1], int64(0))
		allocatedBytes += sample.Value[1]
	}
	assert.GreaterOrEqual(t, allocatedBytes, int64(32768*1024/2))
	assert.True(t, hasFunction(window.samples, "allocateForCapture"))
	assert.False(t, hasFunction(window.samples, "allocateBeforeWindow"))
}
