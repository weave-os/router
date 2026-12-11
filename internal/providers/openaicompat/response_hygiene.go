package openaicompat

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/sse"
)

const (
	maxHygieneSSECarryBytes = 64 * 1024
	maxHygieneJSONBodyBytes = 4 * 1024 * 1024
)

type chatResponseHygieneWriter struct {
	inner               http.ResponseWriter
	flusher             http.Flusher
	canonicalModel      string
	stripOpenRouterCost bool
	streaming           bool
	status              int
	headerCommitted     bool
	passthrough         bool
	overflowing         bool
	pending             bytes.Buffer
	scanner             sse.Scanner
}

func (c *Client) canonicalModelFor(prepBody []byte) string {
	if len(c.modelIDMap) == 0 || len(prepBody) == 0 {
		return ""
	}
	model := gjson.GetBytes(prepBody, "model").String()
	upstream, ok := c.modelIDMap[model]
	if !ok || upstream == model {
		return ""
	}
	return model
}

func (c *Client) needsResponseHygiene(decision router.Decision, prep providers.PreparedRequest, baseURL string) bool {
	if prep.Endpoint != providers.EndpointChatCompletions {
		return false
	}
	if c.canonicalModelFor(prep.Body) != "" {
		return true
	}
	return isOpenRouterTarget(decision, baseURL)
}

func isOpenRouterTarget(decision router.Decision, baseURL string) bool {
	return decision.Provider == providers.ProviderOpenRouter || (decision.Provider == "" && baseURL == DefaultBaseURL)
}

func decodeUpstreamBody(resp *http.Response) (body io.Reader, closer io.Closer, strippedEncoding, ok bool, err error) {
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch enc {
	case "", "identity":
		return resp.Body, nil, false, true, nil
	case "gzip":
		gz, gzErr := gzip.NewReader(resp.Body)
		if gzErr != nil {
			return nil, nil, false, false, fmt.Errorf("decode upstream gzip: %w", gzErr)
		}
		return gz, gz, true, true, nil
	case "deflate":
		zr, zErr := zlib.NewReader(resp.Body)
		if zErr != nil {
			return nil, nil, false, false, fmt.Errorf("decode upstream deflate: %w", zErr)
		}
		return zr, zr, true, true, nil
	default:
		return resp.Body, nil, false, false, nil
	}
}

func (c *Client) prepareUpstreamStream(w http.ResponseWriter, resp *http.Response, decision router.Decision, prep providers.PreparedRequest, baseURL string) (io.Reader, http.ResponseWriter, func(error) error, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || prep.Endpoint != providers.EndpointChatCompletions {
		providers.CopyUpstreamHeaders(w, resp)
		return resp.Body, w, nil, nil
	}
	canonicalModel := c.canonicalModelFor(prep.Body)
	stripCost := isOpenRouterTarget(decision, baseURL)
	if canonicalModel == "" && !stripCost {
		providers.CopyUpstreamHeaders(w, resp)
		return resp.Body, w, nil, nil
	}
	body, closer, strippedEncoding, ok, err := decodeUpstreamBody(resp)
	if err != nil {
		return nil, nil, nil, err
	}
	providers.CopyUpstreamHeaders(w, resp)
	if !ok {
		return resp.Body, w, nil, nil
	}
	if strippedEncoding {
		w.Header().Del("Content-Encoding")
	}
	w.Header().Del("Content-Length")
	flusher, _ := w.(http.Flusher)
	hw := &chatResponseHygieneWriter{
		inner:               w,
		flusher:             flusher,
		canonicalModel:      canonicalModel,
		stripOpenRouterCost: stripCost,
		streaming:           strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream"),
		status:              resp.StatusCode,
	}
	finish := func(streamErr error) error {
		if closer != nil {
			_ = closer.Close()
		}
		return hw.finish(streamErr)
	}
	return body, hw, finish, nil
}

func (w *chatResponseHygieneWriter) Header() http.Header { return w.inner.Header() }

func (w *chatResponseHygieneWriter) WriteHeader(status int) {
	w.status = status
	if w.streaming {
		w.commitHeader()
	}
}

func (w *chatResponseHygieneWriter) commitHeader() {
	if w.headerCommitted {
		return
	}
	w.headerCommitted = true
	w.inner.WriteHeader(w.status)
}

func (w *chatResponseHygieneWriter) Flush() {
	if w.headerCommitted && (w.streaming || w.passthrough) && w.flusher != nil {
		w.flusher.Flush()
	}
}

func (w *chatResponseHygieneWriter) ArmOutputProgress(mark func()) bool {
	arm, ok := w.inner.(providers.OutputProgressArmer)
	return ok && arm.ArmOutputProgress(mark)
}

func (w *chatResponseHygieneWriter) ArmReasoningProgress(mark func()) bool {
	arm, ok := w.inner.(providers.ReasoningProgressArmer)
	return ok && arm.ArmReasoningProgress(mark)
}

