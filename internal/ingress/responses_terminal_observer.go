package ingress

import (
	"bytes"
	"io"
	"net/http"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate"
)

const (
	responsesCompletedEvent  = "response.completed"
	responsesIncompleteEvent = "response.incomplete"
	responsesFailedEvent     = "response.failed"
)

type ResponsesTerminalObserver struct {
	inner         http.ResponseWriter
	buf           bytes.Buffer
	framing       sse.Scanner
	signals       translate.ResponsesTerminalSignals
	observed      bool
	incompleteErr error
	state         StreamTerminalState
}

func NewResponsesTerminalObserver(inner http.ResponseWriter) *ResponsesTerminalObserver {
	return &ResponsesTerminalObserver{inner: inner}
}

func (o *ResponsesTerminalObserver) Header() http.Header { return o.inner.Header() }

func (o *ResponsesTerminalObserver) WriteHeader(status int) {
	sse.PrepareJSONResponse(o.inner)
	o.inner.WriteHeader(status)
}

func (o *ResponsesTerminalObserver) Write(p []byte) (int, error) {
	o.state.NoteWrite(p)
	o.scan(p)
	return sse.WriteJSONChunk(o.inner, p)
}

func (o *ResponsesTerminalObserver) Flush() {
	if f, ok := o.inner.(http.Flusher); ok {
		f.Flush()
	}
}

func (o *ResponsesTerminalObserver) ArmOutputProgress(mark func()) (armed bool) {
	arm, ok := o.inner.(interface{ ArmOutputProgress(func()) bool })
	if !ok {
		return false
	}
	return arm.ArmOutputProgress(mark)
}

func (o *ResponsesTerminalObserver) scan(p []byte) {
	o.buf.Write(p)
	for {
		event, n := o.framing.Next(o.buf.Bytes())
		if n == 0 {
			return
		}
		o.observeEvent(event)
		o.buf.Next(n)
	}
}

func (o *ResponsesTerminalObserver) Finalize() {
	if o.buf.Len() == 0 {
		return
	}
	rest := o.buf.Bytes()
	o.buf.Reset()
	o.framing.Reset()
	o.observeEvent(rest)
}

func (o *ResponsesTerminalObserver) FinalizeStream() error {
	rest := o.buf.Bytes()
	o.buf.Reset()
	o.framing.Reset()
	if len(rest) != 0 && o.observeEvent(rest) {
		boundary := "\n\n"
		switch {
		case bytes.HasSuffix(rest, []byte("\r\n")):
			boundary = "\r\n"
		case bytes.HasSuffix(rest, []byte("\n")):
			boundary = "\n"
		case bytes.HasSuffix(rest, []byte("\r")):
			boundary = "\n\r\n"
		}
		n, err := o.inner.Write([]byte(boundary))
		if err != nil {
			return err
		}
		if n != len(boundary) {
			return io.ErrShortWrite
		}
		o.Flush()
	}
	return o.incompleteErr
}

func (o *ResponsesTerminalObserver) observeEvent(event []byte) bool {
	eventType, payload := sse.ParseJSONEvent(event)
	framed := len(payload) > 0
	o.state.NoteFrame(event, eventType, payload)
	if len(payload) == 0 {
		payload = event
	}
	if !CompleteTailPayload(payload) {
		return false
	}
	kind := jsonpath.GetBytes(payload, "type").String()
	if kind == "" {
		kind = string(eventType)
	}
	switch kind {
	case "":
	case responsesCompletedEvent, responsesIncompleteEvent, responsesFailedEvent, StreamErrorEvent:
		o.state.MarkStarted()
		o.state.MarkEnded()
	default:
		o.state.MarkStarted()
	}
	isIncomplete := kind == responsesIncompleteEvent && framed && jsonpath.GetBytes(payload, "response.status").Str == "incomplete"
	if isIncomplete && o.incompleteErr == nil {
		o.incompleteErr = translate.NativeResponsesIncompleteError(payload)
	}
	if signals, ok := translate.ResponsesTerminal(payload); ok {
		o.signals = signals
		o.observed = true
	}
	return isIncomplete
}

func (o *ResponsesTerminalObserver) Observed() bool { return o.observed }

func (o *ResponsesTerminalObserver) Signals() translate.ResponsesTerminalSignals { return o.signals }

func (o *ResponsesTerminalObserver) Err() error { return o.state.Err() }

var (
	_ http.ResponseWriter = (*ResponsesTerminalObserver)(nil)
	_ http.Flusher        = (*ResponsesTerminalObserver)(nil)
)
