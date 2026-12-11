package dispatch

import (
	"bytes"
	"strconv"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/sse"
)

func (o *StreamTerminalObserver) writeOpenAIChat(p []byte) (int, error) {
	o.state.NoteWrite(p)
	o.buf.Write(p)
	for {
		event, n := o.framing.Next(o.buf.Bytes())
		if n == 0 {
			break
		}
		record := o.buf.Bytes()[:n]
		out := o.observeAndNormalizeChatRecord(event, record)
		if _, err := o.inner.Write(out); err != nil {
			o.buf.Next(n)
			return 0, err
		}
		o.buf.Next(n)
	}
	return len(p), nil
}

func (o *StreamTerminalObserver) flushOpenAIChatTail() error {
	if o.buf.Len() == 0 {
		return nil
	}
	rest := append([]byte(nil), o.buf.Bytes()...)
	o.buf.Reset()
	o.framing.Reset()
	out := rest
	eventType, payload := sse.ParseEvent(rest)
	if ingress.CompleteTailPayload(payload) {
		out = o.observeAndNormalizeChatRecord(rest, rest)
	} else {
		o.state.NoteFrame(rest, eventType, payload)
	}
	_, err := o.inner.Write(out)
	return err
}

func (o *StreamTerminalObserver) observeAndNormalizeChatRecord(event, record []byte) []byte {
	eventType, payload := sse.ParseEvent(event)
	o.state.NoteFrame(event, eventType, payload)
	if len(payload) == 0 {
		return record
	}
	if string(bytes.TrimSpace(payload)) == ingress.OpenAIChatDoneSentinel {
		o.state.MarkEnded()
		return record
	}
	o.state.MarkStarted()
	if upstreamErr := gjson.GetBytes(payload, "error"); upstreamErr.Exists() && upstreamErr.Type != gjson.Null {
		o.state.MarkEnded()
		return record
	}
	normalized := o.normalizeAndObserveChatChoices(payload)
	if bytes.Equal(normalized, payload) {
		return record
	}
	return bytes.Replace(record, payload, normalized, 1)
}

func (o *StreamTerminalObserver) normalizeAndObserveChatChoices(payload []byte) []byte {
	choices := gjson.GetBytes(payload, "choices")
	if !choices.IsArray() {
		return payload
	}
	out := payload
	var arrayPos int
	choices.ForEach(func(_, choice gjson.Result) bool {
		pos := arrayPos
		arrayPos++
		out = o.observeSingleChatChoice(out, pos, choice)
		return true
	})
	return out
}

func (o *StreamTerminalObserver) observeSingleChatChoice(payload []byte, pos int, choice gjson.Result) []byte {
	index := choice.Get("index").Int()
	finish := choice.Get("finish_reason")
	if finish.Type == gjson.String && finish.Str != "" {
		if _, alreadyFinished := o.finishedChoices[index]; alreadyFinished {
			if !openAIChatChoiceHasOutput(choice) {
				if updated, err := sjson.SetRawBytes(payload, "choices."+strconv.Itoa(pos)+".finish_reason", []byte("null")); err == nil {
					return updated
				}
			}
			return payload
		}
		if o.finishedChoices == nil {
			o.finishedChoices = make(map[int64]struct{})
		}
		o.finishedChoices[index] = struct{}{}
		delete(o.openChoices, index)
		return payload
	}
	if _, finished := o.finishedChoices[index]; !finished {
		if o.openChoices == nil {
			o.openChoices = make(map[int64]struct{})
		}
		o.openChoices[index] = struct{}{}
	}
	return payload
}

func openAIChatChoiceHasOutput(choice gjson.Result) bool {
	delta := choice.Get("delta")
	if !delta.Exists() {
		return false
	}
	if delta.Get("content").Str != "" || delta.Get("reasoning").Str != "" || delta.Get("reasoning_content").Str != "" {
		return true
	}
	if delta.Get("refusal").Str != "" {
		return true
	}
	toolCalls := delta.Get("tool_calls")
	return toolCalls.IsArray() && len(toolCalls.Array()) > 0
}
