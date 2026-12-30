package profilestore

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/pprof/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/profiling"
)

func TestLocalCaptureFixture(t *testing.T) {
	directory := os.Getenv("ROUTER_PROFILE_FIXTURE_DIRECTORY")
	if directory == "" {
		t.Skip("set ROUTER_PROFILE_FIXTURE_DIRECTORY to a new private directory")
	}
	require.True(t, filepath.IsAbs(directory))
	require.NoError(t, os.Mkdir(directory, 0o700))
	store, err := openDirectory(directory)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.root.Close()) })
	config := profiling.Config{
		Identity: profiling.Identity{Environment: "local", Service: "router-fixture", Revision: "synthetic", Commit: "unknown", Instance: "00000001"},
		Interval: time.Minute, CPUDuration: time.Second,
	}
	collector, err := profiling.NewCollector(config, store, slog.Default())
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	workers.Go(func() { collector.Run(ctx) })
	for range 4 {
		workers.Go(func() { fixtureWork(ctx) })
	}
	paths := waitForFixture(t, ctx, directory)
	assertFixtureProfile(t, paths[0], "cpu", "nanoseconds")
	assertFixtureProfile(t, paths[1], "alloc_space", "bytes")
}

func waitForFixture(t *testing.T, ctx context.Context, directory string) [2]string {
	t.Helper()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var paths [2]string
		for index, kind := range []string{"cpu", "alloc_space"} {
			files, err := filepath.Glob(filepath.Join(directory, "v1/local/router-fixture", kind, "*/*/*/*/*.pb.gz"))
			require.NoError(t, err)
			if len(files) > 0 {
				paths[index] = files[0]
			}
		}
		if paths[0] != "" && paths[1] != "" {
			return paths
		}
		select {
		case <-ctx.Done():
			t.Fatalf("capture fixture incomplete: %v", paths)
		case <-ticker.C:
		}
	}
}

func assertFixtureProfile(t *testing.T, path, kind, unit string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	parsed, err := profile.ParseData(raw)
	require.NoError(t, err)
	assert.Equal(t, kind, parsed.DefaultSampleType)
	assert.Contains(t, parsed.Comments, "schema=weave.router.profile.v1")
	assert.Equal(t, unit, parsed.SampleType[1].Unit)
	require.NotEmpty(t, parsed.Sample)
	var found bool
	for _, sample := range parsed.Sample {
		assert.Empty(t, sample.Label)
		assert.Empty(t, sample.NumLabel)
		for _, location := range sample.Location {
			for _, line := range location.Line {
				if strings.Contains(line.Function.Name, "fixtureWork") && line.Function.Filename != "" && line.Line > 0 {
					found = true
				}
			}
		}
	}
	assert.True(t, found, "missing symbolized synthetic frame for %s", kind)
}

//go:noinline
func fixtureBlock() []byte {
	return make([]byte, 64<<10)
}

//go:noinline
func fixtureFill(block []byte, seed int) {
	for j := range block {
		block[j] = byte(j*seed + seed)
	}
}

//go:noinline
func fixtureWork(ctx context.Context) {
	var kept [16][]byte
	for i := 0; ctx.Err() == nil; i++ {
		block := fixtureBlock()
		for started := time.Now(); time.Since(started) < time.Millisecond; {
			fixtureFill(block, i)
		}
		kept[i%len(kept)] = block
		time.Sleep(3 * time.Millisecond)
	}
}
