package translate

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate/toolcheck"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var ErrNotJSONObject = errors.New("request body must be a JSON object")

type Format int

const (
	FormatOpenAI Format = iota
	FormatAnthropic
	FormatGemini
	FormatOpenAIResponses
)

type RequestEnvelope struct {
	body   []byte
	format Format

	threadDiscriminator *string

	stats atomic.Pointer[bodyStats]
}

func (e *RequestEnvelope) Clone() *RequestEnvelope {
	if e == nil {
		return nil
	}
	clone := &RequestEnvelope{body: append([]byte(nil), e.body...), format: e.format, threadDiscriminator: e.threadDiscriminator}
	clone.stats.Store(e.stats.Load())
	return clone
}

func (e *RequestEnvelope) setBody(body []byte) {
	e.body = body
	e.stats.Store(nil)
}

func ParseOpenAI(body []byte) (*RequestEnvelope, error) {
	if err := validateJSONObject(body); err != nil {
		return nil, err
	}
	return &RequestEnvelope{body: body, format: FormatOpenAI}, nil
}

func ParseAnthropic(body []byte) (*RequestEnvelope, error) {
	if err := validateJSONObject(body); err != nil {
		return nil, err
	}
	return &RequestEnvelope{body: body, format: FormatAnthropic}, nil
}

func ParseGemini(body []byte) (*RequestEnvelope, error) {
	if err := validateJSONObject(body); err != nil {
		return nil, err
	}
	return &RequestEnvelope{body: body, format: FormatGemini}, nil
}

func (e *RequestEnvelope) SourceFormat() Format { return e.format }

func (e *RequestEnvelope) Stream() bool {
	r := gjson.GetBytes(e.body, "stream")
	if r.Type == gjson.Number {
		return false
	}
	return r.Bool()
}

func (e *RequestEnvelope) Model() string {
	return gjson.GetBytes(e.body, "model").String()
}

func (e *RequestEnvelope) MetadataUserID() string {
	return gjson.GetBytes(e.body, "metadata.user_id").String()
}

func (e *RequestEnvelope) ClientSessionID() string {
	switch e.format {
	case FormatAnthropic:
		return requestcontext.BodySessionID(e.body, requestcontext.ConversationAnthropic)
	case FormatGemini:
		return requestcontext.BodySessionID(e.body, requestcontext.ConversationGemini)
	case FormatOpenAI:
		return requestcontext.BodySessionID(e.body, requestcontext.ConversationChat)
	case FormatOpenAIResponses:
	}
	return ""
}

func (e *RequestEnvelope) SystemText() string {
	switch e.format {
	case FormatAnthropic:
		return systemTextGJSON(gjson.GetBytes(e.body, "system"))
	case FormatOpenAI:
		return openAISystemText(e.body)
	case FormatGemini:
		return geminiSystemText(e.body)
	default:
		return ""
	}
}

func (e *RequestEnvelope) SystemBlocks() []string {
	if e.format == FormatAnthropic {
		return anthropicSystemTexts(gjson.GetBytes(e.body, "system"))
	}
	if text := e.SystemText(); text != "" {
		return []string{text}
	}
	return nil
}

type LastUserMessageInfo struct {
	HasText         bool
	HasToolResult   bool
	ToolResultCount int
	Text            string

	ToolResultBytes int
}

func (e *RequestEnvelope) LastUserMessage() LastUserMessageInfo {
	switch e.format {
	case FormatAnthropic:
		return anthropicLastUserMessage(e.body)
	case FormatOpenAI:
		return openAILastUserMessage(e.body)
	case FormatGemini:
		return geminiLastUserMessage(e.body)
	default:
		return LastUserMessageInfo{}
	}
}

func (e *RequestEnvelope) FirstUserMessageText() string {
	if e.format == FormatGemini {
		return geminiFirstUserMessageText(e.body)
	}
	first := gjson.GetBytes(e.body, "messages.0")
	if !first.Exists() {
		return ""
	}
	if first.Get("role").String() != "user" {
		return ""
	}
	content := first.Get("content")
	switch e.format {
	case FormatAnthropic:
		return userPromptTextGJSON(content)
	case FormatOpenAI:
		return openAIContentTextGJSON(content)
	default:
		return ""
	}
}

func (e *RequestEnvelope) ThreadDiscriminatorText() string {
	if e.threadDiscriminator != nil {
		return *e.threadDiscriminator
	}
	return e.FirstUserMessageText()
}

