package observability

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewHandlerToRedactsURLErrorCredentials(t *testing.T) {
	urlErr := &url.Error{
		Op:  "Post",
		URL: "https://generativelanguage.googleapis.com/v1beta/models/gemini:generateContent?key=AIzaLogSecret99&alt=sse",
		Err: context.DeadlineExceeded,
	}
	wrappedErr := fmt.Errorf("upstream passthrough call: %w", urlErr)

	for _, format := range []string{"json", "text", "tint"} {
		t.Run(format, func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(newHandlerTo(&buf, Config{Level: slog.LevelDebug, Format: format}))
			logger.Error("upstream failed", "err", wrappedErr)

			output := buf.String()
			require.NotEmpty(t, output)
			assert.NotContains(t, output, "AIzaLogSecret99")
			assert.Contains(t, output, "key=%5BREDACTED%5D")
			assert.Contains(t, output, "alt=sse")
		})
	}
}

type uncomparableLogError struct {
	tags []string
}

func (e uncomparableLogError) Error() string {
	return "uncomparable-log-err"
}

func TestNewHandlerToDoesNotPanicOnUncomparableError(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(newHandlerTo(&buf, Config{Level: slog.LevelDebug, Format: "json"}))
	assert.NotPanics(t, func() {
		logger.Error("failed", "err", uncomparableLogError{tags: []string{"a"}})
	})
	assert.Contains(t, buf.String(), "uncomparable-log-err")
}
