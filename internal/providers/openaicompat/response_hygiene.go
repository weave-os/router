package openaicompat

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/sse"
)

type chatResponseHygieneWriter struct {
	inner               http.ResponseWriter
	flusher             http.Flusher
	canonicalModel      string
	stripOpenRouterCost bool
	streaming           bool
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

func (c *Client) wrapResponseHygiene(w http.ResponseWriter, resp *http.Response, decision router.Decision, prep providers.PreparedRequest, baseURL string) (http.ResponseWriter, func() error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || prep.Endpoint != providers.EndpointChatCompletions {
		return w, nil
	}
	if resp.Header.Get("Content-Encoding") != "" {
		return w, nil
	}
	canonicalModel := c.canonicalModelFor(prep.Body)
	stripCost := decision.Provider == providers.ProviderOpenRouter || (decision.Provider == "" && baseURL == DefaultBaseURL)
	if canonicalModel == "" && !stripCost {
		return w, nil
	}
	w.Header().Del("Content-Length")
	flusher, _ := w.(http.Flusher)
	hw := &chatResponseHygieneWriter{
		inner:               w,
		flusher:             flusher,
		canonicalModel:      canonicalModel,
		stripOpenRouterCost: stripCost,
		streaming:           strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream"),
	}
	return hw, hw.Finalize
}

func (w *chatResponseHygieneWriter) Header() http.Header { return w.inner.Header() }

func (w *chatResponseHygieneWriter) WriteHeader(status int) { w.inner.WriteHeader(status) }

func (w *chatResponseHygieneWriter) Flush() {
	if w.streaming && w.flusher != nil {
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
	w.pending.Write(chunk)
	if !w.streaming {
		return len(chunk), nil
	}
	for {
		event, consumed := w.scanner.Next(w.pending.Bytes())
		if consumed == 0 {
			break
		}
		record := w.pending.Bytes()[:consumed]
		out := w.rewriteSSERecord(event, record)
		if _, err := w.inner.Write(out); err != nil {
			w.pending.Next(consumed)
			return 0, err
		}
		w.pending.Next(consumed)
	}
	return len(chunk), nil
}

func (w *chatResponseHygieneWriter) Finalize() error {
	if w.pending.Len() == 0 {
		return nil
	}
	body := append([]byte(nil), w.pending.Bytes()...)
	w.pending.Reset()
	w.scanner.Reset()
	if w.streaming {
		body = w.rewriteSSERecord(body, body)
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
	return bytes.Replace(record, payload, rewritten, 1)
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