func (e *RequestEnvelope) captureThreadDiscriminator() {
	if e.threadDiscriminator != nil {
		return
	}
	text := e.FirstUserMessageText()
	e.threadDiscriminator = &text
}

func (e *RequestEnvelope) HasTools() bool {
	r := gjson.GetBytes(e.body, "tools.#")
	return r.Int() > 0
}

func (e *RequestEnvelope) ToolValidator() *toolcheck.Validator {
	tools := gjson.GetBytes(e.body, "tools")
	if !tools.IsArray() {
		return nil
	}
	switch e.format {
	case FormatAnthropic:
		return toolcheck.CompileCached([]byte(tools.Raw))
	case FormatOpenAI:
		return toolcheck.CompileCached(anthropicToolShapeFromOpenAI(tools))
	default:
		return nil
	}
}

func anthropicToolShapeFromOpenAI(tools gjson.Result) []byte {
	jw := newJSONWriter()
	jw.Arr()
	tools.ForEach(func(_, tool gjson.Result) bool {
		fn := tool.Get("function")
		if !fn.Exists() {
			return true
		}
		jw.Obj()
		jw.Key("name")
		jw.Str(fn.Get("name").String())
		if schema := fn.Get("parameters"); schema.Exists() {
			jw.Key("input_schema")
			jw.Raw(schema.Raw)
		}
		jw.EndObj()
		return true
	})
	jw.EndArr()
	return jw.Bytes()
}

func (e *RequestEnvelope) ImageCount() int {
	return e.bodyStats().imageTotalCount
}

func (e *RequestEnvelope) HasImages() bool {
	return e.ImageCount() > 0
}

func (e *RequestEnvelope) RequestsTitleSchema() bool {
	return requestRootRequestsTitleSchema(gjson.ParseBytes(e.body), e.format)
}

func requestRootRequestsTitleSchema(root gjson.Result, format Format) bool {
	switch format {
	case FormatAnthropic:
		formatNode := root.Get("output_config.format")
		return formatNode.Get("type").String() == "json_schema" &&
			formatNode.Get("schema.properties.title.type").String() == "string"
	case FormatOpenAI:

		if formatNode := root.Get("response_format"); formatNode.Exists() {
			return formatNode.Get("type").String() == "json_schema" &&
				formatNode.Get("json_schema.schema.properties.title.type").String() == "string"
		}
		formatNode := root.Get("text.format")
		return formatNode.Get("type").String() == "json_schema" &&
			formatNode.Get("schema.properties.title.type").String() == "string"
	default:
		return false
	}
}

func requestRootRequestsCodexTitleSchema(root gjson.Result) bool {
	formatNode := root.Get("text.format")
	if formatNode.Get("type").String() != "json_schema" {
		return false
	}
	schema := formatNode.Get("schema")
	if schema.Get("type").String() != "object" {
		return false
	}
	properties := schema.Get("properties")
	if !properties.IsObject() || len(properties.Map()) != 1 ||
		properties.Get("title.type").String() != "string" {
		return false
	}
	required := schema.Get("required")
	if !required.IsArray() {
		return false
	}
	requiredItems := required.Array()
	if len(requiredItems) != 1 || requiredItems[0].String() != "title" {
		return false
	}
	additionalProperties := schema.Get("additionalProperties")
	return additionalProperties.Exists() && additionalProperties.Type == gjson.False
}

const (
	codexTitlePromptMarker          = "you are generating a short conversation title."
	codexDirectResponsePromptMarker = "respond directly to the user's prompt"
	codexThreadTitleSource          = "thread_title"
)

func requestRootCodexTurnIsThreadTitle(root gjson.Result) bool {
	metadata := root.Get("client_metadata.x-codex-turn-metadata")
	if metadata.Type != gjson.String || !gjson.Valid(metadata.Str) {
		return false
	}
	turn := gjson.Parse(metadata.Str)
	return turn.Get("thread_source").Str == codexThreadTitleSource ||
		turn.Get("turn_trigger").Str == codexThreadTitleSource
}

func requestRootRequestsCodexTitle(root gjson.Result) bool {
	if requestRootRequestsCodexTitleSchema(root) || requestRootCodexTurnIsThreadTitle(root) {
		return true
	}
	text, ok := freshCodexResponsesUserText(root.Get("input"))
	if !ok {
		return false
	}
	lower := strings.ToLower(text)
	return strings.Contains(lower, codexTitlePromptMarker) &&
		strings.Contains(lower, codexDirectResponsePromptMarker)
}

