package cloudcode

import (
	"bytes"
	"net/http"

	"github.com/gin-gonic/gin"

	"weave-os/router/internal/jsonpath"
)

var sseDataPrefix = []byte("data: ")

type responseEnvelopeWriter struct {
	gin.ResponseWriter
	pending []byte
}

func (w *responseEnvelopeWriter) Write(data []byte) (int, error) {
	if w.Status() >= http.StatusMultipleChoices {
		w.pending = nil
		return w.ResponseWriter.Write(data)
	}
	w.pending = append(w.pending, data...)
	end := bytes.LastIndexByte(w.pending, '\n')
	if end < 0 {
		return len(data), nil
	}
	if _, err := w.ResponseWriter.Write(wrapDataLines(w.pending[:end+1])); err != nil {
		return 0, err
	}
	w.pending = append(w.pending[:0], w.pending[end+1:]...)
	return len(data), nil
}

func (w *responseEnvelopeWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func (w *responseEnvelopeWriter) finish() {
	if len(w.pending) > 0 {
		_, _ = w.ResponseWriter.Write(wrapDataLines(w.pending))
		w.pending = nil
	}
}

func wrapDataLines(chunk []byte) []byte {
	var out bytes.Buffer
	for _, line := range bytes.SplitAfter(chunk, []byte("\n")) {
		payload, ok := bytes.CutPrefix(line, sseDataPrefix)
		trimmed := bytes.TrimRight(payload, "\r\n")
		if !ok || !jsonpath.ValidBytes(trimmed) || !jsonpath.ParseBytes(trimmed).IsObject() || jsonpath.GetBytes(trimmed, "error").Exists() {
			out.Write(line)
			continue
		}
		out.Write(sseDataPrefix)
		out.WriteString(`{"response":`)
		out.Write(trimmed)
		out.WriteString("}")
		out.Write(payload[len(trimmed):])
	}
	return out.Bytes()
}
