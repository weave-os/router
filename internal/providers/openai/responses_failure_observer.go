package openai

import (
	"bytes"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/sse"
)

type responsesFailureObserver struct {
	framing  sse.Scanner
	frames   []byte
	terminal error
}

func (o *responsesFailureObserver) observeChunk(chunk []byte) {
	if o.terminal != nil {
		return
	}
	o.frames = append(o.frames, chunk...)
	for {
		event, eventByteCount := o.framing.Next(o.frames)
		if eventByteCount == 0 {
			break
		}
		o.frames = o.frames[eventByteCount:]
		_, payload := sse.ParseJSONEvent(event)
		if eventType := jsonpath.GetBytes(payload, "type").String(); eventType == "response.failed" || eventType == "error" {
			o.terminal = &providers.UpstreamErrorResponse{Status: responsesFailureStatus(payload), Body: bytes.Clone(payload)}
		}
	}
	if len(o.frames) > 1024*1024 {
		o.frames = nil
		o.framing.Reset()
	}
}

func (o *responsesFailureObserver) apply(streamErr error) error {
	trailing := bytes.TrimSpace(o.frames)
	if o.terminal == nil && len(trailing) > 0 && trailing[0] == '{' && jsonpath.GetBytes(trailing, "status").String() == "failed" {
		o.terminal = &providers.UpstreamErrorResponse{Status: responsesFailureStatus(trailing), Body: append([]byte(nil), trailing...)}
	}
	if streamErr == nil && o.terminal != nil {
		return o.terminal
	}
	return streamErr
}
