package translate

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"weave-os/router/internal/jsonpath"
)

const (
	FirstRoutedPromptConfirmation    = "✦ You are now being routed by Weave Router."
	FirstRoutedPromptEndConfirmation = "✦ Thank you for installing Weave Router!"
	FirstRoutedPromptPrefix          = routerNoticeSentinel + FirstRoutedPromptConfirmation + "\n\n"
	FirstRoutedPromptSuffix          = "\n\n" + routerNoticeSentinel + FirstRoutedPromptEndConfirmation
)

var firstRoutedPromptPrefixExpression = regexp.QuoteMeta(routerNoticeSentinel) + regexp.QuoteMeta(FirstRoutedPromptConfirmation) + `\n\n`

var firstRoutedPromptPattern = regexp.MustCompile(
	`\n*` + regexp.QuoteMeta(routerNoticeSentinel) +
		`(?:` + regexp.QuoteMeta(FirstRoutedPromptConfirmation) + `|` + regexp.QuoteMeta(FirstRoutedPromptEndConfirmation) + `)\n*`,
)

func stripReplayedFooterText(text string) string {
	text = stripFeedbackFooter(text)
	if strings.Contains(text, routerNoticeSentinel) {
		return firstRoutedPromptPattern.ReplaceAllString(text, "")
	}
	return text
}

func responsesOutputHasToolCall(output jsonpath.Result) bool {
	for _, item := range output.Array() {
		switch item.Get("type").Str {
		case "function_call", "custom_tool_call", "mcp_call":
			return true
		}
	}
	return false
}

func (t *ResponsesWriter) rewriteNativeNonStreamingWithFooter(data []byte) ([]byte, bool) {
	if !jsonpath.ValidBytes(data) {
		return data, false
	}
	output := jsonpath.GetBytes(data, "output")
	if !output.IsArray() || (t.computeBadgeText() == "" && t.footerText == "") {
		return data, false
	}
	if t.computeBadgeText() == "" {
		return t.appendNativeNonStreamingFooter(data)
	}
	for index, item := range output.Array() {
		if !nativeResponsesAssistantMessage(item) {
			continue
		}
		partIndex, ok := firstNativeOutputTextPart(item)
		if !ok {
			continue
		}
		path := "output." + strconv.Itoa(index) + ".content." + strconv.Itoa(partIndex) + ".text"
		rewritten, changed := t.prefixNativeBadge(data, path)
		if withFooter, footerChanged := t.appendNativeNonStreamingFooter(rewritten); footerChanged {
			return withFooter, true
		}
		return rewritten, changed
	}
	return t.prependSyntheticNativeBadge(data, output)
}

func (t *ResponsesWriter) prependSyntheticNativeBadge(data []byte, output jsonpath.Result) ([]byte, bool) {
	for _, item := range output.Array() {
		if item.Get("id").Str != "" && responsesTerminalBadgePattern.MatchString(item.Get("content.0.text").Str) {
			return data, false
		}
	}
	badgeItem, err := json.Marshal(map[string]any{
		"id": newResponsesID("msg"), "type": "message", "status": "completed", "role": "assistant",
		"content": []any{map[string]any{"type": "output_text", "text": t.computeBadgeText(), "annotations": []any{}}},
	})
	if err != nil {
		return data, false
	}
	items := []string{string(badgeItem)}
	for _, item := range output.Array() {
		items = append(items, item.Raw)
	}
	rewritten, err := jsonpath.SetRawBytes(data, "output", []byte("["+strings.Join(items, ",")+"]"))
	if err != nil {
		return data, false
	}
	return rewritten, true
}

func (t *ResponsesWriter) appendNativeNonStreamingFooter(data []byte) ([]byte, bool) {
	if t.footerText == "" {
		return data, false
	}
	output := jsonpath.GetBytes(data, "output")
	if !output.IsArray() || responsesOutputHasToolCall(output) {
		return data, false
	}
	items := output.Array()
	for i := len(items) - 1; i >= 0; i-- {
		if !nativeResponsesAssistantMessage(items[i]) {
			continue
		}
		parts := items[i].Get("content").Array()
		for j := len(parts) - 1; j >= 0; j-- {
			if parts[j].Get("type").Str != "output_text" {
				continue
			}
			path := "output." + strconv.Itoa(i) + ".content." + strconv.Itoa(j) + ".text"
			return t.suffixNativeFooter(data, path)
		}
	}
	return data, false
}

