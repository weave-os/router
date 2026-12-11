package proxy

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func TestFinalizeChatAttemptStream_FlushesTailBeforeSeedFinalizeAndOnError(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	decision := router.Decision{Model: "bytedance-seed/seed-2.0", Provider: "openrouter"}

	t.Run("flushes undelimited tail into SeedToolCallChatWriter before Seed Finalize", func(t *testing.T) {
		rec := httptest.NewRecorder()
		seed := translate.NewSeedToolCallChatWriter(rec, map[string]string{"Read": "Read"})
		terminal := dispatch.NewStreamTerminalObserver(seed, dispatch.NativeStreamOpenAIChat)

		terminal.Header().Set("Content-Type", "text/event-stream")
		terminal.WriteHeader(http.StatusOK)
		undelimited := `data: {"id":"s1","choices":[{"index":0,"delta":{"content":"plain answer"},"finish_reason":"stop"}]}`
		_, err := terminal.Write([]byte(undelimited))
		require.NoError(t, err)

		err = finalizeChatAttemptStream(nil, terminal, seed, logger, decision)
		require.NoError(t, err)
		assert.Contains(t, rec.Body.String(), "plain answer")
	})

	t.Run("flushes undelimited tail even when proxy returns an error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		terminal := dispatch.NewStreamTerminalObserver(rec, dispatch.NativeStreamOpenAIChat)

		terminal.Header().Set("Content-Type", "text/event-stream")
		terminal.WriteHeader(http.StatusOK)
		partial := `data: {"id":"s2","choices":[{"index":0,"delta":{"content":"before cut"}}]}`
		_, err := terminal.Write([]byte(partial))
		require.NoError(t, err)

		readErr := errors.New("upstream connection reset")
		err = finalizeChatAttemptStream(readErr, terminal, nil, logger, decision)
		require.ErrorIs(t, err, readErr)
		assert.Equal(t, partial, rec.Body.String())
	})

	t.Run("flushes undelimited tail through SeedToolCallChatWriter Finalize on non-status upstream error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		seed := translate.NewSeedToolCallChatWriter(rec, map[string]string{"Read": "Read"})
		terminal := dispatch.NewStreamTerminalObserver(seed, dispatch.NativeStreamOpenAIChat)

		terminal.Header().Set("Content-Type", "text/event-stream")
		terminal.WriteHeader(http.StatusOK)
		partial := `data: {"id":"s3","choices":[{"index":0,"delta":{"content":"before reset"}}]}`
		_, err := terminal.Write([]byte(partial))
		require.NoError(t, err)

		readErr := errors.New("upstream connection reset")
		err = finalizeChatAttemptStream(readErr, terminal, seed, logger, decision)
		require.ErrorIs(t, err, readErr)
		assert.Contains(t, rec.Body.String(), "before reset")
	})
}
