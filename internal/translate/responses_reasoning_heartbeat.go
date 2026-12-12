package translate

import "time"

type reasoningHeartbeat struct {
	interval        time.Duration
	streamCommitted func() bool
	now             func() time.Time
	lastEventAt     time.Time
}

func (t *ResponsesWriter) SetReasoningHeartbeat(interval time.Duration, streamCommitted func() bool) {
	t.heartbeat.interval, t.heartbeat.streamCommitted, t.heartbeat.now = interval, streamCommitted, time.Now
}

func (t *ResponsesWriter) translateChunkWithHeartbeat(raw []byte) error {
	held := t.pendingReasoning.Len()
	if err := t.translateChunk(raw); err != nil {
		return err
	}
	if t.pendingReasoning.Len() > held && t.reasoningHeartbeatDue() {
		return t.emitInProgress()
	}
	return nil
}

func (t *ResponsesWriter) reasoningHeartbeatDue() bool {
	h := &t.heartbeat
	return h.interval > 0 && !t.completedEmitted && h.now().Sub(h.lastEventAt) >= h.interval && h.streamCommitted()
}

func (t *ResponsesWriter) emitInProgress() error {
	return t.writeEvent("response.in_progress", map[string]any{
		"response": t.responseEnvelope("in_progress"),
	})
}

func (t *ResponsesWriter) flushEventToClient() {
	if t.flusher != nil {
		t.flusher.Flush()
	}
	if t.heartbeat.interval > 0 {
		t.heartbeat.lastEventAt = t.heartbeat.now()
	}
}