func freshCodexResponsesUserText(input gjson.Result) (string, bool) {
	if input.Type == gjson.String {
		return input.Str, input.Str != ""
	}
	if !input.IsArray() {
		return "", false
	}
	var userText string
	for _, item := range input.Array() {
		itemType := item.Get("type").Str
		if itemType == "" && item.Get("role").Str != "" {
			itemType = "message"
		}
		switch itemType {
		case "additional_tools":
			continue
		case "message":
			role := item.Get("role").Str
			if role == "developer" || role == "system" {
				continue
			}
			if role != "user" {
				return "", false
			}
			if text := contentTextGJSON(item.Get("content")); text != "" {
				userText = text
			}
		default:
			return "", false
		}
	}
	return userText, userText != ""
}

type EmitOverrides struct {
	Model                   string
	DeleteKeys              []string
	SetMaxCompletionTokens  *int64
	ClampMaxTokensKey       string
	ClampMaxTokensValue     int64
	ClampMaxCompTokensValue int64
	DefaultMaxTokensKey     string
	DefaultMaxTokensValue   int64
	InjectStreamUsage       bool
	StripThinkingBlocks     bool

	StripUnsignedThinkingBlocks bool

	StripForeignSignedThinkingBlocks bool

	SanitizeToolUseIDs bool

	StripThoughtSignature bool

	SanitizeAnthropicToolSchemas bool

	RewriteThinkingAdaptive bool
	OutputConfigEffort      string

	FloorMaxTokensValue int64

	ForceOutputConfigEffort string

	StripOutputConfigFormat bool

	ClampEffortXhighTo string

	DowngradeForcedToolChoice bool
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

func rewriteMessageBlocks(
	body []byte,
	needsRewrite func(block gjson.Result) bool,
	rewrite func(blockRaw string) (string, error),
) ([]byte, error) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.Exists() || !messages.IsArray() {
		return body, nil
	}

	anyChanged := false
	droppedMessage := false
	var msgRaws []string
	var walkErr error

	messages.ForEach(func(_, msg gjson.Result) bool {
		content := msg.Get("content")
		if !content.Exists() || !content.IsArray() {
			msgRaws = append(msgRaws, msg.Raw)
			return true
		}

		msgNeedsRewrite := false
		content.ForEach(func(_, block gjson.Result) bool {
			if needsRewrite(block) {
				msgNeedsRewrite = true
				return false
			}
			return true
		})

		if !msgNeedsRewrite {
			msgRaws = append(msgRaws, msg.Raw)
			return true
		}

		anyChanged = true
		var kept []string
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
		if walkErr != nil {
			return false
		}

		if len(kept) == 0 {

			droppedMessage = true
			return true
		}

		newMsg, err := sjson.SetRaw(msg.Raw, "content", "["+strings.Join(kept, ",")+"]")
		if err != nil {
			walkErr = fmt.Errorf("replace content in message: %w", err)
			return false
		}
		msgRaws = append(msgRaws, newMsg)
		return true
	})

	if walkErr != nil {
		return nil, walkErr
	}
	if !anyChanged {
		return body, nil
	}
	if droppedMessage {
		msgRaws, _ = placeAnthropicSystemMessages(msgRaws)
	}

	return sjson.SetRawBytes(body, "messages", []byte("["+strings.Join(msgRaws, ",")+"]"))
}

func isThinkingBlock(block gjson.Result) bool {
	blockType := block.Get("type").String()
	return blockType == "thinking" || blockType == "redacted_thinking"
}

func isUnsignedThinkingBlock(block gjson.Result) bool {
	return block.Get("type").String() == "thinking" && block.Get("signature").String() == ""
}

func isForeignSignedThinkingBlock(block gjson.Result) bool {
	if block.Get("type").String() != "thinking" {
		return false
	}
	_, ok := decodeOpenAIReasoningSignature(block.Get("signature").String())
	return ok
}

func blockNeedsToolUseIDSanitize(block gjson.Result) bool {
	switch block.Get("type").String() {
	case "tool_use":
		id := block.Get("id").String()
		return anthropicRequestToolUseID(id) != id
	case "tool_result":
		id := block.Get("tool_use_id").String()
		return anthropicRequestToolUseID(id) != id
	default:
		return false
	}
}

