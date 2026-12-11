package translate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const maxToolCallIDLen = 64

func clampOpenAIToolCallID(id string) string {
	if id == "" {
		return id
	}
	cleanID, _ := extractSignatureFromID(id)
	cleanID = sanitizeToolUseID(cleanID)
	if len(cleanID) <= maxToolCallIDLen {
		return cleanID
	}
	sum := sha256.Sum256([]byte(cleanID))
	return "tc_" + hex.EncodeToString(sum[:20])
}

func needsChatToolCallIDClamp(id string) bool {
	return len(id) > maxToolCallIDLen || strings.Contains(id, thoughtSignatureIDDelimiter)
}

func clampChatToolCallIDs(body []byte) ([]byte, error) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return body, nil
	}
	clampedMessages := make([]string, 0, len(messages.Array()))
	changed := false
	for i, msg := range messages.Array() {
		raw, msgChanged, err := clampChatMessageToolCallIDs(msg)
		if err != nil {
			return nil, fmt.Errorf("clamp chat tool call ids on message %d: %w", i, err)
		}
		changed = changed || msgChanged
		clampedMessages = append(clampedMessages, raw)
	}
	if !changed {
		return body, nil
	}
	return sjson.SetRawBytes(body, "messages", []byte("["+strings.Join(clampedMessages, ",")+"]"))
}

func clampChatMessageToolCallIDs(msg gjson.Result) (string, bool, error) {
	raw := msg.Raw
	changed := false
	var err error
	if id := msg.Get("tool_call_id").Str; needsChatToolCallIDClamp(id) {
		if raw, err = sjson.Set(raw, "tool_call_id", clampOpenAIToolCallID(id)); err != nil {
			return "", false, err
		}
		changed = true
	}
	calls := msg.Get("tool_calls").Array()
	clampedCalls := make([]string, len(calls))
	callsChanged := false
	for j, call := range calls {
		clampedCalls[j] = call.Raw
		id := call.Get("id").Str
		if !needsChatToolCallIDClamp(id) {
			continue
		}
		if clampedCalls[j], err = sjson.Set(call.Raw, "id", clampOpenAIToolCallID(id)); err != nil {
			return "", false, fmt.Errorf("call %d: %w", j, err)
		}
		callsChanged = true
	}
	if !callsChanged {
		return raw, changed, nil
	}
	raw, err = sjson.SetRaw(raw, "tool_calls", "["+strings.Join(clampedCalls, ",")+"]")
	return raw, true, err
}

func (e *RequestEnvelope) emitChatWithClampedToolCallIDs(ov EmitOverrides, model *objectModel) ([]byte, error) {
	body, err := applyOverridesWithModel(e.body, model, ov)
	if err != nil {
		return nil, err
	}
	return clampChatToolCallIDs(body)
}
