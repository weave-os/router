package translate

func (t *AnthropicSSETranslator) processOpenAISSEBuffer() error {
	for t.failure == nil {
		event, n := t.scanner.Next(t.buf.Bytes())
		if n == 0 {
			break
		}
		if err := t.translateOpenAIEvent(event); err != nil {
			t.noteTranslationFailure(err)
			break
		}
		t.buf.Next(n)
	}
	return t.failure
}

func (t *AnthropicSSETranslator) processFinalOpenAISSETail() error {
	if t.buf.Len() == 0 {
		return nil
	}
	event := append([]byte(nil), t.buf.Bytes()...)
	t.buf.Reset()
	t.scanner.Reset()
	return t.translateOpenAIEvent(event)
}

func (t *AnthropicSSETranslator) noteTranslationFailure(err error) {
	t.failure = err
	t.buf.Reset()
	t.scanner.Reset()
}

func (t *AnthropicSSETranslator) failedOrClosed() (bool, error) {
	if t.closed {
		return true, nil
	}
	if t.failure == nil {
		return false, nil
	}
	if t.lifecycle.OutputStarted() {
		if emitErr := t.emitIncompleteErrorEvent(); emitErr != nil {
			return true, emitErr
		}
	}
	t.closed = true
	return true, t.failure
}