func anthropicRequestToolUseID(id string) string {
	id, _ = stripOpenAIReasoningCarrier(id)
	return sanitizeToolUseID(id)
}

func sanitizeBlockToolUseID(raw string) (string, error) {
	block := gjson.Parse(raw)
	switch block.Get("type").String() {
	case "tool_use":
		id := block.Get("id").String()
		out, err := sjson.Set(raw, "id", anthropicRequestToolUseID(id))
		if err != nil {
			return "", fmt.Errorf("rewrite tool_use id: %w", err)
		}
		return out, nil
	case "tool_result":
		id := block.Get("tool_use_id").String()
		out, err := sjson.Set(raw, "tool_use_id", anthropicRequestToolUseID(id))
		if err != nil {
			return "", fmt.Errorf("rewrite tool_use_id: %w", err)
		}
		return out, nil
	default:
		return raw, nil
	}
}

func hasThoughtSignature(block gjson.Result) bool {
	return block.Get("thought_signature").Exists()
}

func deleteThoughtSignature(raw string) (string, error) {
	out, err := sjson.Delete(raw, "thought_signature")
	if err != nil {
		return "", fmt.Errorf("delete thought_signature: %w", err)
	}
	return out, nil
}

func encodeJSONStringNoHTMLEscape(s string) ([]byte, error) {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	out := buf.String()

	return []byte(strings.TrimSuffix(out, "\n")), nil
}

var routingMarkerPattern = replayedNoticePattern

var feedbackFooterPattern = regexp.MustCompile(`\n*_Weave Router feedback:_ [^\n]*`)

func StripRoutingMarkerFromMessages(body []byte) ([]byte, error) {
	return stripPatternFromMessages(body, routingMarkerPattern)
}

func StripFeedbackFooterFromMessages(body []byte) ([]byte, error) {
	return stripPatternFromMessages(body, feedbackFooterPattern)
}

func stripPatternFromMessages(body []byte, pattern *regexp.Regexp) ([]byte, error) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.Exists() || !messages.IsArray() {
		return body, nil
	}

	anyChanged := false
	var msgRaws []string
	var walkErr error

	messages.ForEach(func(_, msg gjson.Result) bool {
		content := msg.Get("content")
		if !content.Exists() {
			msgRaws = append(msgRaws, msg.Raw)
			return true
		}

		if content.Type == gjson.String {
			text := content.String()
			if !pattern.MatchString(text) {
				msgRaws = append(msgRaws, msg.Raw)
				return true
			}
			stripped := pattern.ReplaceAllString(text, "")
			anyChanged = true
			encoded, err := encodeJSONStringNoHTMLEscape(stripped)
			if err != nil {
				walkErr = fmt.Errorf("marshal stripped string content: %w", err)
				return false
			}
			newMsg, err := sjson.SetRawBytes([]byte(msg.Raw), "content", encoded)
			if err != nil {
				walkErr = fmt.Errorf("replace string content in message: %w", err)
				return false
			}
			msgRaws = append(msgRaws, string(newMsg))
			return true
		}

		if !content.IsArray() {
			msgRaws = append(msgRaws, msg.Raw)
			return true
		}

		var newBlocks []string
		msgChanged := false
		content.ForEach(func(_, block gjson.Result) bool {
			if block.Get("type").String() != "text" {
				newBlocks = append(newBlocks, block.Raw)
				return true
			}
			text := block.Get("text").String()
			if !pattern.MatchString(text) {
				newBlocks = append(newBlocks, block.Raw)
				return true
			}
			stripped := pattern.ReplaceAllString(text, "")
			msgChanged = true
			if strings.TrimSpace(stripped) == "" {
				return true
			}
			encoded, err := encodeJSONStringNoHTMLEscape(stripped)
			if err != nil {
				walkErr = fmt.Errorf("marshal stripped text: %w", err)
				return false
			}
			newBlock, err := sjson.SetRawBytes([]byte(block.Raw), "text", encoded)
			if err != nil {
				walkErr = fmt.Errorf("replace text in block: %w", err)
				return false
			}
			newBlocks = append(newBlocks, string(newBlock))
			return true
		})
		if walkErr != nil {
			return false
		}
		if !msgChanged {
			msgRaws = append(msgRaws, msg.Raw)
			return true
		}

		anyChanged = true
		newContent := "[" + strings.Join(newBlocks, ",") + "]"
		newMsg, err := sjson.SetRawBytes([]byte(msg.Raw), "content", []byte(newContent))
		if err != nil {
			walkErr = fmt.Errorf("replace content in message: %w", err)
			return false
		}
		msgRaws = append(msgRaws, string(newMsg))
		return true
	})

	if walkErr != nil {
		return nil, walkErr
	}
	if !anyChanged {
		return body, nil
	}

	newMessagesArray := "[" + strings.Join(msgRaws, ",") + "]"
	return sjson.SetRawBytes(body, "messages", []byte(newMessagesArray))
}

