package main

import (
	"testing"

	"weave-os/router/internal/server"
	"weave-os/router/internal/telemetry/capture"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContentCaptureFromEnv(t *testing.T) {
	const syntheticPattern = `synthetic-(?:user|response)-sentinel`
	managed, selfhosted := server.DeploymentModeManaged, server.DeploymentModeSelfHosted
	tests := []struct {
		name       string
		deployment server.DeploymentMode
		mode       string
		pattern    string
		wantMode   capture.Mode
		redacted   bool
		wantError  bool
	}{
		{name: "unset", deployment: managed, wantMode: capture.Off},
		{name: "invalid mode", deployment: managed, mode: "unexpected", pattern: syntheticPattern, wantMode: capture.Off},
		{name: "hashed ignores redaction configuration", deployment: managed, mode: "hashed", pattern: "[", wantMode: capture.Hashed},
		{name: "managed full missing redactor", deployment: managed, mode: "full", wantMode: capture.Hashed, wantError: true},
		{name: "managed full malformed redactor", deployment: managed, mode: "full", pattern: "[", wantMode: capture.Hashed, wantError: true},
		{name: "managed full redacted", deployment: managed, mode: "full", pattern: syntheticPattern, wantMode: capture.Full, redacted: true},
		{name: "self-hosted full opted in", deployment: selfhosted, mode: "full", wantMode: capture.Full},
		{name: "self-hosted full redacted", deployment: selfhosted, mode: "full", pattern: syntheticPattern, wantMode: capture.Full, redacted: true},
		{name: "self-hosted full invalid redactor", deployment: selfhosted, mode: "full", pattern: "^", wantMode: capture.Hashed, wantError: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WV_CAPTURE_CONTENT", tc.mode)
			t.Setenv("WV_CAPTURE_REDACT_PATTERN", tc.pattern)
			t.Setenv("WV_CAPTURE_MAX_BYTES", "2048")
			deps, err := contentCaptureFromEnv(tc.deployment)
			if tc.wantError {
				require.ErrorContains(t, err, "WV_CAPTURE_REDACT_PATTERN")
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantMode, deps.ContentCapture)
			assert.Equal(t, 2048, deps.ContentCaptureMaxBytes)
			if !tc.redacted {
				assert.Nil(t, deps.Redactor)
				return
			}
			require.NotNil(t, deps.Redactor)
			assert.Equal(t, `{"unchanged":"[REDACTED] and [REDACTED]"}`, deps.Redactor(`{"unchanged":"synthetic-user-sentinel and synthetic-user-sentinel"}`, capture.ContentKindRequest))
			assert.Equal(t, `{"unchanged":"[REDACTED]"}`, deps.Redactor(`{"unchanged":"synthetic-response-sentinel"}`, capture.ContentKindResponse))
		})
	}
}
