package sse

import "bytes"

func SplitNext(buf []byte) (event []byte, n int) {
	return splitFrom(buf, 0)
}

func splitFrom(buf []byte, start int) (event []byte, n int) {
	for i := start; i < len(buf); i++ {
		offset := bytes.IndexByte(buf[i:], '\n')
		if offset < 0 {
			return nil, 0
		}
		i += offset
		if i+1 < len(buf) && buf[i+1] == '\n' {
			return buf[:i], i + 2
		}
		if i > 0 && buf[i-1] == '\r' && i+2 < len(buf) && buf[i+1] == '\r' && buf[i+2] == '\n' {
			return buf[:i-1], i + 3
		}
	}
	return nil, 0
}

func ParseJSONEvent(event []byte) (eventType, data []byte) {
	eventType, data = ParseEventWithMultilineData(event)
	return eventType, bytes.TrimSpace(data)
}

func ParseEventWithMultilineData(event []byte) (eventType, data []byte) {
	for line := range bytes.Lines(event) {
		line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
		if value, ok := bytes.CutPrefix(line, []byte("event:")); ok {
			eventType = bytes.TrimSpace(value)
			continue
		}
		value, ok := dataValue(line)
		if !ok {
			continue
		}
		if data == nil {
			data = value[:len(value):len(value)]
			continue
		}
		if cap(data) == len(data) {
			joined := make([]byte, len(data), len(event))
			copy(joined, data)
			data = joined
		}
		data = append(data, '\n')
		data = append(data, value...)
	}
	return eventType, data
}

func dataValue(line []byte) ([]byte, bool) {
	if bytes.Equal(line, []byte("data")) {
		return line[:0], true
	}
	value, ok := bytes.CutPrefix(line, []byte("data:"))
	value, _ = bytes.CutPrefix(value, []byte(" "))
	return value, ok
}
