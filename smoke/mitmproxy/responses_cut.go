package main

import (
	"bytes"
	"net/http"
)

func (p *proxy) responsesCut(body []byte) *cassette {
	const partial = "data: " + `{"type":"response.created","response":{"id":"resp_1","status":"in_progress"},"sequence_number":0}` + "\n\n" +
		"data: " + `{"type":"response.output_text.delta","output_index":0,"delta":"partial","sequence_number":1}` + "\n\n"
	const completed = "data: " + `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"partial"}]}],"usage":{"input_tokens":5,"output_tokens":1}},"sequence_number":2}` + "\n\n"

	var stream string
	switch {
	case bytes.Contains(body, []byte(`"smoke-responses-empty-then-success"`)):
		if p.emptyThenSuccessAttempts.Add(1) > 1 {
			stream = partial + completed
		}
	case bytes.Contains(body, []byte(`"smoke-responses-partial-then-cut"`)):
		stream = partial
	default:
		return nil
	}
	return &cassette{
		StatusCode: http.StatusOK,
		Headers:    map[string]string{"Content-Type": "text/event-stream"},
		Body:       []byte(stream),
	}
}
