package translate

type heldSegment struct {
	thinking bool
	text     string
}

func (t *AnthropicSSETranslator) holdAfterToolUse(seg heldSegment) bool {
	if len(t.toolBlocks) == 0 {
		return false
	}
	t.heldOutput = append(t.heldOutput, seg)
	return true
}

func (t *AnthropicSSETranslator) closeTextOrThinkingBlock() error {
	if t.textOpen {
		t.textOpen = false
		return t.emitContentBlockStop(t.blockIdx - 1)
	}
	if t.thinkingOpen {
		t.thinkingOpen = false
		return t.emitContentBlockStop(t.blockIdx - 1)
	}
	return nil
}

func (t *AnthropicSSETranslator) finishContentBlocks() error {
	if err := t.closeTextOrThinkingBlock(); err != nil {
		return err
	}
	if err := t.finishToolBlocks(); err != nil {
		return err
	}
	held := t.heldOutput
	t.heldOutput = nil
	for _, seg := range held {
		emit := t.appendText
		if seg.thinking {
			emit = t.appendThinking
		}
		if err := emit(seg.text); err != nil {
			return err
		}
	}
	return t.closeTextOrThinkingBlock()
}
