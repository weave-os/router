package openai

import (
	"bytes"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/sse"

	"github.com/tidwall/gjson"
)

const responseFrameLimit = 1 << 20

type responseFrames struct {
	stored, started, raw, completed bool
	pending                         []byte
	scanner                         sse.Scanner
	failure                         *providers.UpstreamErrorResponse
	overflow                        *jsonBoundary
}

func (f *responseFrames) push(chunk []byte) {
	if f.failure != nil {
		return
	}
	if f.stored && !f.started {
		chunk = bytes.TrimLeft(chunk, " \t\r\n")
		if len(chunk) == 0 {
			return
		}
		f.started, f.raw = true, chunk[0] == '{'
	}
	if f.raw {
		f.pushJSON(chunk)
		return
	}
	f.pending = append(f.pending, chunk...)
	for {
		event, n := f.scanner.Next(f.pending)
		if n == 0 {
			break
		}
		f.event(event, true)
		f.pending = f.pending[n:]
	}
	if len(f.pending) > responseFrameLimit {
		split := len(f.pending) - 3
		f.event(f.pending[:split], false)
		f.pending = bytes.Clone(f.pending[split:])
		f.scanner.Reset()
	}
}

func (f *responseFrames) pushJSON(chunk []byte) {
	if f.overflow == nil && len(f.pending)+len(chunk) <= responseFrameLimit {
		f.pending = append(f.pending, chunk...)
		return
	}
	if f.overflow == nil {
		f.overflow = &jsonBoundary{}
		f.overflow.scan(f.pending)
		f.pending = nil
	}
	f.overflow.scan(chunk)
}

func (f *responseFrames) event(event []byte, complete bool) {
	if f.overflow != nil {
		f.overflow.scan(event)
		if complete {
			f.completed = f.overflow.closed()
			f.overflow = nil
		}
		return
	}
	_, payload := sse.ParseJSONEvent(event)
	kind := gjson.GetBytes(payload, "type").Str
	if f.stored && (kind == "response.completed" || kind == "response.incomplete") {
		if complete {
			f.completed = gjson.ValidBytes(payload)
		} else {
			f.overflow = &jsonBoundary{}
			f.overflow.scan(payload)
		}
	}
	if complete && (kind == "response.failed" || kind == "error") {
		f.fail(payload)
	}
}

func (f *responseFrames) fail(payload []byte) {
	f.failure = &providers.UpstreamErrorResponse{Status: responsesFailureStatus(payload), Body: bytes.Clone(payload)}
}

func (f *responseFrames) finish() {
	if f.failure != nil {
		return
	}
	tail := bytes.TrimSpace(f.pending)
	if len(tail) > 0 && tail[0] == '{' && gjson.GetBytes(tail, "status").Str == "failed" {
		f.fail(tail)
	} else if f.stored && !f.raw && !f.completed {
		f.event(tail, true)
	}
}

func (f *responseFrames) incomplete() bool {
	switch {
	case f.failure != nil:
		return !gjson.ValidBytes(f.failure.Body)
	case f.completed:
		return false
	case f.overflow != nil:
		return !f.overflow.closed()
	case f.raw:
		return !gjson.ValidBytes(f.pending)
	default:
		return true
	}
}

type jsonBoundary struct {
	depth           int
	quoted, escaped bool
}

func (f *jsonBoundary) closed() bool { return f.depth == 0 && !f.quoted }

func (f *jsonBoundary) scan(chunk []byte) {
	for _, b := range chunk {
		switch {
		case f.escaped:
			f.escaped = false
		case f.quoted && b == '\\':
			f.escaped = true
		case b == '"':
			f.quoted = !f.quoted
		case !f.quoted && (b == '{' || b == '['):
			f.depth++
		case !f.quoted && (b == '}' || b == ']'):
			f.depth--
		}
	}
}
