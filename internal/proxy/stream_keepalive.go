package proxy

import (
	"net/http"
	"time"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate"
)

func openAIStreamSink(w http.ResponseWriter, interval time.Duration) (http.ResponseWriter, func()) {
	if interval <= 0 {
		return w, func() {}
	}
	keepalive := sse.NewKeepaliveWriter(w, ingress.OpenAIKeepaliveFrame, interval)
	return keepalive, keepalive.Close
}

func openAIClientLegSink(w http.ResponseWriter, interval time.Duration) (http.ResponseWriter, func()) {
	responses, ok := w.(*translate.ResponsesWriter)
	if !ok {
		return openAIStreamSink(w, interval)
	}
	closeKeepalive := func() {}
	responses.WrapInner(func(inner http.ResponseWriter) http.ResponseWriter {
		inner, closeKeepalive = openAIStreamSink(inner, interval)
		return inner
	})
	return w, closeKeepalive
}
