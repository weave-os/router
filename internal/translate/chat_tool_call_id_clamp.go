package translate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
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
		raw := msg.Raw
		var err error
		if id := msg.Get("tool_call_id").Str; needsChatToolCallIDClamp(id) {
			if raw, err = sjson.Set(raw, "tool_call_id", clampOpenAIToolCallID(id)); err != nil {
				return nil, fmt.Errorf("clamp chat tool call id on message %d: %w", i, err)
			}
			changed = true
		}
		for j, call := range msg.Get("tool_calls").Array() {
			if id := call.Get("id").Str; needsChatToolCallIDClamp(id) {
				if raw, err = sjson.Set(raw, "tool_calls."+strconv.Itoa(j)+".id", clampOpenAIToolCallID(id)); err != nil {
					return nil, fmt.Errorf("clamp chat tool call id on message %d call %d: %w", i, j, err)
				}
				changed = true
			}
		}
		clampedMessages = append(clampedMessages, raw)
	}
	if !changed {
		return body, nil
	}
	return sjson.SetRawBytes(body, "messages", []byte("["+strings.Join(clampedMessages, ",")+"]"))
}

func (e *RequestEnvelope) emitChatWithClampedToolCallIDs(ov EmitOverrides) ([]byte, error) {
	body, err := e.emitSameFormat(ov)
	if err != nil {
		return nil, err
	}
	return clampChatToolCallIDs(body)
}
