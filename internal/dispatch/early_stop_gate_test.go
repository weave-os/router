package dispatch_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
)

const earlyStopStoppedStream = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\"}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

func TestEarlyStopGate_WithholdsAStopSplitAcrossWrites(t *testing.T) {
	rec := httptest.NewRecorder()
	g := dispatch.NewEarlyStopGate(rec, nil, slog.Default())
	g.Observe(true)
	for i := 0; i < len(earlyStopStoppedStream); i += 7 {
		end := min(i+7, len(earlyStopStoppedStream))
		_, err := g.Write([]byte(earlyStopStoppedStream[i:end]))
		require.NoError(t, err)
	}
	assert.True(t, g.EarlyStop())
	assert.True(t, g.Withheld())
	assert.Empty(t, rec.Body.String(), "nothing reaches the client while withheld")
	_, body := g.TakeWithheld()
	assert.Equal(t, earlyStopStoppedStream, string(body))
}

func TestEarlyStopGate_ReleasesAtFirstToolUse(t *testing.T) {
	rec := httptest.NewRecorder()
	g := dispatch.NewEarlyStopGate(rec, nil, slog.Default())
	g.Observe(true)
	_, _ = g.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\"}\n\n"))
	assert.Empty(t, rec.Body.String())
	_, _ = g.Write([]byte("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"t\",\"name\":\"Bash\"}}\n\n"))
	assert.False(t, g.Withheld())
	assert.Contains(t, rec.Body.String(), "message_start")
	assert.Contains(t, rec.Body.String(), "tool_use")
	assert.False(t, g.EarlyStop())
}

func TestEarlyStopGate_ReleasesAfterHoldMaxWithoutAnotherWrite(t *testing.T) {
	rec := newSyncRecorder()
	g := dispatch.NewEarlyStopGate(rec, nil, slog.Default())
	g.SetHoldMax(10 * time.Millisecond)
	g.Observe(true)
	_, _ = g.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\"}\n\n"))
	require.Eventually(t, func() bool { return !g.Withheld() }, time.Second, 5*time.Millisecond,
		"a silent upstream must not hold the client past holdMax")
	assert.Equal(t, "hold_timeout", g.ReleaseReason())
	assert.Contains(t, rec.body(), "message_start")
}

func TestEarlyStopGate_ReleasesAtHoldCap(t *testing.T) {
	rec := httptest.NewRecorder()
	g := dispatch.NewEarlyStopGate(rec, nil, slog.Default())
	g.Observe(true)
	_, err := g.Write([]byte(strings.Repeat("x", dispatch.EarlyStopHoldCap)))
	require.NoError(t, err)
	assert.False(t, g.Withheld(), "a response past the hold cap is served as is")
	assert.Equal(t, "hold_cap", g.ReleaseReason())
	assert.Len(t, rec.Body.String(), dispatch.EarlyStopHoldCap)
}

func TestEarlyStopGate_HoldMaxLeavesARedoInsideClaudeCodeIdleWindow(t *testing.T) {
	const claudeCodeStreamIdleDrop = 180 * time.Second
	assert.LessOrEqual(t, dispatch.EarlyStopHoldMax, claudeCodeStreamIdleDrop/3,
		"Claude Code drops a stream after 180s without bytes; a redo must still stream inside that window")
}

func TestEarlyStopGate_ShadowPassesThrough(t *testing.T) {
	rec := httptest.NewRecorder()
	g := dispatch.NewEarlyStopGate(rec, nil, slog.Default())
	g.Observe(false)
	_, _ = g.Write([]byte(earlyStopStoppedStream))
	assert.Equal(t, earlyStopStoppedStream, rec.Body.String())
	assert.True(t, g.EarlyStop())
	assert.False(t, g.Withheld())
}

func TestEarlyStopGate_DiscardStartsTheNextAttemptClean(t *testing.T) {
	rec := httptest.NewRecorder()
	g := dispatch.NewEarlyStopGate(rec, nil, slog.Default())
	g.Observe(true)
	_, _ = g.Write([]byte(earlyStopStoppedStream))
	g.ResetAttempt()
	assert.False(t, g.EarlyStop())
	assert.True(t, g.Withheld())
	_, body := g.TakeWithheld()
	assert.Empty(t, body)
}

// syncRecorder is an httptest recorder safe to read while the hold timer writes.
type syncRecorder struct {
	mu  sync.Mutex
	rec *httptest.ResponseRecorder
}

func newSyncRecorder() *syncRecorder { return &syncRecorder{rec: httptest.NewRecorder()} }

func (r *syncRecorder) Header() http.Header { return r.rec.Header() }

func (r *syncRecorder) WriteHeader(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rec.WriteHeader(status)
}

func (r *syncRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rec.Write(p)
}

func (r *syncRecorder) body() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rec.Body.String()
}

func TestEarlyStopGate_TimeoutUsesFrozenCommitHeaders(t *testing.T) {
	writer := &gatedHeaderRecorder{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), proceed: make(chan struct{})}
	g := dispatch.NewEarlyStopGate(writer, nil, slog.Default())
	g.SetHoldMax(time.Millisecond)
	g.Observe(true)
	headers := g.Header()
	headers.Set("Content-Type", "text/event-stream")
	headers["X-Synthetic"] = []string{"original"}
	_, err := g.Write([]byte(earlyStopStoppedStream))
	require.NoError(t, err)
	select {
	case <-writer.entered:
	case <-time.After(time.Second):
		close(writer.proceed)
		t.Fatal("timer did not start writing the held response")
	}
	// The request still owns the map returned by Header, but the timer must
	// commit only the earlier snapshot, including its own header value slices.
	headers["X-Synthetic"][0] = "late"
	headers.Set("X-Late", "not committed")
	close(writer.proceed)
	require.Eventually(t, func() bool { return !g.Withheld() }, time.Second, time.Millisecond)
	committed := writer.Result().Header
	require.Equal(t, "text/event-stream", committed.Get("Content-Type"))
	require.Equal(t, "original", committed.Get("X-Synthetic"))
	require.Empty(t, committed.Get("X-Late"))
}

func TestEarlyStopGate_ForwardsHeadersAddedAfterBufferedPrelude(t *testing.T) {
	writer := httptest.NewRecorder()
	prelude := dispatch.NewPreludeBuffer(writer)
	g := dispatch.NewEarlyStopGate(prelude, prelude, slog.Default())
	g.Header().Set("Content-Type", "text/event-stream")
	g.WriteHeader(http.StatusOK)
	_, err := g.Write([]byte(earlyStopStoppedStream))
	require.NoError(t, err)
	require.False(t, prelude.Committed())
	g.Header().Set("X-Upstream-Request-Id", "synthetic-request")
	prelude.Seal()
	_, err = g.Write([]byte(earlyStopStoppedStream))
	require.NoError(t, err)
	require.Equal(t, "synthetic-request", writer.Result().Header.Get("X-Upstream-Request-Id"))
}

type gatedHeaderRecorder struct {
	*httptest.ResponseRecorder
	entered, proceed chan struct{}
}

func (w *gatedHeaderRecorder) Write(p []byte) (int, error) {
	close(w.entered)
	<-w.proceed
	return w.ResponseRecorder.Write(p)
}