func (e *RequestEnvelope) StructuredJSONOutput() bool {
	switch e.format {
	case FormatAnthropic:
		return jsonpath.GetBytes(e.body, "output_config.format").Exists()
	case FormatOpenAI:
		responseFormat := jsonpath.GetBytes(e.body, "response_format")
		return responseFormat.Exists() && responseFormat.Get("type").Str != "text"
	case FormatOpenAIResponses:
		textFormat := jsonpath.GetBytes(e.body, "text.format")
		if textFormat.Exists() && textFormat.Get("type").Str != "text" {
			return true
		}
		responseFormat := jsonpath.GetBytes(e.body, "response_format")
		return responseFormat.Exists() && responseFormat.Get("type").Str != "text"
	case FormatGemini:
		return geminiStructuredOutput(e.body)
	}
	return false
}

func CombineFooterText(first, second string) string {
	switch {
	case first == "":
		return second
	case second == "":
		return first
	default:
		return first + second
	}
}

type NonStreamingTextDecorationWriter struct {
	inner  http.ResponseWriter
	format Format
	prefix string
	suffix string

	statusCode int
	headerSent bool
	finalized  bool
	buf        bytes.Buffer
}

func NewNonStreamingTextDecorationWriter(w http.ResponseWriter, format Format, prefix, suffix string) *NonStreamingTextDecorationWriter {
	return &NonStreamingTextDecorationWriter{
		inner:      w,
		format:     format,
		prefix:     prefix,
		suffix:     suffix,
		statusCode: http.StatusOK,
	}
}

func (w *NonStreamingTextDecorationWriter) Header() http.Header {
	return w.inner.Header()
}

func (w *NonStreamingTextDecorationWriter) WriteHeader(code int) {
	if w.headerSent {
		return
	}
	w.statusCode = code
	w.headerSent = true
}

func (w *NonStreamingTextDecorationWriter) Write(p []byte) (int, error) {
	if !w.headerSent {
		w.headerSent = true
	}
	return w.buf.Write(p)
}

func (w *NonStreamingTextDecorationWriter) Flush() {}

func (w *NonStreamingTextDecorationWriter) Unwrap() http.ResponseWriter {
	return w.inner
}

func (w *NonStreamingTextDecorationWriter) Delivered() bool {
	return w.statusCode < http.StatusBadRequest && w.buf.Len() > 0
}

func (w *NonStreamingTextDecorationWriter) Finalize() error {
	if w.finalized {
		return nil
	}
	w.finalized = true

	body := w.buf.Bytes()
	if w.statusCode < http.StatusBadRequest && len(body) > 0 && (w.prefix != "" || w.suffix != "") && jsonpath.ValidBytes(body) {
		if decorated, changed := decorateNonStreamingBody(body, w.format, w.prefix, w.suffix); changed {
			body = decorated
			w.inner.Header().Del("Content-Length")
		}
	}

	if w.headerSent || len(body) > 0 {
		w.inner.WriteHeader(w.statusCode)
	}
	if len(body) == 0 {
		return nil
	}
	_, err := w.inner.Write(body)
	return err
}

func decorateNonStreamingBody(body []byte, format Format, prefix, suffix string) ([]byte, bool) {
	switch format {
	case FormatAnthropic:
		return decorateAnthropicNonStreamingBody(body, prefix, suffix)
	case FormatOpenAI:
		return decorateOpenAINonStreamingBody(body, prefix, suffix)
	case FormatGemini:
		return decorateGeminiNonStreamingBody(body, prefix, suffix)
	default:
		return body, false
	}
}

type textBlockBounds struct {
	firstTextIdx int
	lastTextIdx  int
	hasToolCall  bool
}

func prependJSONTextAt(body []byte, path, prefix string) ([]byte, bool) {
	existing := jsonpath.GetBytes(body, path).Str
	if strings.HasPrefix(existing, prefix) {
		return body, false
	}
	updated, err := jsonpath.SetBytes(body, path, prefix+existing)
	if err != nil {
		return body, false
	}
	return updated, true
}

func appendJSONTextAt(body []byte, path, suffix string) ([]byte, bool) {
	existing := jsonpath.GetBytes(body, path).Str
	if strings.HasSuffix(existing, suffix) {
		return body, false
	}
	updated, err := jsonpath.SetBytes(body, path, existing+suffix)
	if err != nil {
		return body, false
	}
	return updated, true
}

func prependRawArrayElement(body []byte, arrayPath string, elements []jsonpath.Result, newElem map[string]any) ([]byte, bool) {
	rawElem, err := json.Marshal(newElem)
	if err != nil {
		return body, false
	}
	raws := make([]string, 0, len(elements)+1)
	raws = append(raws, string(rawElem))
	for _, elem := range elements {
		raws = append(raws, elem.Raw)
	}
	updated, err := jsonpath.SetRawBytes(body, arrayPath, []byte("["+strings.Join(raws, ",")+"]"))
	if err != nil {
		return body, false
	}
	return updated, true
}