func StripFeedbackFooterFromGeminiContents(body []byte) ([]byte, error) {
	return stripPatternFromGeminiContents(body, feedbackFooterPattern)
}

func StripRoutingMarkerFromGeminiContents(body []byte) ([]byte, error) {
	return stripPatternFromGeminiContents(body, routingMarkerPattern)
}

func stripPatternFromGeminiContents(body []byte, pattern *regexp.Regexp) ([]byte, error) {
	contents := gjson.GetBytes(body, "contents")
	if !contents.Exists() || !contents.IsArray() {
		return body, nil
	}

	anyChanged := false
	var contentRaws []string
	var walkErr error

	contents.ForEach(func(_, content gjson.Result) bool {
		parts := content.Get("parts")
		if !parts.Exists() || !parts.IsArray() {
			contentRaws = append(contentRaws, content.Raw)
			return true
		}

		var newParts []string
		contentChanged := false
		parts.ForEach(func(_, part gjson.Result) bool {
			textNode := part.Get("text")
			if !textNode.Exists() {
				newParts = append(newParts, part.Raw)
				return true
			}
			text := textNode.String()
			if !pattern.MatchString(text) {
				newParts = append(newParts, part.Raw)
				return true
			}
			stripped := pattern.ReplaceAllString(text, "")
			contentChanged = true
			if strings.TrimSpace(stripped) == "" {
				return true
			}
			encoded, err := encodeJSONStringNoHTMLEscape(stripped)
			if err != nil {
				walkErr = fmt.Errorf("marshal stripped gemini text: %w", err)
				return false
			}
			newPart, err := sjson.SetRawBytes([]byte(part.Raw), "text", encoded)
			if err != nil {
				walkErr = fmt.Errorf("replace text in gemini part: %w", err)
				return false
			}
			newParts = append(newParts, string(newPart))
			return true
		})
		if walkErr != nil {
			return false
		}
		if !contentChanged {
			contentRaws = append(contentRaws, content.Raw)
			return true
		}

		anyChanged = true
		newPartsArray := "[" + strings.Join(newParts, ",") + "]"
		newContent, err := sjson.SetRawBytes([]byte(content.Raw), "parts", []byte(newPartsArray))
		if err != nil {
			walkErr = fmt.Errorf("replace parts in gemini content: %w", err)
			return false
		}
		contentRaws = append(contentRaws, string(newContent))
		return true
	})

	if walkErr != nil {
		return nil, walkErr
	}
	if !anyChanged {
		return body, nil
	}
	return sjson.SetRawBytes(body, "contents", []byte("["+strings.Join(contentRaws, ",")+"]"))
}

const (
	effortLow    = "low"
	effortMedium = "medium"
	effortHigh   = "high"
	effortMax    = "max"
	effortXhigh  = "xhigh"
)

func ResolveForceEffort(caps router.ModelSpec, level string) string {
	if level == "" {
		return ""
	}
	canonical := router.CanonicalizeEffort(level)
	switch canonical {
	case effortXhigh:
		if !caps.Supports(router.CapXhighEffort) {
			return effortMax
		}
	case effortMax:

		if caps.Supports(router.CapXhighEffort) && !containsReasoningLevel(caps.Reasoning().Levels, effortMax) {
			return effortXhigh
		}
	}
	return canonical
}

func resolveForceEffort(opts EmitOptions) string {
	return ResolveForceEffort(opts.Capabilities, opts.ForceEffort)
}

func (e *RequestEnvelope) setMessages(rebuilt []string, ret int) int {
	out, err := sjson.SetRawBytes(e.body, "messages", []byte("["+strings.Join(rebuilt, ",")+"]"))
	if err != nil {
		return 0
	}
	e.setBody(out)
	return ret
}
