package dispatch

import (
	"bytes"
	"errors"
	"io"
	"net/http"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate"
)

type NativeStreamProtocol uint8

const (
	NativeStreamAnthropic NativeStreamProtocol = iota
	NativeStreamOpenAIChat
)

const (
	anthropicMessageStartEvent = "message_start"
	anthropicMessageStopEvent  = "message_stop"
)

type StreamTerminalObserver struct {
	inner           http.ResponseWriter
	protocol        NativeStreamProtocol
	buf             bytes.Buffer
	framing         sse.Scanner
	state           ingress.StreamTerminalState
	tailDeliveryErr error
	openChoices     map[int64]struct{}
	finishedChoices map[int64]struct{}
}

func NewStreamTerminalObserver(inner http.ResponseWriter, protocol NativeStreamProtocol) *StreamTerminalObserver {
	return &StreamTerminalObserver{inner: inner, protocol: protocol}
}

func (o *StreamTerminalObserver) Header() http.Header { return o.inner.Header() }

func (o *StreamTerminalObserver) WriteHeader(status int) { o.inner.WriteHeader(status) }

func (o *StreamTerminalObserver) Write(p []byte) (int, error) {
	o.state.NoteWrite(p)
	o.buf.Write(p)
	for {
		event, n := o.framing.Next(o.buf.Bytes())
		if n == 0 {
			break
		}
		o.observeEvent(event)
		o.buf.Next(n)
	}
	if o.buf.Len() > streamCutCarryCap {
		o.buf.Reset()
		o.framing.Reset()
	}
	return o.inner.Write(p)
}

func (o *StreamTerminalObserver) Flush() {
	if f, ok := o.inner.(http.Flusher); ok {
		f.Flush()
	}
}

func (o *StreamTerminalObserver) ArmOutputProgress(mark func()) bool {
	arm, ok := o.inner.(providers.OutputProgressArmer)
	if !ok {
		return false
	}
	return arm.ArmOutputProgress(mark)
}

func (o *StreamTerminalObserver) ArmReasoningProgress(mark func()) bool {
	arm, ok := o.inner.(providers.ReasoningProgressArmer)
	if !ok {
		return false
	}
	return arm.ArmReasoningProgress(mark)
}

func (o *StreamTerminalObserver) Finalize() error {
	streamErr, deliveryErr := o.FinalizeWithDeliveryOutcome()
	if streamErr != nil {
		return streamErr
	}
	return deliveryErr
}

func (o *StreamTerminalObserver) FinalizeWithDeliveryOutcome() (streamErr, deliveryErr error) {
	if o.tailDeliveryErr != nil {
		return nil, o.tailDeliveryErr
	}
	ending := o.acceptTail()
	if o.protocol == NativeStreamOpenAIChat && len(o.finishedChoices) > 0 && len(o.openChoices) == 0 {
		o.state.MarkEnded()
	}
	if err := o.state.Err(); err != nil || ending == "" {
		return err, nil
	}
	written, err := o.inner.Write([]byte(ending))
	if err == nil && written != len(ending) {
		err = io.ErrShortWrite
	}
	if err == nil {
		o.Flush()
	}
	o.tailDeliveryErr = err
	return nil, err
}

func (o *StreamTerminalObserver) acceptTail() string {
	rest := o.buf.Bytes()
	if len(rest) == 0 {
		return ""
	}
	o.buf.Reset()
	o.framing.Reset()
	eventType, payload := sse.ParseJSONEvent(rest)
	if !ingress.CompleteTailPayload(payload) {
		o.state.NoteFrame(rest, eventType, payload)
		return ""
	}
	o.observeEvent(rest)
	switch {
	case bytes.HasSuffix(rest, []byte("\r\n")):
		return "\r\n"
	case bytes.HasSuffix(rest, []byte("\n")):
		return "\n"
	case bytes.HasSuffix(rest, []byte("\r")):
		return "\n\r\n"
	default:
		return "\n\n"
	}
}

func (o *StreamTerminalObserver) observeEvent(event []byte) {
	eventType, payload := sse.ParseJSONEvent(event)
	o.state.NoteFrame(event, eventType, payload)
	switch o.protocol {
	case NativeStreamAnthropic:
		kind := string(eventType)
		if kind == "" {
			kind = jsonpath.GetBytes(payload, "type").String()
		}
		switch kind {
		case anthropicMessageStartEvent:
			o.state.MarkStarted()
		case anthropicMessageStopEvent, ingress.StreamErrorEvent:
			if !jsonpath.ValidBytes(payload) {
				return
			}
			terminal := jsonpath.ParseBytes(payload)
			if terminal.IsObject() && terminal.Get("type").Str == kind {
				o.state.MarkEnded()
			}
		}
	case NativeStreamOpenAIChat:
		if len(payload) == 0 {
			return
		}
		if string(bytes.TrimSpace(payload)) == ingress.OpenAIChatDoneSentinel {
			o.state.MarkEnded()
			return
		}
		o.state.MarkStarted()
		if !jsonpath.ValidBytes(payload) {
			return
		}
		frame := jsonpath.ParseBytes(payload)
		if !frame.IsObject() {
			return
		}
		if isOpenAIChatTerminalError(frame.Get("error")) {
			o.state.MarkEnded()
			return
		}
		o.observeChatChoices(frame)
	}
}

func (o *StreamTerminalObserver) observeChatChoices(frame jsonpath.Result) {
	choices := frame.Get("choices")
	if !choices.IsArray() {
		return
	}
	malformed := false
	choices.ForEach(func(_, choice jsonpath.Result) bool {
		if !choice.IsObject() {
			malformed = true
			return false
		}
		return true
	})
	if malformed {
		return
	}
	choices.ForEach(func(_, choice jsonpath.Result) bool {
		index := choice.Get("index").Int()
		finishReason := choice.Get("finish_reason")
		if finishReason.Type == jsonpath.String && finishReason.Str != "" {
			if o.finishedChoices == nil {
				o.finishedChoices = make(map[int64]struct{})
			}
			o.finishedChoices[index] = struct{}{}
			delete(o.openChoices, index)
			return true
		}
		if _, finished := o.finishedChoices[index]; !finished {
			if o.openChoices == nil {
				o.openChoices = make(map[int64]struct{})
			}
			o.openChoices[index] = struct{}{}
		}
		return true
	})
}

func isOpenAIChatTerminalError(upstreamErr jsonpath.Result) bool {
	return upstreamErr.Exists() && (upstreamErr.IsObject() || (upstreamErr.Type == jsonpath.String && upstreamErr.Str != ""))
}

func IsStreamTerminalMissing(err error) bool {
	return errors.Is(err, translate.ErrStreamIncomplete) || errors.Is(err, translate.ErrStreamEmpty)
}

var (
	_ http.ResponseWriter              = (*StreamTerminalObserver)(nil)
	_ http.Flusher                     = (*StreamTerminalObserver)(nil)
	_ providers.OutputProgressArmer    = (*StreamTerminalObserver)(nil)
	_ providers.ReasoningProgressArmer = (*StreamTerminalObserver)(nil)
)
