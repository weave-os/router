package translate

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func rewriteMessageBlocksArray(
	messages gjson.Result,
	needsRewrite func(block gjson.Result) bool,
	rewrite func(blockRaw string) (string, error),
) (string, bool, error) {
	anyChanged := false
	droppedMessage := false
	var msgRaws []string
	var walkErr error

	messages.ForEach(func(_, msg gjson.Result) bool {
		raw, changed, dropped, err := rewriteMessageBlock(msg, needsRewrite, rewrite)
		if err != nil {
			walkErr = err
			return false
		}
		if changed {
			anyChanged = true
		}
		if dropped {
			droppedMessage = true
			return true
		}
		msgRaws = append(msgRaws, raw)
		return true
	})

	if walkErr != nil {
		return "", false, walkErr
	}
	if !anyChanged {
		return "", false, nil
	}
	if droppedMessage {
		msgRaws, _ = placeAnthropicSystemMessages(msgRaws)
	}
	return "[" + strings.Join(msgRaws, ",") + "]", true, nil
}

func rewriteMessageBlock(
	msg gjson.Result,
	needsRewrite func(block gjson.Result) bool,
	rewrite func(blockRaw string) (string, error),
) (string, bool, bool, error) {
	content := msg.Get("content")
	if !content.Exists() || !content.IsArray() {
		return msg.Raw, false, false, nil
	}
	if !anyBlockNeedsRewrite(content, needsRewrite) {
		return msg.Raw, false, false, nil
	}
	kept, err := rewriteContentBlocks(content, needsRewrite, rewrite)
	if err != nil {
		return "", false, false, err
	}
	if len(kept) == 0 {
		return "", true, true, nil
	}
	newMsg, err := sjson.SetRaw(msg.Raw, "content", "["+strings.Join(kept, ",")+"]")
	if err != nil {
		return "", false, false, fmt.Errorf("replace content in message: %w", err)
	}
	return newMsg, true, false, nil
}

func anyBlockNeedsRewrite(content gjson.Result, needsRewrite func(block gjson.Result) bool) bool {
	found := false
	content.ForEach(func(_, block gjson.Result) bool {
		if needsRewrite(block) {
			found = true
			return false
		}
		return true
	})
	return found
}

func rewriteContentBlocks(
	content gjson.Result,
	needsRewrite func(block gjson.Result) bool,
	rewrite func(blockRaw string) (string, error),
) ([]string, error) {
	var kept []string
	var walkErr error
	content.ForEach(func(_, block gjson.Result) bool {
		raw := block.Raw
		if needsRewrite(block) {
			var err error
			raw, err = rewrite(raw)
			if err != nil {
				walkErr = err
				return false
			}
		}
		if raw != "" {
			kept = append(kept, raw)
		}
		return true
	})
	return kept, walkErr
}

func listOnly(value gjson.Result) gjson.Result {
	if value.IsArray() {
		return value
	}
	return gjson.Result{}
}

func rewriteMessageBlocks(
	body []byte,
	needsRewrite func(block gjson.Result) bool,
	rewrite func(blockRaw string) (string, error),
) ([]byte, error) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.Exists() || !messages.IsArray() {
		return body, nil
	}
	raw, changed, err := rewriteMessageBlocksArray(messages, needsRewrite, rewrite)
	if err != nil {
		return nil, err
	}
	if !changed {
		return body, nil
	}
	return sjson.SetRawBytes(body, "messages", []byte(raw))
}

func stripThinkingBlocksBytes(body []byte) ([]byte, error) {
	return rewriteMessageBlocks(body, isThinkingBlock, dropMatchedBlock)
}

func stripUnsignedThinkingBlocksBytes(body []byte) ([]byte, error) {
	return rewriteMessageBlocks(body, isUnsignedThinkingBlock, dropMatchedBlock)
}

func stripForeignSignedThinkingBlocksBytes(body []byte) ([]byte, error) {
	return rewriteMessageBlocks(body, isForeignSignedThinkingBlock, dropMatchedBlock)
}

func sanitizeToolUseIDsBytes(body []byte) ([]byte, error) {
	return rewriteMessageBlocks(body, blockNeedsToolUseIDSanitize, sanitizeBlockToolUseID)
}

func stripThoughtSignatureBytes(body []byte) ([]byte, error) {
	return rewriteMessageBlocks(body, hasThoughtSignature, deleteThoughtSignature)
}

func clampFieldBytes(body []byte, key string, maxVal int64) []byte {
	r := gjson.GetBytes(body, key)
	if !r.Exists() || r.Type != gjson.Number {
		return body
	}
	if r.Num <= float64(maxVal) {
		return body
	}
	out, err := sjson.SetBytes(body, key, maxVal)
	if err != nil {
		return body
	}
	return out
}

func sanitizeAnthropicToolSchemasRaw(tools gjson.Result) (string, bool, error) {
	if !tools.Exists() || !tools.IsArray() || tools.Get("#").Int() == 0 {
		return "", false, nil
	}
	raw, err := cachedToolsFragment("anthropic-anthropic", tools.Raw, func(tools gjson.Result) ([]byte, error) {
		return json.Marshal(sanitizeAnthropicTools(tools.Value()))
	})
	if err != nil {
		return "", false, err
	}
	return string(raw), true, nil
}
