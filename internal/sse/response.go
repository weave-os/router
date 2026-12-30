package sse

import (
	"bytes"
	"html"
	"io"
	"net/http"
	"strings"
)

var htmlToJSONEscapes = strings.NewReplacer(
	"&lt;", `\u003c`,
	"&gt;", `\u003e`,
	"&amp;", `\u0026`,
	"&#34;", `"`,
	"&#39;", `'`,
	"\u2028", `\u2028`,
	"\u2029", `\u2029`,
)

func StartsJSONBody(body []byte) bool {
	body = bytes.TrimLeft(body, " \t\r\n")
	return len(body) > 0 && (body[0] == '{' || body[0] == '[')
}

func PrepareJSONResponse(w http.ResponseWriter) {
	h := w.Header()
	ct := h["Content-Type"]
	if len(ct) > 0 && strings.Contains(ct[0], "text/event-stream") {
		if len(ct) != 1 || ct[0] != "text/event-stream" {
			h["Content-Type"] = []string{"text/event-stream"}
		}
	} else if len(ct) != 1 || ct[0] != "application/json" {
		h["Content-Type"] = []string{"application/json"}
	}
	if xcto := h["X-Content-Type-Options"]; len(xcto) != 1 || xcto[0] != "nosniff" {
		h["X-Content-Type-Options"] = []string{"nosniff"}
	}
	delete(h, "Content-Length")
}

func WriteJSONChunk(w http.ResponseWriter, chunk []byte) (int, error) {
	PrepareJSONResponse(w)
	if ct := w.Header()["Content-Type"]; len(ct) > 0 && ct[0] == "text/event-stream" {
		return w.Write(chunk)
	}
	escaped := htmlToJSONEscapes.Replace(html.EscapeString(string(chunk)))
	written, err := w.Write([]byte(escaped))
	if err != nil {
		return 0, err
	}
	if written != len(escaped) {
		return 0, io.ErrShortWrite
	}
	return len(chunk), nil
}
