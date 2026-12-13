package translate

import "strings"

func (t *ResponsesWriter) appendText(s string) error {
	if err := t.ensureBadgeItem(); err != nil {
		return err
	}
	if item := t.textItem; item != nil && !item.closed && t.lifecycle.OutputPassed(item.outputIndex) {
		if strings.TrimSpace(s) == "" {
			return nil
		}
		if err := t.closeTextItem(); err != nil {
			return err
		}
	}
	if err := t.openTextItem(); err != nil {
		return err
	}
	if err := t.lifecycle.Output(t.textItem.outputIndex); err != nil {
		return err
	}

	t.textItem.text.WriteString(s)
	return t.emitTextDelta(t.textItem, s)
}

func (t *ResponsesWriter) closeTextItem() error {
	item := t.textItem
	if err := t.emitTextDone(item); err != nil {
		return err
	}
	if err := t.emitContentPartDone(item); err != nil {
		return err
	}
	if err := t.emitMessageItemDone(item); err != nil {
		return err
	}
	item.closed = true
	t.closedTextItems = append(t.closedTextItems, item)
	t.textItem = nil
	return nil
}