func findAnthropicTextBounds(body []byte, blocks []jsonpath.Result) textBlockBounds {
	b := textBlockBounds{firstTextIdx: -1, lastTextIdx: -1, hasToolCall: jsonpath.GetBytes(body, "stop_reason").Str == "tool_use"}
	for i, block := range blocks {
		switch block.Get("type").Str {
		case "tool_use", "server_tool_use":
			b.hasToolCall = true
		case "text":
			if b.firstTextIdx < 0 {
				b.firstTextIdx = i
			}
			b.lastTextIdx = i
		}
	}
	return b
}

func decorateAnthropicNonStreamingBody(body []byte, prefix, suffix string) ([]byte, bool) {
	content := jsonpath.GetBytes(body, "content")
	if !content.IsArray() {
		return body, false
	}
	blocks := content.Array()
	bounds := findAnthropicTextBounds(body, blocks)
	out := append([]byte(nil), body...)
	changed := false

	if prefix != "" {
		if bounds.firstTextIdx >= 0 {
			out, changed = prependJSONTextAt(out, "content."+strconv.Itoa(bounds.firstTextIdx)+".text", prefix)
		} else {
			blockText := prefix
			if bounds.hasToolCall {
				blockText = strings.TrimRight(prefix, "\n")
			}
			if updated, ok := prependRawArrayElement(out, "content", blocks, map[string]any{"type": "text", "text": blockText}); ok {
				out, changed, bounds.lastTextIdx = updated, true, 0
			}
		}
	}

	if suffix != "" && !bounds.hasToolCall && bounds.lastTextIdx >= 0 {
		if updated, ok := appendJSONTextAt(out, "content."+strconv.Itoa(bounds.lastTextIdx)+".text", suffix); ok {
			out, changed = updated, true
		}
	}
	return out, changed
}

func decorateOpenAINonStreamingBody(body []byte, prefix, suffix string) ([]byte, bool) {
	choice := jsonpath.GetBytes(body, "choices.0")
	msg := choice.Get("message")
	if !choice.Exists() || !msg.Exists() {
		return body, false
	}
	toolCalls := msg.Get("tool_calls")
	hasToolCalls := choice.Get("finish_reason").Str == "tool_calls" || (toolCalls.IsArray() && len(toolCalls.Array()) > 0)

	content := msg.Get("content")
	var updatedText string
	if content.Type == jsonpath.String && content.Str != "" {
		updatedText = content.Str
		if prefix != "" && !strings.HasPrefix(updatedText, prefix) {
			updatedText = prefix + updatedText
		}
		if suffix != "" && !hasToolCalls && !strings.HasSuffix(updatedText, suffix) {
			updatedText += suffix
		}
	} else if prefix != "" {
		updatedText = strings.TrimRight(prefix, "\n")
	} else {
		return body, false
	}

	if content.Type == jsonpath.String && updatedText == content.Str {
		return body, false
	}
	updated, err := jsonpath.SetBytes(append([]byte(nil), body...), "choices.0.message.content", updatedText)
	if err != nil {
		return body, false
	}
	return updated, true
}

func findGeminiTextBounds(parts []jsonpath.Result) textBlockBounds {
	b := textBlockBounds{firstTextIdx: -1, lastTextIdx: -1}
	for i, part := range parts {
		if part.Get("functionCall").Exists() {
			b.hasToolCall = true
		}
		if part.Get("text").Type == jsonpath.String && !part.Get("thought").Bool() {
			if b.firstTextIdx < 0 {
				b.firstTextIdx = i
			}
			b.lastTextIdx = i
		}
	}
	return b
}

func decorateGeminiNonStreamingBody(body []byte, prefix, suffix string) ([]byte, bool) {
	partsRes := jsonpath.GetBytes(body, "candidates").Get("0").Get("content").Get("parts")
	if !partsRes.IsArray() {
		return body, false
	}
	parts := partsRes.Array()
	bounds := findGeminiTextBounds(parts)
	out := append([]byte(nil), body...)
	changed := false

	if prefix != "" {
		if bounds.firstTextIdx >= 0 {
			out, changed = prependJSONTextAt(out, "candidates.0.content.parts."+strconv.Itoa(bounds.firstTextIdx)+".text", prefix)
		} else {
			partText := prefix
			if bounds.hasToolCall {
				partText = strings.TrimRight(prefix, "\n")
			}
			if updated, ok := prependRawArrayElement(out, "candidates.0.content.parts", parts, map[string]any{"text": partText}); ok {
				out, changed, bounds.lastTextIdx = updated, true, 0
			}
		}
	}

	if suffix != "" && !bounds.hasToolCall && bounds.lastTextIdx >= 0 {
		if updated, ok := appendJSONTextAt(out, "candidates.0.content.parts."+strconv.Itoa(bounds.lastTextIdx)+".text", suffix); ok {
			out, changed = updated, true
		}
	}
	return out, changed
}
