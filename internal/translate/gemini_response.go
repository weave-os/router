package translate

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"weave-os/router/internal/usage"

	"github.com/tidwall/gjson"
)

func GeminiToOpenAIResponse(body []byte, requestModel string) ([]byte, error) {
	return geminiToOpenAIResponse(body, requestModel, usage.ParseGemini(gjson.GetBytes(body, "usageMetadata")))
}

func geminiToOpenAIResponse(body []byte, requestModel string, facts usage.Facts) ([]byte, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("unmarshal gemini response: invalid JSON")
	}
	jw := newJSONWriter()
	jw.Obj()
	jw.Key("id")
	jw.Str(generateChatCmplID())
	jw.Key("object")
	jw.Str("chat.completion")
	jw.Key("created")
	jw.Int(time.Now().Unix())
	jw.Key("model")
	jw.Str(requestModel)
	jw.Key("choices")
	jw.Arr()
	jw.Obj()
	jw.Key("index")
	jw.Int(0)
	jw.Key("message")
	hasToolCalls, _ := writeOpenAIMessageFromGemini(jw, gjson.GetBytes(body, "candidates.0"))
	finishReason := mapGeminiFinishReason(gjson.GetBytes(body, "candidates.0.finishReason").String(), hasToolCalls)
	jw.Key("finish_reason")
	jw.Str(finishReason)
	jw.EndObj()
	jw.EndArr()
	jw.Key("usage")
	writeChatUsage(jw, facts)
	jw.EndObj()
	return jw.Bytes(), nil
}

type geminiResponseToolCall struct {
	id   string
	name string
	args string
}

func geminiCallID(fc gjson.Result) string {
	if id := fc.Get("id").String(); id != "" {
		return id
	}
	return generateToolCallID()
}

func geminiCallArgs(fc gjson.Result) string {
	if args := fc.Get("args").Raw; args != "" && args != "null" {
		return args
	}
	return "{}"
}

func geminiTextParts(parts gjson.Result) (texts, thoughts []string, firstTextSig string) {
	parts.ForEach(func(_, part gjson.Result) bool {
		text := part.Get("text").String()
		if part.Get("functionCall").Exists() || text == "" {
			return true
		}
		if part.Get("thought").Bool() {
			thoughts = append(thoughts, text)
		} else {
			texts = append(texts, text)
		}
		if firstTextSig == "" {
			firstTextSig = part.Get("thoughtSignature").String()
		}
		return true
	})
	return texts, thoughts, firstTextSig
}

func geminiResponseToolCalls(parts gjson.Result) []geminiResponseToolCall {
	var inheritedSig string
	parts.ForEach(func(_, part gjson.Result) bool {
		inheritedSig = part.Get("thoughtSignature").String()
		return inheritedSig == ""
	})

	var toolCalls []geminiResponseToolCall
	ledger := NewToolCallLedger()
	sourceIndex := 0
	parts.ForEach(func(_, part gjson.Result) bool {
		fc := part.Get("functionCall")
		if !fc.Exists() {
			return true
		}
		sig := part.Get("thoughtSignature").String()
		if sig == "" {
			sig = inheritedSig
		}
		call := ledger.Close(sourceIndex, geminiCallID(fc), fc.Get("name").String(), geminiCallArgs(fc)).Accept(nil)
		sourceIndex++
		if call.Suppression != ToolCallNotSuppressed {
			return true
		}
		toolCalls = append(toolCalls, geminiResponseToolCall{id: embedSignatureInID(call.ID, sig), name: call.Name, args: call.Arguments})
		return true
	})
	return toolCalls
}

func writeOpenAIMessageFromGemini(jw *jsonWriter, candidate gjson.Result) (hasToolCalls bool, leadingSig string) {
	parts := candidate.Get("content.parts")

	texts, thoughts, firstTextSig := geminiTextParts(parts)
	toolCalls := geminiResponseToolCalls(parts)

	hasToolCalls = len(toolCalls) > 0
	if !hasToolCalls {
		leadingSig = firstTextSig
	}

	jw.Obj()
	jw.Key("role")
	jw.Str("assistant")
	jw.Key("content")
	if text := strings.Join(texts, ""); text != "" {
		jw.Str(text)
	} else {
		jw.Null()
	}
	if reasoning := strings.Join(thoughts, ""); reasoning != "" {
		jw.Key("reasoning_content")
		jw.Str(reasoning)
	}
	if hasToolCalls {
		jw.Key("tool_calls")
		jw.Arr()
		for _, tc := range toolCalls {
			jw.Obj()
			jw.Key("id")
			jw.Str(tc.id)
			jw.Key("type")
			jw.Str("function")
			jw.Key("function")
			jw.Obj()
			jw.Key("name")
			jw.Str(tc.name)
			jw.Key("arguments")
			jw.Str(tc.args)
			jw.EndObj()
			jw.EndObj()
		}
		jw.EndArr()
	} else if leadingSig != "" {
		jw.Key("thought_signature")
		jw.Str(leadingSig)
	}
	jw.EndObj()

	return hasToolCalls, leadingSig
}

func GeminiToOpenAIError(body []byte) []byte {
	code := gjson.GetBytes(body, "error.code")
	msg := gjson.GetBytes(body, "error.message").String()
	status := gjson.GetBytes(body, "error.status").String()
	if msg == "" && status == "" {
		return body
	}
	jw := newJSONWriter()
	jw.Obj()
	jw.Key("error")
	jw.Obj()
	jw.Key("message")
	jw.Str(msg)
	jw.Key("type")
	jw.Str(strings.ToLower(status))
	jw.Key("param")
	jw.Null()
	jw.Key("code")
	jw.Int(code.Int())
	jw.EndObj()
	jw.EndObj()
	return jw.Bytes()
}

func mapGeminiFinishReason(reason string, hasToolCalls bool) string {
	switch reason {
	case "STOP":
		if hasToolCalls {
			return "tool_calls"
		}
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "OTHER", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
		return "content_filter"
	case "":
		return "stop"
	default:
		return "stop"
	}
}

func generateChatCmplID() string {
	return "chatcmpl-" + randomHex(8)
}

func generateToolCallID() string {
	return "call_" + randomHex(4)
}

func generateAnthropicMsgID() string {
	return "msg_" + randomHex(8)
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(buf)
}
