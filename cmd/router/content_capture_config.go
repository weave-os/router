package main

import (
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/config"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/server"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/capture"
)

func contentCaptureFromEnv(deployment server.DeploymentMode) (proxy.TelemetryDeps, error) {
	deps := proxy.TelemetryDeps{
		ContentCapture:         capture.ParseMode(config.GetOr("WV_CAPTURE_CONTENT", "")),
		ContentCaptureMaxBytes: parseEnvInt("WV_CAPTURE_MAX_BYTES", 1<<20),
	}
	if deps.ContentCapture != capture.Full {
		return deps, nil
	}
	pattern := config.GetOr("WV_CAPTURE_REDACT_PATTERN", "")
	if pattern == "" && deployment == server.DeploymentModeSelfHosted {
		return deps, nil
	}
	if pattern == "" {
		deps.ContentCapture = capture.Hashed
		return deps, errors.New("managed full capture requires WV_CAPTURE_REDACT_PATTERN")
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil || strings.TrimSpace(pattern) == "" || compiled.MatchString("") {
		deps.ContentCapture = capture.Hashed
		return deps, errors.New("WV_CAPTURE_REDACT_PATTERN must be a valid non-empty-matching regular expression")
	}
	deps.Redactor = func(content string, _ capture.ContentKind) string {
		return compiled.ReplaceAllString(content, "[REDACTED]")
	}
	return deps, nil
}

func proxyTelemetryDepsFromEnv(deployment server.DeploymentMode, logger *slog.Logger, turnClock telemetry.SessionTurnClock, billingSvc *billing.Service, flags proxy.TelemetryFlags) proxy.TelemetryDeps {
	deps, err := contentCaptureFromEnv(deployment)
	if err != nil {
		logger.Warn("Full content capture unavailable; using hashed mode", "err", err)
	}
	logger.Info("Router content capture configured", "mode", deps.ContentCapture.String(), "max_bytes", deps.ContentCaptureMaxBytes)
	deps.Clock = time.Now
	deps.SessionTurnClock = turnClock
	deps.Billing = billingSvc
	deps.Flags = &flags
	return deps
}

func withContentCaptureMode(features server.Features, mode capture.Mode) server.Features {
	features.ContentCaptureMode = mode
	return features
}
