package dispatch

import (
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEarlyStopGate_StaleTimeoutDoesNotReleaseNextAttempt(t *testing.T) {
	rec := httptest.NewRecorder()
	g := NewEarlyStopGate(rec, slog.Default())
	g.holdMax = 5 * time.Millisecond
	g.Observe(true)

	if _, err := g.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\"}\n\n")); err != nil {
		t.Fatalf("attempt 1 write: %v", err)
	}

	// Hold g.mu past holdMax so attempt 1's timeout callback fires and blocks on g.mu,
	// then reset for attempt 2 before releasing g.mu.
	g.mu.Lock()
	time.Sleep(25 * time.Millisecond)
	g.holdMax = time.Hour
	g.resetAttemptLocked()
	g.mu.Unlock()

	// Allow the parked stale callback from attempt 1 to run.
	time.Sleep(15 * time.Millisecond)

	if !g.Withheld() {
		t.Fatalf("stale timeout released attempt 2 (reason=%q)", g.ReleaseReason())
	}
	if got := g.ReleaseReason(); got != "" {
		t.Fatalf("ReleaseReason() = %q, want empty", got)
	}

	if _, err := g.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\"}\n\n")); err != nil {
		t.Fatalf("attempt 2 write: %v", err)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("expected attempt 2 bytes to remain withheld, got %q", rec.Body.String())
	}
	g.ResetAttempt()
}
