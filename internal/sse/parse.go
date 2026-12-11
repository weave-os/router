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

func ParseEvent(event []byte) (eventType, data []byte) {
	remaining := event
	for len(remaining) > 0 {
		var line []byte
		if idx := bytes.IndexByte(remaining, '\n'); idx >= 0 {
			line = remaining[:idx]
			remaining = remaining[idx+1:]
		} else {
			line = remaining
			remaining = nil
		}
		line = bytes.TrimRight(line, "\r")

		if bytes.HasPrefix(line, []byte("event:")) {
			eventType = bytes.TrimSpace(line[6:])
		} else if data == nil && bytes.HasPrefix(line, []byte("data:")) {
			data = bytes.TrimSpace(line[5:])
		}
	}
	return eventType, data
}

func ReplaceDataPayload(record, replacement []byte) []byte {
	offset := 0
	for offset < len(record) {
		lineEnd := len(record)
		if idx := bytes.IndexByte(record[offset:], '\n'); idx >= 0 {
			lineEnd = offset + idx
		}
		trimmedEnd := lineEnd
		for trimmedEnd > offset && record[trimmedEnd-1] == '\r' {
			trimmedEnd--
		}
		if bytes.HasPrefix(record[offset:trimmedEnd], []byte("data:")) {
			valStart, valEnd := dataPayloadSpan(record, offset+len("data:"), trimmedEnd)
			out := make([]byte, 0, len(record)-(valEnd-valStart)+len(replacement))
			out = append(out, record[:valStart]...)
			out = append(out, replacement...)
			out = append(out, record[valEnd:]...)
			return out
		}
		if lineEnd == len(record) {
			break
		}
		offset = lineEnd + 1
	}
	return record
}

func dataPayloadSpan(record []byte, start, end int) (int, int) {
	for start < end && (record[start] == ' ' || record[start] == '\t') {
		start++
	}
	for end > start && (record[end-1] == ' ' || record[end-1] == '\t') {
		end--
	}
	return start, end
}

func TrailingDelimiterCarry(b []byte) int {
	if bytes.HasSuffix(b, []byte("\r\n\r")) {
		return 3
	}
	if bytes.HasSuffix(b, []byte("\r\n")) {
		return 2
	}
	if len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		return 1
	}
	return 0
}
