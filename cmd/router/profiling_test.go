package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"weave-os/router/internal/profiling"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProfilingOffByDefault(t *testing.T) {
	t.Setenv(profileStoreEnv, "")
	settings, err := profilingSettingsFromEnv()
	require.NoError(t, err)
	assert.False(t, settings.enabled)
	assert.Equal(t, 0, memoryProfileRateFromEnv())
}

func TestProfilingSettingsFromEnv(t *testing.T) {
	t.Setenv(profileStoreEnv, "file://"+t.TempDir())
	t.Setenv(profileIntervalEnv, "600")
	t.Setenv("ROUTER_DEPLOYMENT_ENV", "production")
	t.Setenv("NAME", "router")
	t.Setenv("K_REVISION", "router-00123-abc")
	settings, err := profilingSettingsFromEnv()
	require.NoError(t, err)
	assert.True(t, settings.enabled)
	assert.Zero(t, settings.collector.CPUDuration, "a store alone must not turn on CPU profiles")
	assert.Equal(t, "production", settings.collector.Identity.Environment)
	assert.Equal(t, "router", settings.collector.Identity.Service)
	assert.Equal(t, "router-00123-abc", settings.collector.Identity.Revision)
	assert.Equal(t, profiling.MemorySampleBytes, memoryProfileRateFromEnv())
}

func TestProfilingRejectsMissingEnvironment(t *testing.T) {
	t.Setenv(profileStoreEnv, "file://"+t.TempDir())
	t.Setenv("ROUTER_DEPLOYMENT_ENV", "")
	t.Setenv("ENVIRONMENT", "")
	_, err := profilingSettingsFromEnv()
	require.Error(t, err)
	assert.Equal(t, 0, memoryProfileRateFromEnv())
}

func TestHeapSamplingIsOffInAProcessStartedWithoutProfiling(t *testing.T) {
	require.Empty(t, os.Getenv(profileStoreEnv))
	assert.Zero(t, runtime.MemProfileRate, "linking the heap profiler turns sampling on unless init turns it off")
}

func TestHeapSamplingTurnsOffWhenTheStoreCannotOpen(t *testing.T) {
	notADirectory := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(notADirectory, nil, 0o600))
	t.Setenv(profileStoreEnv, "file://"+notADirectory)
	t.Setenv("ENVIRONMENT", "local")
	previousRate := runtime.MemProfileRate
	t.Cleanup(func() { runtime.MemProfileRate = previousRate })
	settings, err := profilingSettingsFromEnv()
	require.NoError(t, err)
	runtime.MemProfileRate = profiling.MemorySampleBytes
	require.Error(t, collectProfiles(t.Context(), slog.New(slog.DiscardHandler), settings))
	assert.Zero(t, runtime.MemProfileRate)
}

func TestBadProfilingSettingsLeaveProfilingOff(t *testing.T) {
	for name, override := range map[string][2]string{
		"unknown scheme":        {profileStoreEnv, "s3://bucket/prefix"},
		"interval too short":    {profileIntervalEnv, "1"},
		"interval not a number": {profileIntervalEnv, "ten"},
		"capture too long":      {profileCPUEnv, "600"},
		"unsafe service":        {"NAME", "Router Service"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(profileStoreEnv, "file://"+t.TempDir())
			t.Setenv("ENVIRONMENT", "local")
			t.Setenv(override[0], override[1])
			_, err := profilingSettingsFromEnv()
			require.Error(t, err)
			assert.Zero(t, memoryProfileRateFromEnv())
			startProfiling(t.Context(), slog.New(slog.DiscardHandler))
		})
	}
}

func TestCPUProfilesNeedTheirOwnSettingAndNeverRunOnArm64(t *testing.T) {
	for _, tc := range []struct {
		architecture, seconds string
		want                  time.Duration
		refused               bool
	}{
		{architecture: "amd64", seconds: ""},
		{architecture: "amd64", seconds: "10", want: 10 * time.Second},
		{architecture: "arm64", seconds: ""},
		{architecture: "arm64", seconds: "0"},
		{architecture: "arm64", seconds: "10", refused: true},
	} {
		t.Run(tc.architecture+" "+tc.seconds, func(t *testing.T) {
			t.Setenv(profileCPUEnv, tc.seconds)
			got, err := profileCPUDuration(tc.architecture)
			if tc.refused {
				require.ErrorContains(t, err, "must be 0 on arm64")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestProfileSecondsRejectsValuesThatWouldOverflowIntoRange(t *testing.T) {
	for _, value := range []string{"-36028797018963958", "36028797018963978", "9223372036854775807", "9223372036854775808", "-1", "3601", " 10", "10s", "1e1"} {
		t.Setenv(profileCPUEnv, value)
		_, err := profileCPUDuration("amd64")
		require.ErrorContains(t, err, "whole number of seconds from 0 to 3600", value)
	}
}
