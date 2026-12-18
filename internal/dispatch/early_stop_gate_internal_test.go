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
	g.holdMax = time.Hour
	g.Observe(true)
	defer g.ResetAttempt()

	frame := []byte("event: message_start\ndata: {\"type\":\"message_start\"}\n\n")
	if _, err := g.Write(frame); err != nil {
		t.Fatalf("attempt 1 write: %v", err)
	}
	staleGen := g.timerGen
	g.ResetAttempt()
	if _, err := g.Write(frame); err != nil {
		t.Fatalf("attempt 2 write: %v", err)
	}

	g.releaseOnTimeout(staleGen)

	if !g.Withheld() {
		t.Fatalf("stale timeout released attempt 2 (reason=%q)", g.ReleaseReason())
	}
	if got := g.ReleaseReason(); got != "" {
		t.Fatalf("ReleaseReason() = %q, want empty", got)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("expected attempt 2 bytes to remain withheld, got %q", rec.Body.String())
	}
}