func (w *chatResponseHygieneWriter) Write(chunk []byte) (int, error) {
	if !w.streaming {
		return w.writeJSON(chunk)
	}
	return w.writeSSE(chunk)
}

func (w *chatResponseHygieneWriter) writeJSON(chunk []byte) (int, error) {
	if w.passthrough {
		return w.inner.Write(chunk)
	}
	w.pending.Write(chunk)
	if w.pending.Len() <= maxHygieneJSONBodyBytes {
		return len(chunk), nil
	}
	w.passthrough = true
	w.commitHeader()
	raw := append([]byte(nil), w.pending.Bytes()...)
	w.pending.Reset()
	if _, err := w.inner.Write(raw); err != nil {
		return 0, err
	}
	return len(chunk), nil
}

func (w *chatResponseHygieneWriter) writeSSE(chunk []byte) (int, error) {
	w.commitHeader()
	w.pending.Write(chunk)
	for {
		event, consumed := w.scanner.Next(w.pending.Bytes())
		if consumed == 0 {
			break
		}
		record := w.pending.Bytes()[:consumed]
		out := record
		if w.overflowing {
			w.overflowing = false
		} else {
			out = w.rewriteSSERecord(event, record)
		}
		if _, err := w.inner.Write(out); err != nil {
			w.pending.Next(consumed)
			return 0, err
		}
		w.pending.Next(consumed)
	}
	if w.pending.Len() > maxHygieneSSECarryBytes {
		if err := w.flushSSEOverflow(); err != nil {
			return 0, err
		}
	}
	return len(chunk), nil
}

func (w *chatResponseHygieneWriter) flushSSEOverflow() error {
	raw := w.pending.Bytes()
	carry := sse.TrailingDelimiterCarry(raw)
	flushLen := len(raw) - carry
	flush := append([]byte(nil), raw[:flushLen]...)
	w.pending.Next(flushLen)
	w.scanner.Reset()
	w.overflowing = true
	_, err := w.inner.Write(flush)
	return err
}

func (w *chatResponseHygieneWriter) finish(streamErr error) error {
	if streamErr != nil {
		if w.headerCommitted && w.pending.Len() > 0 {
			raw := append([]byte(nil), w.pending.Bytes()...)
			w.pending.Reset()
			w.scanner.Reset()
			_, _ = w.inner.Write(raw)
			if w.flusher != nil {
				w.flusher.Flush()
			}
		}
		return streamErr
	}
	w.commitHeader()
	if w.pending.Len() == 0 {
		return nil
	}
	body := append([]byte(nil), w.pending.Bytes()...)
	w.pending.Reset()
	w.scanner.Reset()
	if w.streaming {
		if !w.overflowing {
			body = w.rewriteSSERecord(body, body)
		}
		w.overflowing = false
	} else {
		body = rewriteChatPayload(body, w.canonicalModel, w.stripOpenRouterCost)
	}
	if _, err := w.inner.Write(body); err != nil {
		return err
	}
	if w.flusher != nil {
		w.flusher.Flush()
	}
	return nil
}

func (w *chatResponseHygieneWriter) rewriteSSERecord(event, record []byte) []byte {
	_, payload := sse.ParseEvent(event)
	if len(payload) == 0 || bytes.Equal(bytes.TrimSpace(payload), []byte("[DONE]")) {
		return record
	}
	rewritten := rewriteChatPayload(payload, w.canonicalModel, w.stripOpenRouterCost)
	if bytes.Equal(rewritten, payload) {
		return record
	}
	return sse.ReplaceDataPayload(record, rewritten)
}

func rewriteChatPayload(payload []byte, canonicalModel string, stripOpenRouterCost bool) []byte {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] != '{' || !gjson.ValidBytes(trimmed) {
		return payload
	}
	out := payload
	if canonicalModel != "" {
		if m := gjson.GetBytes(out, "model"); m.Type == gjson.String && m.Str != "" && m.Str != canonicalModel {
			if updated, err := sjson.SetBytes(out, "model", canonicalModel); err == nil {
				out = updated
			}
		}
	}
	if stripOpenRouterCost {
		out = stripOpenRouterUsageCost(out)
	}
	return out
}

func stripOpenRouterUsageCost(payload []byte) []byte {
	usage := gjson.GetBytes(payload, "usage")
	if !usage.IsObject() {
		return payload
	}
	out := payload
	if usage.Get("cost").Exists() {
		if updated, err := sjson.DeleteBytes(out, "usage.cost"); err == nil {
			out = updated
		}
	}
	if usage.Get("cost_details").Exists() {
		if updated, err := sjson.DeleteBytes(out, "usage.cost_details"); err == nil {
			out = updated
		}
	}
	return out
}

var (
	_ http.ResponseWriter              = (*chatResponseHygieneWriter)(nil)
	_ http.Flusher                     = (*chatResponseHygieneWriter)(nil)
	_ providers.OutputProgressArmer    = (*chatResponseHygieneWriter)(nil)
	_ providers.ReasoningProgressArmer = (*chatResponseHygieneWriter)(nil)
)
