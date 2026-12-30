package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
)

const toolResultErrorScanLimit = 2048

var toolResultErrorMarkers = []string{
	"Traceback (most recent call last)",
	"FAILED",
	"Error:",
	"error:",
}

type ToolResultErrorStats struct {
	Total             int
	Errored           int
	TrailingErrStreak int
}

func (e *RequestEnvelope) ToolResultErrors() ToolResultErrorStats {
	return e.toolHistory().results
}

func toolResultIsErrored(block jsonpath.Result) bool {
	if block.Get("is_error").Bool() {
		return true
	}
	content := block.Get("content")
	var text string
	switch {
	case content.Type == jsonpath.String:
		text = content.String()
	case content.IsArray():
		var b strings.Builder
		content.ForEach(func(_, inner jsonpath.Result) bool {
			if inner.Get("type").String() == "text" {
				b.WriteString(inner.Get("text").String())
			}
			return b.Len() < toolResultErrorScanLimit
		})
		text = b.String()
	default:
		return false
	}
	if len(text) > toolResultErrorScanLimit {
		text = text[:toolResultErrorScanLimit]
	}
	for _, marker := range toolResultErrorMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

type ToolCallOutcome struct {
	Name     string
	Resolved bool
	Errored  bool
}

func (e *RequestEnvelope) AssistantToolCallOutcomes() []ToolCallOutcome {
	return e.toolHistory().calls
}

func (e *RequestEnvelope) LatestToolCallOutcomes() []ToolCallOutcome {
	return e.toolHistory().latestCalls
}

type ToolCallFilePath struct {
	Name string
	Path string
}

func (e *RequestEnvelope) AssistantToolCallFilePaths() []ToolCallFilePath {
	return e.toolHistory().filePaths
}

func (e *RequestEnvelope) TrailingAssistantMonologue() int {
	return e.toolHistory().trailingMonologue
}

type toolHistory struct {
	results           ToolResultErrorStats
	calls             []ToolCallOutcome
	latestCalls       []ToolCallOutcome
	filePaths         []ToolCallFilePath
	trailingMonologue int
}

func (e *RequestEnvelope) toolHistory() *toolHistory {
	if e.format != FormatAnthropic {
		return &toolHistory{}
	}
	if cached := e.tools.Load(); cached != nil {
		return cached
	}
	history := readAnthropicToolHistory(e.body)
	e.tools.Store(history)
	return history
}

type toolHistoryReader struct {
	history         *toolHistory
	callIDs         []string
	resultErrors    map[string]bool
	latestCallsFrom int
}

func readAnthropicToolHistory(body []byte) *toolHistory {
	history := &toolHistory{}
	msgs := jsonpath.BorrowBytes(body, "messages")
	if !msgs.IsArray() {
		return history
	}
	reader := toolHistoryReader{history: history, resultErrors: make(map[string]bool)}
	msgs.ForEach(func(_, msg jsonpath.Result) bool {
		switch msg.Get("role").String() {
		case "assistant":
			reader.readAssistant(msg.Get("content"))
		case "user":
			reader.readUser(msg.Get("content"))
		}
		return true
	})
	for i, id := range reader.callIDs {
		history.calls[i].Errored, history.calls[i].Resolved = reader.resultErrors[id]
	}
	if len(history.calls) > reader.latestCallsFrom {
		history.latestCalls = history.calls[reader.latestCallsFrom:]
	}
	return history
}

func (r *toolHistoryReader) readAssistant(content jsonpath.Result) {
	r.latestCallsFrom = len(r.history.calls)
	r.history.trailingMonologue++
	if !content.IsArray() {
		return
	}
	content.ForEach(func(_, block jsonpath.Result) bool {
		if block.Get("type").String() != "tool_use" {
			return true
		}
		r.history.trailingMonologue = 0
		name := strings.Clone(block.Get("name").String())
		if name == "" {
			return true
		}
		r.callIDs = append(r.callIDs, block.Get("id").String())
		r.history.calls = append(r.history.calls, ToolCallOutcome{Name: name})
		path := block.Get("input.file_path").String()
		if path == "" {
			path = block.Get("input.notebook_path").String()
		}
		if path != "" {
			r.history.filePaths = append(r.history.filePaths, ToolCallFilePath{Name: name, Path: strings.Clone(path)})
		}
		return true
	})
}

func (r *toolHistoryReader) readUser(content jsonpath.Result) {
	if content.Type == jsonpath.String && content.String() != "" {
		r.history.trailingMonologue = 0
	}
	if !content.IsArray() {
		return
	}
	content.ForEach(func(_, block jsonpath.Result) bool {
		if block.Get("type").String() != "tool_result" {
			r.history.trailingMonologue = 0
			return true
		}
		errored := toolResultIsErrored(block)
		r.history.results.Total++
		if errored {
			r.history.results.Errored++
			r.history.results.TrailingErrStreak++
		} else {
			r.history.results.TrailingErrStreak = 0
		}
		if id := block.Get("tool_use_id").String(); id != "" {
			r.resultErrors[id] = errored
		}
		return true
	})
}
