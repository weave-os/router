package openai

import (
	"bytes"
	"fmt"
	"net/http"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate"

	"github.com/tidwall/gjson"
)

var errCodexStreamWithoutTerminal = fmt.Errorf("%w: Codex stream ended without a terminal response", translate.ErrStreamIncomplete)

type codexResponseCollector struct {
	w        http.ResponseWriter
	header   http.Header
	status   int
	pending  []byte
	scanner  sse.Scanner
	failure  *providers.UpstreamErrorResponse
	items    translate.ResponsesItemSnapshot
	response []byte
	sawEvent bool

	onOutputProgress    func()
	onReasoningProgress func()
}

func newCodexResponseCollector(w http.ResponseWriter) *codexResponseCollector {
	return &codexResponseCollector{w: w, header: make(http.Header), status: http.StatusOK}
}

func (c *codexResponseCollector) Header() http.Header { return c.header }

func (c *codexResponseCollector) WriteHeader(code int) { c.status = code }

func (c *codexResponseCollector) ArmOutputProgress(mark func()) bool {
	c.onOutputProgress = mark
	return true
}

func (c *codexResponseCollector) ArmReasoningProgress(mark func()) bool {
	c.onReasoningProgress = mark
	return true
}

func (c *codexResponseCollector) markProgress(root gjson.Result) {
	mark := c.onOutputProgress
	switch root.Get("type").Str {
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		mark = c.onReasoningProgress
	case "response.output_item.added", "response.output_item.done":
		if root.Get("item.type").Str == "reasoning" {
			mark = c.onReasoningProgress
		}
	case "response.output_text.delta", "response.function_call_arguments.delta", "response.function_call_arguments.done":
	default:
		return
	}
	if mark != nil {
		mark()
	}
}

func (c *codexResponseCollector) Write(p []byte) (int, error) {
	c.pending = append(c.pending, p...)
	for {
		event, n := c.scanner.Next(c.pending)
		if n == 0 {
			return len(p), nil
		}
		c.observe(event, false)
		c.pending = c.pending[n:]
	}
}

func (c *codexResponseCollector) observe(event []byte, atEOF bool) {
	if raw := bytes.TrimSpace(event); len(raw) > 0 && raw[0] == '{' {
		if !gjson.ValidBytes(raw) {
			return
		}
		status := gjson.GetBytes(raw, "status").Str
		if status == "failed" {
			c.recordFailure(raw)
		} else if !c.sawEvent && (atEOF || status == "completed" || status == "incomplete") {
			c.response = bytes.Clone(raw)
		}
		return
	}
	_, payload := sse.ParseJSONEvent(event)
	if !gjson.ValidBytes(payload) {
		return
	}
	root := gjson.ParseBytes(payload)
	c.sawEvent = true
	c.items.Observe(root)
	c.markProgress(root)
	switch root.Get("type").Str {
	case "response.failed", "error":
		c.recordFailure(payload)
	case "response.completed", "response.incomplete":
		if response := root.Get("response"); response.IsObject() {
			c.response = []byte(response.Raw)
		}
	}
}

func (c *codexResponseCollector) recordFailure(payload []byte) {
	if c.failure == nil {
		c.failure = &providers.UpstreamErrorResponse{Status: responsesFailureStatus(payload), Body: bytes.Clone(payload)}
	}
}

func (c *codexResponseCollector) finish() error {
	if len(c.pending) > 0 {
		c.observe(c.pending, true)
		c.pending = nil
	}
	if c.failure != nil {
		return c.failure
	}
	if len(c.response) == 0 {
		return errCodexStreamWithoutTerminal
	}
	body, _ := c.items.Backfill(c.response, "output")
	providers.CopyUpstreamHeaders(c.w, &http.Response{Header: c.header})
	h := c.w.Header()
	h.Set("Content-Type", "application/json")
	h.Del("Content-Length")
	c.w.WriteHeader(c.status)
	_, err := c.w.Write(body)
	return err
}
