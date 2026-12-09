package translate

import "github.com/tidwall/gjson"

func (t *SSETranslator) handleMessageStop() error {
	if streamTerminal(t.lifecycle) {
		return nil
	}
	if t.lifecycle.State() == StreamIdle {
		if err := t.lifecycle.Start(); err != nil {
			return err
		}
	}
	if err := t.lifecycle.Terminal(); err != nil {
		return err
	}
	t.upstreamStopReason, t.finishReason = t.pendingStopReason, t.pendingFinishReason
	return t.emitDone()
}

func (t *AnthropicSSETranslator) handleOpenAIDone() error {
	if t.lifecycle.State() == StreamIdle {
		if err := t.lifecycle.Start(); err != nil {
			return err
		}
	}
	if t.lifecycle.State() == StreamStarted {
		if err := t.lifecycle.Terminal(); err != nil {
			return err
		}
	} else if !streamTerminal(t.lifecycle) {
		return ErrStreamOrder
	}
	return t.finishStream()
}

func (t *AnthropicSSETranslator) handleOpenAIChoiceAfterTerminal(choice gjson.Result, data []byte) error {
	if openAIChoiceHasOutput(choice) {
		return ErrStreamOrder
	}
	t.extractAndForwardUsage(data)
	return nil
}

func openAIChoiceHasOutput(choice gjson.Result) bool {
	delta := choice.Get("delta")
	if !delta.Exists() {
		return false
	}
	if delta.Get("content").Str != "" || delta.Get("reasoning").Str != "" || delta.Get("reasoning_content").Str != "" {
		return true
	}
	toolCalls := delta.Get("tool_calls")
	return toolCalls.IsArray() && len(toolCalls.Array()) > 0
}
