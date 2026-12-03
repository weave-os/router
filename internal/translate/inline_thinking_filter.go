package translate

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func NewInlineThinkingWriter(inner http.ResponseWriter) *ToolNameWriter {
	w := newToolNameWriter(inner, nil, nil)
	w.transform = (&inlineThinkingFilter{}).rewrite
	return w
}

type inlineThinkingFilter struct {
	choices map[int64]*choiceThinking
}

type choiceThinking struct {
	splitter thinkTagSplitter
	lead     strings.Builder
}

func (f *inlineThinkingFilter) rewrite(body []byte, stream bool) ([]byte, error) {
	if !gjson.ValidBytes(body) {
		return body, nil
	}
	field := "message"
	if stream {
		field = "delta"
	}
	for i, choice := range gjson.GetBytes(body, "choices").Array() {
		content := choice.Get(field + ".content")
		index := int64(i)
		if v := choice.Get("index"); v.Exists() {
			index = v.Int()
		}
		end := !stream || choice.Get("finish_reason").Type == gjson.String
		state := f.state(index)
		if content.Type != gjson.String && (!end || !state.pending()) {
			continue
		}
		visible, thinking := state.feed(content.Str, end)
		if visible == content.Str && thinking == "" {
			continue
		}
		var err error
		body, err = sjson.SetBytes(body, fmt.Sprintf("choices.%d.%s.content", i, field), visible)
		if err != nil {
			return nil, err
		}
		if thinking == "" {
			continue
		}
		reasoning := inlineThinkingReasoning(choice.Get(field)) + thinking
		body, err = sjson.SetBytes(body, fmt.Sprintf("choices.%d.%s.reasoning_content", i, field), reasoning)
		if err != nil {
			return nil, err
		}
	}
	return body, nil
}

func (f *inlineThinkingFilter) state(index int64) *choiceThinking {
	if f.choices == nil {
		f.choices = make(map[int64]*choiceThinking)
	}
	if f.choices[index] == nil {
		f.choices[index] = &choiceThinking{}
	}
	return f.choices[index]
}

func (c *choiceThinking) pending() bool {
	return c.splitter.state != thPassthrough || c.lead.Len() > 0
}

func (c *choiceThinking) feed(content string, end bool) (visible, thinking string) {
	if c.splitter.state == thPassthrough && c.lead.Len() == 0 {
		return content, ""
	}
	if c.splitter.state == thScanningOpen && c.splitter.accum.Len() == 0 {
		trimmed := strings.TrimLeft(content, " \t\n\r")
		c.lead.WriteString(content[:len(content)-len(trimmed)])
		content = trimmed
	}
	segments := c.splitter.Feed(content)
	if end {
		segments = append(segments, c.splitter.Flush()...)
	}
	var text, reasoning strings.Builder
	for _, segment := range segments {
		if segment.kind == segText {
			text.WriteString(segment.text)
			continue
		}
		reasoning.WriteString(segment.text)
	}
	visible, thinking = text.String(), reasoning.String()
	if c.lead.Len() > 0 && c.splitter.state != thScanningOpen {
		startsAsText := len(segments) == 0 || segments[0].kind == segText
		if c.splitter.state == thPassthrough && startsAsText && thinking == "" {
			visible = c.lead.String() + visible
		}
		c.lead.Reset()
	}
	return visible, thinking
}

func inlineThinkingReasoning(part gjson.Result) string {
	if reasoning := part.Get("reasoning_content").String(); reasoning != "" {
		return reasoning
	}
	return part.Get("reasoning").String()
}
