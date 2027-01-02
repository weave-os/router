package translate

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"weave-os/router/internal/jsonpath"
)

func (e *RequestEnvelope) openAIChatEnvelopeFromGemini() (*RequestEnvelope, error) {
	body, err := geminiToOpenAIChatBody(e.body)
	if err != nil {
		return nil, fmt.Errorf("translate gemini request to openai chat: %w", err)
	}
	return &RequestEnvelope{body: body, format: FormatOpenAI, threadDiscriminator: e.threadDiscriminator}, nil
}

type geminiCallIDs struct {
	next   int
	byName map[string][]string
}

func (c *geminiCallIDs) open(call jsonpath.Result) string {
	id := call.Get("id").String()
	if id == "" {
		id = fmt.Sprintf("call_gemini_%d", c.next)
		c.next++
	}
	name := call.Get("name").String()
	c.byName[name] = append(c.byName[name], id)
	return id
}

func (c *geminiCallIDs) close(response jsonpath.Result) string {
	name := response.Get("name").String()
	pending := c.byName[name]
	if id := response.Get("id").String(); id != "" {
		for i, candidate := range pending {
			if candidate == id {
				c.byName[name] = append(pending[:i:i], pending[i+1:]...)
				break
			}
		}
		return id
	}
	if len(pending) == 0 {
		id := fmt.Sprintf("call_gemini_%d", c.next)
		c.next++
		return id
	}
	c.byName[name] = pending[1:]
	return pending[0]
}

var ErrGeminiCachedContentRequiresNative = errors.New("cachedContent requires a native Gemini provider")

func geminiToOpenAIChatBody(body []byte) ([]byte, error) {
	root := jsonpath.ParseBytes(body)
	if geminiCandidateCountRequiresNative(root) {
		return nil, fmt.Errorf("generationConfig.candidateCount requires a native Gemini provider")
	}
	if geminiReferencesCachedContent(root) {
		return nil, ErrGeminiCachedContentRequiresNative
	}
	out := map[string]any{"model": root.Get("model").String()}
	if root.Get("stream").Bool() {
		out["stream"] = true
		out["stream_options"] = map[string]any{"include_usage": true}
	}
	messages := make([]any, 0, len(root.Get("contents").Array())+1)
	if system := geminiSystemText(body); system != "" {
		messages = append(messages, map[string]any{"role": "system", "content": system})
	}
	calls := &geminiCallIDs{byName: make(map[string][]string)}
	root.Get("contents").ForEach(func(_, content jsonpath.Result) bool {
		if content.Get("role").String() == "model" {
			messages = append(messages, geminiModelTurnToOpenAI(content, calls)...)
			return true
		}
		messages = append(messages, geminiUserTurnToOpenAI(content, calls)...)
		return true
	})
	out["messages"] = messages
	callingConfig := geminiPartField(geminiPartField(root, "toolConfig", "tool_config"), "functionCallingConfig", "function_calling_config")
	if tools := geminiToolsToOpenAI(root.Get("tools"), geminiAllowedFunctionNames(callingConfig)); len(tools) > 0 {
		out["tools"] = tools
		if choice, ok := geminiToolChoiceToOpenAI(callingConfig); ok {
			out["tool_choice"] = choice
		}
	}
	geminiGenerationConfigToOpenAI(root.Get("generationConfig"), out)
	return json.Marshal(out)
}

type geminiToolResult struct {
	id      string
	content string
}

func geminiModelTurnToOpenAI(content jsonpath.Result, calls *geminiCallIDs) []any {
	var text strings.Builder
	var toolCalls []any
	var results []geminiToolResult
	issuedHere := map[string]bool{}
	content.Get("parts").ForEach(func(_, part jsonpath.Result) bool {
		if call, ok := geminiCallPart(part); ok {
			args := call.Get("args").Raw
			if args == "" || args == "null" {
				args = "{}"
			}
			id := calls.open(call)
			issuedHere[id] = true
			toolCalls = append(toolCalls, map[string]any{
				"id":       id,
				"type":     "function",
				"function": map[string]any{"name": call.Get("name").String(), "arguments": args},
			})
			return true
		}
		if response, ok := geminiResponsePart(part); ok {
			results = append(results, geminiToolResult{id: calls.close(response), content: response.Get("response").Raw})
			return true
		}
		if !part.Get("thought").Bool() {
			text.WriteString(part.Get("text").String())
		}
		return true
	})
	var earlier, here []any
	for _, result := range results {
		message := map[string]any{
			"role":         "tool",
			"tool_call_id": result.id,
			"content":      result.content,
		}
		if issuedHere[result.id] {
			here = append(here, message)
		} else {
			earlier = append(earlier, message)
		}
	}
	out := make([]any, 0, len(earlier)+len(here)+1)
	out = append(out, earlier...)
	if text.Len() > 0 || len(toolCalls) > 0 {
		msg := map[string]any{"role": "assistant", "content": text.String()}
		if len(toolCalls) > 0 {
			msg["tool_calls"] = toolCalls
		}
		out = append(out, msg)
	}
	return append(out, here...)
}

func geminiUserTurnToOpenAI(content jsonpath.Result, calls *geminiCallIDs) []any {
	var out []any
	var parts []any
	content.Get("parts").ForEach(func(_, part jsonpath.Result) bool {
		if response, ok := geminiResponsePart(part); ok {
			out = append(out, map[string]any{
				"role":         "tool",
				"tool_call_id": calls.close(response),
				"content":      response.Get("response").Raw,
			})
			return true
		}
		if url := geminiImageURL(part); url != "" {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}})
			return true
		}
		if text := part.Get("text"); text.Exists() {
			parts = append(parts, map[string]any{"type": "text", "text": text.String()})
		}
		return true
	})
	if len(parts) == 0 {
		return out
	}
	return append(out, map[string]any{"role": "user", "content": parts})
}

