package translate

import (
	"strings"

	"github.com/tidwall/gjson"
)

func (t *AnthropicSSETranslator) WithStopSequences(stops []string) *AnthropicSSETranslator {
	t.stopSequences = normalizeStopSequences(stops)
	t.stopMatcher = newStopSequenceMatcher(t.stopSequences)
	return t
}

func (t *AnthropicSSETranslator) emitDeltaIfOpen(delta gjson.Result) error {
	if !delta.Exists() || t.matchedStopSequence != "" {
		return nil
	}
	return t.emitDelta(delta)
}

func (t *AnthropicSSETranslator) appendText(content string) error {
	if t.matchedStopSequence != "" {
		return nil
	}
	if !t.stopMatcher.Active() {
		return t.emitVisibleText(content)
	}
	out, matched, hit := t.stopMatcher.Feed(content)
	if hit {
		return t.completeTextOnStopMatch(out, matched)
	}
	if out == "" {
		return nil
	}
	return t.emitVisibleText(out)
}

func (t *AnthropicSSETranslator) completeTextOnStopMatch(prefix, matched string) error {
	t.matchedStopSequence = matched
	if prefix != "" {
		if err := t.emitVisibleText(prefix); err != nil {
			return err
		}
	}
	if t.textOpen {
		if err := t.emitContentBlockStop(t.blockIdx - 1); err != nil {
			return err
		}
		t.textOpen = false
	}
	return nil
}

func (t *AnthropicSSETranslator) flushPendingStopText() error {
	if !t.stopMatcher.Active() || t.matchedStopSequence != "" {
		return nil
	}
	rem, matched, hit := t.stopMatcher.Flush()
	if hit {
		return t.completeTextOnStopMatch(rem, matched)
	}
	if rem == "" {
		return nil
	}
	return t.emitVisibleText(rem)
}

func (t *AnthropicSSETranslator) emitVisibleText(content string) error {
	if !t.textOpen && strings.TrimSpace(content) == "" {
		t.pendingText.WriteString(content)
		return nil
	}
	if t.thinkingOpen {
		if err := t.emitContentBlockStop(t.blockIdx - 1); err != nil {
			return err
		}
		t.thinkingOpen = false
	}
	if !t.textOpen {
		if err := t.emitContentBlockStartText(t.blockIdx); err != nil {
			return err
		}
		t.textOpen = true
		t.blockIdx++
	}
	if t.pendingText.Len() > 0 {
		content = t.pendingText.String() + content
		t.pendingText.Reset()
	}
	return t.emitContentBlockDeltaText(t.blockIdx-1, content)
}

func (t *AnthropicSSETranslator) finishToolBlocksIfUnstopped() error {
	if err := t.flushPendingStopText(); err != nil {
		return err
	}
	if t.matchedStopSequence != "" {
		return nil
	}
	return t.finishToolBlocks()
}

func (t *AnthropicSSETranslator) resolvedStopReason() string {
	if t.matchedStopSequence != "" {
		return "stop_sequence"
	}
	stopReason := openAIFinishToAnthropic(t.finishReason)
	if t.toolUseEmitted {
		return "tool_use"
	}
	if stopReason == "tool_use" {
		t.stopReasonDemoted = true
		return "end_turn"
	}
	return stopReason
}
