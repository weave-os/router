package openai

import (
	"bytes"
	"fmt"
	"net/http"

	"weave-os/router/internal/jsonpath"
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
		event, n := sse.SplitNext(c.pending)
		if n == 0 {
			return len(p), nil
		}
		c.observe(event)
		c.pending = c.pending[n:]
	}
}

func (c *codexResponseCollector) observe(event []byte) {
	_, payload := sse.ParseJSONEvent(event)
	if !gjson.ValidBytes(payload) {
		return
	}
	root := gjson.ParseBytes(payload)
	c.sawEvent = true
	c.items.Observe(jsonpath.Parse(root.Raw))
	c.markProgress(root)
	switch root.Get("type").Str {
	case "response.completed", "response.incomplete":
		c.response = []byte(root.Get("response").Raw)
	}
}

func (c *codexResponseCollector) finish() error {
	if tail := bytes.TrimSpace(c.pending); len(tail) > 0 {
		if !c.sawEvent && tail[0] == '{' && gjson.ValidBytes(tail) {
			c.response = bytes.Clone(tail)
		} else {
			c.observe(tail)
		}
		c.pending = nil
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
