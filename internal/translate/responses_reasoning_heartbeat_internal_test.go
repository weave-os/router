package translate

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func heartbeatChunk(delta, finish string) string {
	return "data: " + `{"id":"c","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":` + delta + `,"finish_reason":` + finish + `}]}` + "\n\n"
}

type heartbeatFixture struct {
	t         *testing.T
	rec       *httptest.ResponseRecorder
	w         *ResponsesWriter
	now       time.Time
	committed bool
}

func newHeartbeatFixture(t *testing.T, interval time.Duration) *heartbeatFixture {
	t.Helper()
	f := &heartbeatFixture{t: t, rec: httptest.NewRecorder(), now: time.Unix(1_700_000_000, 0), committed: true}
	f.w = NewResponsesWriter(f.rec, "m")
	f.w.SetReasoningHeartbeat(interval, func() bool { return f.committed })
	f.w.heartbeat.now = func() time.Time { return f.now }
	f.w.Header().Set("Content-Type", "text/event-stream")
	f.w.WriteHeader(http.StatusOK)
	return f
}

func (f *heartbeatFixture) write(s string) {
	_, err := f.w.Write([]byte(s))
	require.NoError(f.t, err)
}

func (f *heartbeatFixture) inProgress() int {
	return strings.Count(f.rec.Body.String(), "event: response.in_progress\n")
}

func TestResponsesWriter_HeldReasoningEmitsInProgressAfterSilentInterval(t *testing.T) {
	f := newHeartbeatFixture(t, 15*time.Second)
	f.write(heartbeatChunk(`{"role":"assistant","content":""}`, "null"))
	require.Contains(t, f.rec.Body.String(), "event: response.created\n")

	f.write(heartbeatChunk(`{"reasoning_content":"a"}`, "null"))
	require.Zero(t, f.inProgress(), "reasoning inside the interval stays silent")

	f.now = f.now.Add(16 * time.Second)
	f.write(": OPENROUTER PROCESSING\n\n")
	f.write(heartbeatChunk(`{"role":"assistant"}`, "null"))
	require.Zero(t, f.inProgress(), "upstream keepalives and empty deltas are not reasoning progress")

	f.write(heartbeatChunk(`{"reasoning_content":"b"}`, "null"))
	require.Equal(t, 1, f.inProgress(), "reasoning after a silent interval emits one heartbeat")
	require.Contains(t, f.rec.Body.String(), `"response":{"created_at":`)
	require.Contains(t, f.rec.Body.String(), `"status":"in_progress"},"sequence_number":1,"type":"response.in_progress"}`)
	f.write(heartbeatChunk(`{"reasoning_content":"c"}`, "null"))
	require.Equal(t, 1, f.inProgress(), "the heartbeat restarts the interval")

	f.now = f.now.Add(16 * time.Second)
	f.write(heartbeatChunk(`{"reasoning":"d"}`, "null"))
	require.Equal(t, 2, f.inProgress())

	f.now = f.now.Add(16 * time.Second)
	f.write(heartbeatChunk(`{"reasoning_content":"e","content":"hi"}`, "null"))
	require.Equal(t, 2, f.inProgress(), "reasoning flushed with output needs no heartbeat")
	f.write(heartbeatChunk(`{}`, `"stop"`))
	f.write("data: [DONE]\n\n")
	f.now = f.now.Add(16 * time.Second)
	f.write(heartbeatChunk(`{"reasoning_content":"late"}`, "null"))
	require.NoError(t, f.w.Finalize())

	body := f.rec.Body.String()
	require.Equal(t, 2, f.inProgress(), "no heartbeat after completion")
	require.Contains(t, body, `"summary":[{"text":"abcde","type":"summary_text"}]`, "held reasoning is still emitted intact")
	require.Contains(t, body, "event: response.completed\n")
	require.Less(t, strings.LastIndex(body, "event: response.in_progress\n"), strings.Index(body, "event: response.output_item.added\n"))
}

func TestResponsesWriter_ReasoningHeartbeatNeverCommitsTheStream(t *testing.T) {
	f := newHeartbeatFixture(t, 15*time.Second)
	f.committed = false
	f.write(heartbeatChunk(`{"role":"assistant","content":""}`, "null"))
	f.now = f.now.Add(time.Hour)
	f.write(heartbeatChunk(`{"reasoning_content":"a"}`, "null"))
	require.Zero(t, f.inProgress(), "an uncommitted stream must stay replaceable by a rescue attempt")

	f.committed = true
	f.write(heartbeatChunk(`{"reasoning_content":"b"}`, "null"))
	require.Equal(t, 1, f.inProgress())
}

func TestResponsesWriter_ReasoningHeartbeatOffAtZeroInterval(t *testing.T) {
	f := newHeartbeatFixture(t, 0)
	f.write(heartbeatChunk(`{"role":"assistant","content":""}`, "null"))
	f.now = f.now.Add(time.Hour)
	f.write(heartbeatChunk(`{"reasoning_content":"a"}`, "null"))
	require.Zero(t, f.inProgress())
	require.True(t, f.w.heartbeat.lastEventAt.IsZero(), "a disabled heartbeat does not read the clock")
}

func TestResponsesWriter_ReasoningHeartbeatUnsetByDefault(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewResponsesWriter(rec, "m")
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(heartbeatChunk(`{"role":"assistant","content":""}`, "null")))
	require.NoError(t, err)
	_, err = w.Write([]byte(heartbeatChunk(`{"reasoning_content":"a"}`, "null")))
	require.NoError(t, err)
	require.NotContains(t, rec.Body.String(), "response.in_progress")
}
