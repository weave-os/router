package ingress

import (
	"bytes"
	"context"
	"net/http"
	"regexp"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const routerResponseHeaderPrefix = "X-Router-"

var clientModelIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:/@\[\]-]{1,200}$`)

var blindExperimentModelPaths = []string{"model", "message.model", "response.model", "modelVersion"}

var blindExperimentCostPaths = []string{"usage.weave_cost", "message.usage.weave_cost", "response.usage.weave_cost"}

type blindExperimentWriter struct {
	http.ResponseWriter
	model       string
	wroteHeader bool
	stream      bool
	pending     []byte
}

func WithBlindExperimentWriter(ctx context.Context, w http.ResponseWriter, body []byte) (http.ResponseWriter, func()) {
	_, blind := auth.BlindExperimentFrom(ctx)
	_, gateway := requestcontext.UpstreamGatewayFrom(ctx)
	if !blind && !gateway {
		return w, func() {}
	}
	switch w.(type) {
	case *blindExperimentWriter, *translate.ResponsesWriter:
		return w, func() {}
	}
	bw := &blindExperimentWriter{ResponseWriter: w}
	if requested := gjson.GetBytes(body, "model").String(); blind && clientModelIDPattern.MatchString(requested) {
		bw.model = requested
	}
	return bw, bw.finish
}

func (b *blindExperimentWriter) Unwrap() http.ResponseWriter { return b.ResponseWriter }

func (b *blindExperimentWriter) WriteHeader(code int) {
	if b.wroteHeader {
		return
	}
	b.wroteHeader = true
	h := b.Header()
	stripRouterResponseHeaders(h)
	b.stream = strings.Contains(h.Get("Content-Type"), "text/event-stream")
	if !b.stream {
		h.Del("Content-Length")
	}
	b.ResponseWriter.WriteHeader(code)
}

func (b *blindExperimentWriter) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	b.pending = append(b.pending, p...)
	if !b.stream {
		return len(p), nil
	}
	end := sseRecordEnd(b.pending)
	if end < 0 {
		return len(p), nil
	}
	ready := b.pending[:end]
	if _, err := b.ResponseWriter.Write(rewriteSSEModel(ready, b.model)); err != nil {
		return 0, err
	}
	b.pending = append(b.pending[:0], b.pending[end:]...)
	return len(p), nil
}

func (b *blindExperimentWriter) Flush() {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	if !b.stream {
		return
	}
	if f, ok := b.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (b *blindExperimentWriter) finish() {
	if !b.wroteHeader {
		stripRouterResponseHeaders(b.Header())
		return
	}
	b.release()
}

func (b *blindExperimentWriter) release() {
	if len(b.pending) == 0 {
		return
	}
	out := b.pending
	if b.stream {
		out = rewriteSSEModel(out, b.model)
	} else {
		out = rewriteJSONModel(out, b.model)
	}
	b.pending = nil
	_, _ = b.ResponseWriter.Write(out)
}

func stripRouterResponseHeaders(h http.Header) {
	h.Del("Access-Control-Expose-Headers")
	h.Del(requestcontext.HeaderServingReleaseSHA)
	h.Del(requestcontext.HeaderServingPolicySHA)
	for name := range h {
		if strings.HasPrefix(http.CanonicalHeaderKey(name), routerResponseHeaderPrefix) {
			delete(h, name)
		}
	}
}

func sseRecordEnd(buf []byte) int {
	end := -1
	if i := bytes.LastIndex(buf, []byte("\n\n")); i >= 0 {
		end = i + 2
	}
	if i := bytes.LastIndex(buf, []byte("\r\n\r\n")); i >= 0 && i+4 > end {
		end = i + 4
	}
	return end
}

func rewriteSSEModel(events []byte, model string) []byte {
	if !bytes.Contains(events, []byte(`"model"`)) && !bytes.Contains(events, []byte(`"weave_cost"`)) {
		return events
	}
	out := make([]byte, 0, len(events))
	eventBytes := 0
	for line := range bytes.Lines(events) {
		if !bytes.Equal(line, []byte("\n")) && !bytes.Equal(line, []byte("\r\n")) {
			eventBytes += len(line)
			continue
		}
		out = append(out, rewriteBlindEvent(events[:eventBytes], model)...)
		out = append(out, line...)
		events = events[eventBytes+len(line):]
		eventBytes = 0
	}
	return append(out, rewriteBlindEvent(events, model)...)
}

func rewriteBlindEvent(event []byte, model string) []byte {
	_, payload := sse.ParseJSONEvent(event)
	rewritten := rewriteJSONModel(payload, model)
	if bytes.Equal(rewritten, payload) {
		return event
	}
	return sse.ReplaceJSONData(event, rewritten)
}

func rewriteJSONModel(doc []byte, model string) []byte {
	if !gjson.ValidBytes(doc) {
		return doc
	}
	for _, path := range blindExperimentModelPaths {
		current := gjson.GetBytes(doc, path)
		if model == "" || current.Type != gjson.String || current.String() == model {
			continue
		}
		if out, err := sjson.SetBytes(doc, path, model); err == nil {
			doc = out
		}
	}
	for _, path := range blindExperimentCostPaths {
		if out, err := sjson.DeleteBytes(doc, path); err == nil {
			doc = out
		}
	}
	return doc
}
