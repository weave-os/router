package proxy

import (
	"net/http"
	"time"

	"weave-os/router/internal/sse"
)

var openAIKeepaliveFrame = []byte(": keepalive\n\n")

func openAIStreamSink(w http.ResponseWriter, interval time.Duration) (http.ResponseWriter, func()) {
	if interval <= 0 {
		return w, func() {}
	}
	keepalive := sse.NewKeepaliveWriter(w, openAIKeepaliveFrame, interval)
	return keepalive, keepalive.Close
}
