package sse

import "bytes"

func EncodeDataValue(data []byte) []byte {
	if !bytes.Contains(data, []byte("\n")) {
		return data
	}
	return bytes.ReplaceAll(data, []byte("\n"), []byte("\ndata: "))
}

func ReplaceJSONData(event, replacement []byte) []byte {
	out := make([]byte, 0, len(event))
	var last []byte
	pending := 0
	for line := range bytes.Lines(event) {
		if _, ok := dataValue(bytes.TrimRight(line, "\r\n")); !ok {
			pending += len(line)
			continue
		}
		out = append(out, event[:pending]...)
		event = event[pending+len(line):]
		pending = 0
		last = line
	}
	if last == nil {
		return event
	}
	content := bytes.TrimRight(last, "\r\n")
	if bytes.Equal(content, []byte("data")) {
		out = append(out, "data: "...)
	} else {
		value := bytes.TrimLeft(content[len("data:"):], " \t")
		out = append(out, content[:len(content)-len(value)]...)
	}
	out = append(out, EncodeDataValue(replacement)...)
	out = append(out, last[len(content):]...)
	return append(out, event...)
}