func geminiAllowedFunctionNames(config jsonpath.Result) map[string]bool {
	names := geminiPartField(config, "allowedFunctionNames", "allowed_function_names").Array()
	if len(names) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(names))
	for _, name := range names {
		allowed[name.String()] = true
	}
	return allowed
}

func geminiToolsToOpenAI(tools jsonpath.Result, allowed map[string]bool) []any {
	var out []any
	tools.ForEach(func(_, tool jsonpath.Result) bool {
		geminiPartField(tool, "functionDeclarations", "function_declarations").ForEach(func(_, decl jsonpath.Result) bool {
			if allowed != nil && !allowed[decl.Get("name").String()] {
				return true
			}
			params := geminiPartField(decl, "parametersJsonSchema", "parameters_json_schema")
			if !params.Exists() {
				params = decl.Get("parameters")
			}
			fn := map[string]any{"name": decl.Get("name").String(), "parameters": map[string]any{"type": "object", "properties": map[string]any{}}}
			if description := decl.Get("description").String(); description != "" {
				fn["description"] = description
			}
			if params.IsObject() {
				fn["parameters"] = lowerGeminiSchemaTypes(params.Value())
			}
			out = append(out, map[string]any{"type": "function", "function": fn})
			return true
		})
		return true
	})
	return out
}

var (
	geminiSchemaLiteralKeys    = map[string]bool{"enum": true, "const": true, "default": true, "example": true, "examples": true}
	geminiSchemaMapKeys        = map[string]bool{"properties": true, "patternProperties": true, "$defs": true, "definitions": true}
	geminiProtoInt64StringKeys = map[string]bool{"minItems": true, "maxItems": true, "minLength": true, "maxLength": true, "minProperties": true, "maxProperties": true}
)

func lowerGeminiSchemaTypes(node any) any {
	switch typed := node.(type) {
	case map[string]any:
		for key, value := range typed {
			switch {
			case geminiSchemaLiteralKeys[key]:
			case geminiSchemaMapKeys[key]:
				if properties, ok := value.(map[string]any); ok {
					for name, schema := range properties {
						properties[name] = lowerGeminiSchemaTypes(schema)
					}
				}
			case key == "type":
				if s, ok := value.(string); ok {
					typed[key] = strings.ToLower(s)
				}
			case geminiProtoInt64StringKeys[key]:
				typed[key] = geminiProtoInt64(value)
			default:
				typed[key] = lowerGeminiSchemaTypes(value)
			}
		}
	case []any:
		for i, value := range typed {
			typed[i] = lowerGeminiSchemaTypes(value)
		}
	}
	return node
}

func geminiProtoInt64(value any) any {
	s, ok := value.(string)
	if !ok {
		return value
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	return value
}

func geminiToolChoiceToOpenAI(config jsonpath.Result) (any, bool) {
	switch strings.ToUpper(config.Get("mode").String()) {
	case "ANY":
		if names := geminiPartField(config, "allowedFunctionNames", "allowed_function_names").Array(); len(names) == 1 {
			return map[string]any{"type": "function", "function": map[string]any{"name": names[0].String()}}, true
		}
		return "required", true
	case "VALIDATED":
		return "auto", true
	case "NONE":
		return "none", true
	case "AUTO":
		return "auto", true
	default:
		return nil, false
	}
}

func geminiGenerationConfigToOpenAI(config jsonpath.Result, out map[string]any) {
	if v := config.Get("maxOutputTokens"); v.Exists() {
		out["max_tokens"] = v.Int()
	}
	if v := config.Get("temperature"); v.Exists() {
		out["temperature"] = v.Float()
	}
	if v := config.Get("topP"); v.Exists() {
		out["top_p"] = v.Float()
	}
	if stops := config.Get("stopSequences").Array(); len(stops) > 0 {
		values := make([]string, 0, len(stops))
		for _, stop := range stops {
			values = append(values, stop.String())
		}
		out["stop"] = values
	}
	if effort := geminiThinkingEffort(config.Get("thinkingConfig")); effort != "" {
		out["reasoning_effort"] = effort
	}
}

func geminiThinkingEffort(thinking jsonpath.Result) string {
	if level := thinking.Get("thinkingLevel").String(); level != "" {
		return strings.ToLower(level)
	}
	budget := thinking.Get("thinkingBudget")
	switch {
	case !budget.Exists() || budget.Int() < 0:
		return ""
	case budget.Int() == 0:
		return "none"
	case budget.Int() <= 2048:
		return "low"
	case budget.Int() <= 16384:
		return "medium"
	default:
		return "high"
	}
}

func geminiImageURL(part jsonpath.Result) string {
	if inline := geminiPartField(part, "inlineData", "inline_data"); inline.Exists() {
		return "data:" + geminiPartField(inline, "mimeType", "mime_type").String() + ";base64," + inline.Get("data").String()
	}
	return geminiPartField(geminiPartField(part, "fileData", "file_data"), "fileUri", "file_uri").String()
}

func geminiPartField(part jsonpath.Result, camel, snake string) jsonpath.Result {
	if field := part.Get(camel); field.Exists() {
		return field
	}
	return part.Get(snake)
}
