package translate

import (
	"encoding/json"
	"fmt"
	"strings"

	"weave-os/router/internal/jsonpath"
)

func rewriteMessageBlocksArray(
	messages jsonpath.Result,
	needsRewrite func(block jsonpath.Result) bool,
	rewrite func(blockRaw string) (string, error),
) (string, bool, error) {
	anyChanged := false
	droppedMessage := false
	var msgRaws []string
	var walkErr error

	messages.ForEach(func(_, msg jsonpath.Result) bool {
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
	msg jsonpath.Result,
	needsRewrite func(block jsonpath.Result) bool,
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
	newMsg, err := jsonpath.SetRaw(msg.Raw, "content", "["+strings.Join(kept, ",")+"]")
	if err != nil {
		return "", false, false, fmt.Errorf("replace content in message: %w", err)
	}
	return newMsg, true, false, nil
}

func anyBlockNeedsRewrite(content jsonpath.Result, needsRewrite func(block jsonpath.Result) bool) bool {
	found := false
	content.ForEach(func(_, block jsonpath.Result) bool {
		if needsRewrite(block) {
			found = true
			return false
		}
		return true
	})
	return found
}

func rewriteContentBlocks(
	content jsonpath.Result,
	needsRewrite func(block jsonpath.Result) bool,
	rewrite func(blockRaw string) (string, error),
) ([]string, error) {
	var kept []string
	var walkErr error
	content.ForEach(func(_, block jsonpath.Result) bool {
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

func listOnly(value jsonpath.Result) jsonpath.Result {
	if value.IsArray() {
		return value
	}
	return jsonpath.Result{}
}

func rewriteMessageBlocks(
	body []byte,
	needsRewrite func(block jsonpath.Result) bool,
	rewrite func(blockRaw string) (string, error),
) ([]byte, error) {
	messages := jsonpath.BorrowBytes(body, "messages")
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
	return jsonpath.SetRawBytes(body, "messages", []byte(raw))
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
	r := jsonpath.GetBytes(body, key)
	if !r.Exists() || r.Type != jsonpath.Number {
		return body
	}
	if r.Num <= float64(maxVal) {
		return body
	}
	out, err := jsonpath.SetBytes(body, key, maxVal)
	if err != nil {
		return body
	}
	return out
}

func sanitizeAnthropicToolSchemasRaw(tools jsonpath.Result) (string, bool, error) {
	if !tools.Exists() || !tools.IsArray() || tools.Get("#").Int() == 0 {
		return "", false, nil
	}
	raw, err := cachedToolsFragment("anthropic-anthropic", tools.Raw, func(tools jsonpath.Result) ([]byte, error) {
		return json.Marshal(sanitizeAnthropicTools(tools.Value()))
	})
	if err != nil {
		return "", false, err
	}
	return string(raw), true, nil
}
