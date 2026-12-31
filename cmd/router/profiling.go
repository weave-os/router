package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strconv"
	"time"

	"weave-os/router/internal/config"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/profilestore"
	"weave-os/router/internal/profiling"
	"weave-os/router/internal/version"
)

const (
	profileStoreEnv      = "ROUTER_PROFILE_STORE_URI"
	profileIntervalEnv   = "ROUTER_PROFILE_INTERVAL_SECONDS"
	profileCPUEnv        = "ROUTER_PROFILE_CPU_SECONDS"
	profileInuseSpaceEnv = "ROUTER_PROFILE_INUSE_SPACE"

	defaultProfileIntervalSeconds = 600
	maxProfileSettingSeconds      = 3600
	profileCommitLength           = 12
)

func init() {
	runtime.MemProfileRate = memoryProfileRateFromEnv()
}

type profilingSettings struct {
	enabled   bool
	location  profilestore.Location
	collector profiling.Config
}

func memoryProfileRateFromEnv() int {
	if settings, err := profilingSettingsFromEnv(); err != nil || !settings.enabled {
		return 0
	}
	return profiling.MemorySampleBytes
}

func profilingSettingsFromEnv() (profilingSettings, error) {
	uri := config.GetOr(profileStoreEnv, "")
	if uri == "" {
		return profilingSettings{}, nil
	}
	location, err := profilestore.ParseLocation(uri)
	if err != nil {
		return profilingSettings{}, fmt.Errorf("%s: %w", profileStoreEnv, err)
	}
	interval, err := profileSeconds(profileIntervalEnv, defaultProfileIntervalSeconds)
	if err != nil {
		return profilingSettings{}, err
	}
	cpuDuration, err := profileCPUDuration(runtime.GOARCH)
	if err != nil {
		return profilingSettings{}, err
	}
	environment := config.GetOr("ROUTER_DEPLOYMENT_ENV", config.GetOr("ENVIRONMENT", ""))
	if environment == "" {
		return profilingSettings{}, errors.New("profiling needs ROUTER_DEPLOYMENT_ENV or ENVIRONMENT")
	}
	var instance [4]byte
	if _, err := rand.Read(instance[:]); err != nil {
		return profilingSettings{}, fmt.Errorf("generate profiling instance: %w", err)
	}
	settings := profilingSettings{
		enabled:  true,
		location: location,
		collector: profiling.Config{
			Identity: profiling.Identity{
				Environment: environment,
				Service:     observability.ResolveServiceName(config.GetOr("NAME", ""), config.GetOr("OTEL_SERVICE_NAME", "")),
				Revision:    config.GetOr("ROUTER_SERVING_REVISION", config.GetOr("K_REVISION", "local")),
				Commit:      version.Commit[:min(len(version.Commit), profileCommitLength)],
				Instance:    hex.EncodeToString(instance[:]),
			},
			Interval:          interval,
			CPUDuration:       cpuDuration,
			IncludeInuseSpace: config.GetOr(profileInuseSpaceEnv, "false") == "true",
		},
	}
	return settings, settings.collector.Validate()
}

func profileCPUDuration(architecture string) (time.Duration, error) {
	duration, err := profileSeconds(profileCPUEnv, 0)
	if err == nil && duration != 0 && architecture == "arm64" {
		return 0, fmt.Errorf("%s must be 0 on arm64, where a CPU profile can crash the router", profileCPUEnv)
	}
	return duration, err
}

func profileSeconds(key string, fallback int) (time.Duration, error) {
	seconds, err := strconv.Atoi(config.GetOr(key, strconv.Itoa(fallback)))
	if err != nil || seconds < 0 || seconds > maxProfileSettingSeconds {
		return 0, fmt.Errorf("%s must be a whole number of seconds from 0 to %d", key, maxProfileSettingSeconds)
	}
	return time.Duration(seconds) * time.Second, nil
}

func startProfiling(ctx context.Context, logger *slog.Logger) {
	settings, err := profilingSettingsFromEnv()
	if err != nil {
		logger.Error("Profiling is misconfigured and stays off", "err", err)
		return
	}
	if !settings.enabled {
		return
	}
	safeGo(logger, "profiling", func() {
		if err := collectProfiles(ctx, logger, settings); err != nil {
			logger.Error("Profiling could not start and stays off", "err", err)
		}
	})
}

func collectProfiles(ctx context.Context, logger *slog.Logger, settings profilingSettings) error {
	store, closeStore, err := profilestore.Open(ctx, settings.location)
	if err != nil {
		runtime.MemProfileRate = 0
		return err
	}
	defer func() { _ = closeStore() }()
	collector, err := profiling.NewCollector(settings.collector, store, logger)
	if err != nil {
		return err
	}
	identity := settings.collector.Identity
	logger.Info("Profiling enabled", "interval", settings.collector.Interval, "cpu_duration", settings.collector.CPUDuration, "inuse_space", settings.collector.IncludeInuseSpace, "profile_environment", identity.Environment, "profile_service", identity.Service, "profile_revision", identity.Revision, "profile_instance", identity.Instance)
	collector.Run(ctx)
	return nil
}
