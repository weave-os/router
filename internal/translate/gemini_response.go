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

func writeOpenAIMessageFromGemini(jw *jsonWriter, candidate gjson.Result) (hasToolCalls bool, leadingSig string) {
	parts := candidate.Get("content.parts")

	var texts []string
	var firstTextSig string
	type toolCallEntry struct {
		id   string
		name string
		args string
	}
	var toolCalls []toolCallEntry
	ledger := NewToolCallLedger()
	sourceIndex := 0

	var inheritedSig string
	parts.ForEach(func(_, part gjson.Result) bool {
		if sig := part.Get("thoughtSignature").String(); sig != "" {
			inheritedSig = sig
			return false
		}
		return true
	})
	parts.ForEach(func(_, part gjson.Result) bool {
		if fc := part.Get("functionCall"); fc.Exists() {
			name := fc.Get("name").String()
			args := fc.Get("args").Raw
			if args == "" || args == "null" {
				args = "{}"
			}
			sig := part.Get("thoughtSignature").String()
			if sig == "" {
				sig = inheritedSig
			}
			call := ledger.Close(sourceIndex, generateToolCallID(), name, args).Accept(nil)
			sourceIndex++
			if call.Suppression != ToolCallNotSuppressed {
				return true
			}
			id := embedSignatureInID(call.ID, sig)
			toolCalls = append(toolCalls, toolCallEntry{id: id, name: call.Name, args: call.Arguments})
			return true
		}
		if t := part.Get("text").String(); t != "" {
			texts = append(texts, t)
			if firstTextSig == "" {
				if sig := part.Get("thoughtSignature").String(); sig != "" {
					firstTextSig = sig
				}
			}
		}
		return true
	})

	hasToolCalls = len(toolCalls) > 0
	if !hasToolCalls {
		leadingSig = firstTextSig
	}

	jw.Obj()
	jw.Key("role")
	jw.Str("assistant")
	jw.Key("content")
	text := strings.Join(texts, "")
	if text != "" {
		jw.Str(text)
	} else {
		jw.Null()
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

func GeminiToAnthropicError(body []byte) []byte {
	errorObject := extractUpstreamErrorObject(body)
	if !errorObject.Exists() {
		return body
	}
	if trimmedStringField(errorObject, "type") != "" {
		return body
	}
	status := trimmedStringField(errorObject, "status")
	message := trimmedStringField(errorObject, "message")
	codeResult := errorObject.Get("code")
	hasHTTPCode := codeResult.Type == gjson.Number && codeResult.Int() >= 400
	if status == "" && !hasHTTPCode {
		return body
	}
	if message == "" {
		message = status
	}
	return writeAnthropicErrorJSON(geminiErrorToAnthropicType(status, codeResult), message)
}

func extractUpstreamErrorObject(body []byte) gjson.Result {
	if errorObject := gjson.GetBytes(body, "error"); errorObject.IsObject() {
		return errorObject
	}
	if errorObject := gjson.GetBytes(body, "0.error"); errorObject.IsObject() {
		return errorObject
	}
	return gjson.Result{}
}

func trimmedStringField(object gjson.Result, field string) string {
	value := object.Get(field)
	if value.Type != gjson.String {
		return ""
	}
	return strings.TrimSpace(value.String())
}

func geminiErrorToAnthropicType(status string, codeResult gjson.Result) string {
	if status != "" {
		return mapGeminiStatusToAnthropicErrorType(status)
	}
	if codeResult.Type == gjson.Number && codeResult.Int() >= 400 {
		return anthropicErrorTypeForHTTPCode(int(codeResult.Int()))
	}
	return "api_error"
}

func mapGeminiStatusToAnthropicErrorType(status string) string {
	switch strings.ToUpper(status) {
	case "INVALID_ARGUMENT", "FAILED_PRECONDITION", "OUT_OF_RANGE":
		return "invalid_request_error"
	case "UNAUTHENTICATED":
		return "authentication_error"
	case "PERMISSION_DENIED":
		return "permission_error"
	case "NOT_FOUND":
		return "not_found_error"
	case "RESOURCE_EXHAUSTED":
		return "rate_limit_error"
	case "UNAVAILABLE":
		return "overloaded_error"
	default:
		return "api_error"
	}
}

func anthropicErrorTypeForHTTPCode(code int) string {
	switch code {
	case 400:
		return "invalid_request_error"
	case 401:
		return "authentication_error"
	case 403:
		return "permission_error"
	case 404:
		return "not_found_error"
	case 429:
		return "rate_limit_error"
	case 503, 529:
		return "overloaded_error"
	default:
		return "api_error"
	}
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
