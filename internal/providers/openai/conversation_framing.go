package openai

import (
	"bytes"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/sse"

	"weave-os/router/internal/jsonpath"
)

const maxSummaryNesting = 10000
const responseFrameLimit = 1 << 20

type responseFrames struct {
	stored, started, raw, completed bool
	pending                         []byte
	scanner                         sse.Scanner
	failure                         *providers.UpstreamErrorResponse
	overflow                        *frameSummary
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
		f.event(event)
		f.pending = f.pending[n:]
	}
	if len(f.pending) > responseFrameLimit {
		split := len(f.pending) - 3
		if f.stored {
			if f.overflow == nil {
				f.overflow = &frameSummary{}
			}
			f.overflow.scan(f.pending[:split])
		}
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
		f.overflow = &frameSummary{}
		f.overflow.scan(f.pending)
		f.pending = nil
	}
	f.overflow.scan(chunk)
}

func (f *responseFrames) event(event []byte) {
	if f.overflow != nil {
		f.overflow.scan(event)
		event = f.overflow.data
		defer func() { f.overflow = nil }()
	}
	_, payload := sse.ParseJSONEvent(event)
	kind := jsonpath.GetBytes(payload, "type").Str
	if f.stored && (kind == "response.completed" || kind == "response.incomplete") {
		f.completed = jsonpath.ValidBytes(payload)
	}
	if kind == "response.failed" || kind == "error" {
		f.fail(payload)
	}
}

func (f *responseFrames) fail(payload []byte) {
	f.failure = &providers.UpstreamErrorResponse{Status: responsesFailureStatus(payload), Body: bytes.Clone(payload)}
	if f.overflow != nil {
		f.failure.BodyCapped = true
		f.failure.BodyBytes = f.overflow.total
	}
}

func (f *responseFrames) finish() {
	if f.failure != nil {
		return
	}
	if f.stored && !f.raw {
		if !f.completed {
			f.event(f.pending)
		}
		return
	}
	if f.overflow != nil {
		f.pending = f.overflow.data
	}
	tail := bytes.TrimSpace(f.pending)
	if len(tail) > 0 && tail[0] == '{' && jsonpath.GetBytes(tail, "status").Str == "failed" {
		f.fail(tail)
	}
}

func (f *responseFrames) incomplete() bool {
	if f.failure != nil {
		return !jsonpath.ValidBytes(f.failure.Body)
	}
	if f.raw {
		return !jsonpath.ValidBytes(f.pending)
	}
	return !f.completed
}

type frameSummary struct {
	data                            []byte
	total                           int64
	start, objectDepth              int
	closers                         []byte
	quoted, escaped, skipping, full bool
}

func (s *frameSummary) scan(chunk []byte) {
	s.total += int64(len(chunk))
	for _, b := range chunk {
		if s.full {
			return
		}
		switch {
		case len(s.closers) > 0:
			s.containerByte(b)
		case s.quoted:
			s.stringByte(b)
		case b == '{':
			if s.keepObject() {
				s.objectDepth++
			} else {
				s.closers = append(s.closers, '}')
			}
			s.data = append(s.data, b)
		case b == '}':
			s.objectDepth--
			s.data = append(s.data, b)
		case b == '[':
			s.closers = append(s.closers, ']')
			s.data = append(s.data, b)
		case b == '"':
			s.quoted = true
			s.start = len(s.data)
			s.data = append(s.data, b)
		case (b == ' ' || b == '\t') && len(s.data) > 0 && s.data[len(s.data)-1] == ' ':
			continue
		default:
			s.data = append(s.data, b)
		}
		if len(s.data) > responseFrameLimit {
			s.full = true
			s.data = nil
			return
		}
	}
}

func (s *frameSummary) keepObject() bool {
	if s.objectDepth == 0 {
		return true
	}
	key := jsonpath.ParseBytes(s.data[s.start:]).Str
	return key == "error" || key == "response"
}

func (s *frameSummary) containerByte(b byte) {
	switch {
	case s.escaped:
		s.escaped = false
	case s.quoted && b == '\\':
		s.escaped = true
	case b == '"':
		s.quoted = !s.quoted
	case s.quoted:
		return
	case b == '[' || b == '{':
		if len(s.closers) >= maxSummaryNesting {
			s.full, s.data = true, nil
			return
		}
		closer := byte(']')
		if b == '{' {
			closer = '}'
		}
		s.closers = append(s.closers, closer)
	case b == ']' || b == '}':
		last := len(s.closers) - 1
		if s.closers[last] != b {
			s.full, s.data = true, nil
			return
		}
		s.closers = s.closers[:last]
		if last == 0 {
			s.data = append(s.data, b)
		}
	}
}

func (s *frameSummary) stringByte(b byte) {
	switch {
	case s.escaped:
		s.escaped = false
	case b == '\\':
		s.escaped = true
	case b == '"':
		s.quoted = false
		s.skipping = false
	}
	if s.skipping {
		return
	}
	if s.quoted && len(s.data)-s.start >= 4096 {
		s.data = append(s.data[:s.start+1], "[truncated]"...)
		s.skipping = true
		return
	}
	s.data = append(s.data, b)
}
