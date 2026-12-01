package proxy

import (
	"net/http"
	"time"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/sse"
)

func openAIStreamSink(w http.ResponseWriter, interval time.Duration) (http.ResponseWriter, func()) {
	if interval <= 0 {
		return w, func() {}
	}
	keepalive := sse.NewKeepaliveWriter(w, ingress.OpenAIKeepaliveFrame, interval)
	return keepalive, keepalive.Close
}
