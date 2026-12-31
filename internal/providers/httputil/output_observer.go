package httputil

import (
	"io"
	"net/http"
	"strings"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/timing"
)

const (
	maxObservedFrameBytes  = 64 * 1024
	maxSplitDelimiterBytes = 3
)

type outputObserver struct {
	body      io.Reader
	attempt   *timing.UpstreamAttempt
	hasOutput func(event jsonpath.Result) bool
	scanner   sse.Scanner
	partial   []byte
	oversized bool
	observed  bool
}

func ObserveOutput(body io.Reader, attempt *timing.UpstreamAttempt, headers http.Header, family providers.TranslationFamily, endpoint providers.Endpoint) io.Reader {
	if !attempt.Tracing() || !strings.HasPrefix(strings.ToLower(headers.Get("Content-Type")), "text/event-stream") {
		return body
	}
	return &outputObserver{body: body, attempt: attempt, hasOutput: semanticOutputIn(family, endpoint)}
}

func (o *outputObserver) Read(p []byte) (int, error) {
	n, err := o.body.Read(p)
	if n > 0 && !o.observed {
		o.scan(p[:n])
	}
	return n, err
}

func (o *outputObserver) scan(chunk []byte) {
	o.partial = append(o.partial, chunk...)
	unread := o.partial
	for {
		frame, consumed := o.scanner.Next(unread)
		if consumed == 0 {
			break
		}
		unread = unread[consumed:]
		if o.oversized {
			o.oversized = false
			continue
		}
		if _, payload := sse.ParseJSONEvent(frame); o.hasOutput(jsonpath.ParseBytes(payload)) {
			o.attempt.MarkSemanticOutput()
			o.observed, o.partial = true, nil
			return
		}
	}
	if len(unread) > maxObservedFrameBytes {
		unread = unread[len(unread)-maxSplitDelimiterBytes:]
		o.oversized = true
		o.scanner.Reset()
	}
	o.partial = o.partial[:copy(o.partial, unread)]
}

func semanticOutputIn(family providers.TranslationFamily, endpoint providers.Endpoint) func(jsonpath.Result) bool {
	switch {
	case family == providers.FamilyAnthropic:
		return anthropicOutput
	case family == providers.FamilyGemini:
		return geminiOutput
	case endpoint == providers.EndpointResponses:
		return responsesOutput
	default:
		return chatOutput
	}
}

func anthropicOutput(event jsonpath.Result) bool {
	switch event.Get("type").Str {
	case "content_block_start":
		kind := event.Get("content_block.type").Str
		return kind == "tool_use" || kind == "server_tool_use" || event.Get("content_block.text").Str != ""
	case "content_block_delta":
		return event.Get("delta.text").Str != "" || event.Get("delta.partial_json").Str != ""
	}
	return false
}

func responsesOutput(event jsonpath.Result) bool {
	switch event.Get("type").Str {
	case "response.output_text.delta", "response.refusal.delta", "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		return event.Get("delta").Str != ""
	case "response.output_item.added":
		kind := event.Get("item.type").Str
		return kind == "function_call" || kind == "custom_tool_call"
	}
	return false
}

func chatOutput(event jsonpath.Result) bool {
	return anyElement(event.Get("choices"), func(choice jsonpath.Result) bool {
		delta := choice.Get("delta")
		return delta.Get("content").Str != "" || delta.Get("refusal").Str != "" || delta.Get("tool_calls.#").Int() > 0
	})
}

func geminiOutput(event jsonpath.Result) bool {
	return anyElement(event.Get("candidates"), func(candidate jsonpath.Result) bool {
		return anyElement(candidate.Get("content.parts"), func(part jsonpath.Result) bool {
			return !part.Get("thought").Bool() && (part.Get("text").Str != "" || part.Get("functionCall").IsObject() || part.Get("inlineData").IsObject())
		})
	})
}

func anyElement(list jsonpath.Result, matches func(jsonpath.Result) bool) bool {
	found := false
	list.ForEach(func(_, element jsonpath.Result) bool {
		found = matches(element)
		return !found
	})
	return found
}
