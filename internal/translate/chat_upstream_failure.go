package translate

import (
	"weave-os/router/internal/sse"

	"github.com/tidwall/gjson"
)

func chatFrameReportsFailure(raw []byte) bool {
	_, data := sse.ParseEvent(raw)
	upstreamErr := gjson.GetBytes(data, "error")
	return upstreamErr.Exists() && upstreamErr.Type != gjson.Null
}

func (t *AnthropicSSETranslator) translateOpenAIFrame(raw []byte) error {
	if t.lifecycle.UpstreamFailed() {
		return nil
	}
	if t.lifecycle.State() != StreamTerminal && chatFrameReportsFailure(raw) {
		t.lifecycle.MarkUpstreamFailed()
		return nil
	}
	return t.translateOpenAIEvent(raw)
}

func (t *ResponsesWriter) translateChatFrame(raw []byte) error {
	if t.lifecycle.UpstreamFailed() {
		return nil
	}
	if t.hasUpstreamOutput && t.finishReason == "" && chatFrameReportsFailure(raw) {
		t.lifecycle.MarkUpstreamFailed()
		return nil
	}
	return t.translateChunk(raw)
}
