package translate

import (
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/usage"
)

func (t *SSETranslator) observeLateAnthropicUsage(object jsonpath.Result) {
	t.observeUsage(object, func(object jsonpath.Result) usage.Facts {
		previous := t.UsageFacts()
		late := usage.ParseAnthropic(object)
		late = usage.Facts{
			Present: late.Present, Input: late.Input, Output: late.Output,
			CacheWrite: late.CacheWrite, CacheRead: late.CacheRead,
			CacheWrite5m: late.CacheWrite5m, CacheWrite1h: late.CacheWrite1h,
		}
		for _, pair := range []struct {
			late  *usage.Count
			prior usage.Count
		}{
			{&late.Input, previous.Input}, {&late.Output, previous.Output},
			{&late.CacheWrite, previous.CacheWrite}, {&late.CacheRead, previous.CacheRead},
			{&late.CacheWrite5m, previous.CacheWrite5m}, {&late.CacheWrite1h, previous.CacheWrite1h},
		} {
			if pair.late.Reported && pair.prior.Reported {
				pair.late.Value = max(pair.late.Value, pair.prior.Value)
			}
		}
		return late
	}, t.usageSink)
}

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

func (t *AnthropicSSETranslator) handleOpenAIChoiceAfterTerminal(choice jsonpath.Result, data []byte) error {
	if openAIChoiceHasOutput(choice) {
		return ErrStreamOrder
	}
	t.extractAndForwardUsage(data)
	return nil
}

func openAIChoiceHasOutput(choice jsonpath.Result) bool {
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
