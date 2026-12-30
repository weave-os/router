package translate

import (
	"bytes"
	"strings"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/observability"
)

const previewMaxChars = 120

const contentBytesPerToken = 4

const fullBytesPerToken = 6

const imageTokenEstimate = 1600

var signatureFieldMarker = []byte(`"signature":"`)

type RoutingFeatures struct {
	Tokens                 int
	Model                  string
	HasTools               bool
	HasImages              bool
	ImageCount             int
	PromptText             string
	MessageCount           int
	AssistantToolCallCount int

	MaxTokens int

	TitleGenHint bool

	LastKind string

	LastPreview string

	OnlyUserMessageText string
}

func (e *RequestEnvelope) FullTokenEstimate() int {
	stats := e.bodyStats()
	return (len(e.body)-stats.imageBytes-stats.signatureBytes-stats.carrierIDBytes)/fullBytesPerToken + stats.imageCount*imageTokenEstimate
}

func (e *RequestEnvelope) ContextOverflowTokenEstimate() int {
	stats := e.bodyStats()
	return (len(e.body)-stats.imageBytes-stats.signatureBytes-stats.carrierIDBytes)/contentBytesPerToken + stats.imageCount*imageTokenEstimate
}

func (e *RequestEnvelope) SignatureTokenSavings() int {
	if e.format != FormatAnthropic {
		return 0
	}

	stats := e.bodyStats()
	return max(0, stats.base64SignatureBytes-stats.signatureBytes) / contentBytesPerToken
}

func (e *RequestEnvelope) routerReasoningTransportBytes() (signatureBytes, idBytes int) {
	if e.format != FormatAnthropic {
		return 0, 0
	}
	carrierBytes := func(id string) int {
		if clean, stripped := stripOpenAIReasoningCarrier(id); stripped {
			return len(id) - len(clean)
		}
		return 0
	}
	jsonpath.BorrowBytes(e.structuralBody(), "messages").ForEach(func(_, message jsonpath.Result) bool {
		message.Get("content").ForEach(func(_, block jsonpath.Result) bool {
			switch block.Get("type").String() {
			case "thinking":
				signature := block.Get("signature").String()
				if _, ok := decodeOpenAIReasoningSignature(signature); ok {
					signatureBytes += len(signature)
				}
			case "tool_use":
				idBytes += carrierBytes(block.Get("id").String())
			case "tool_result":
				idBytes += carrierBytes(block.Get("tool_use_id").String())
			}
			return true
		})
		return true
	})
	return signatureBytes, idBytes
}

func base64SignatureBytes(body []byte) int {
	total := 0
	for i := 0; ; {
		rel := bytes.Index(body[i:], signatureFieldMarker)
		if rel < 0 {
			break
		}
		start := i + rel + len(signatureFieldMarker)
		end := bytes.IndexByte(body[start:], '"')
		if end < 0 {
			break
		}
		total += end
		i = start + end + 1
	}
	return total
}

func (e *RequestEnvelope) RoutingFeatures() RoutingFeatures {
	switch e.format {
	case FormatAnthropic:
		return e.anthropicRoutingFeatures()
	case FormatOpenAI:
		return e.openAIRoutingFeatures()
	case FormatGemini:
		return e.geminiRoutingFeatures()
	default:
		return RoutingFeatures{}
	}
}

func (e *RequestEnvelope) anthropicRoutingFeatures() RoutingFeatures {
	var b strings.Builder
	appendText(&b, systemTextGJSON(jsonpath.GetBytes(e.structuralBody(), "system")))

	msgs := jsonpath.BorrowBytes(e.structuralBody(), "messages")
	var (
		msgCount               int
		assistantToolCallCount int
		lastMsg                jsonpath.Result
		onlyUserB              strings.Builder
	)
	msgs.ForEach(func(_, msg jsonpath.Result) bool {
		msgCount++
		content := msg.Get("content")
		appendText(&b, contentTextGJSON(content))
		lastMsg = msg
		switch msg.Get("role").String() {
		case "user":
			if text := userPromptTextWithPolicy(content, keepTextAfterLeadingClientWrappers); text != "" {
				appendText(&onlyUserB, text)
			}
		case "assistant":
			assistantToolCallCount += countAnthropicAssistantToolCalls(content)
		}
		return true
	})
	text := b.String()

	imageCount := e.ImageCount()
	feats := RoutingFeatures{
		Tokens:                 len(text) / 4,
		Model:                  e.Model(),
		HasTools:               e.HasTools(),
		HasImages:              imageCount > 0,
		ImageCount:             imageCount,
		PromptText:             text,
		MessageCount:           msgCount,
		AssistantToolCallCount: assistantToolCallCount,
		MaxTokens:              intGJSON(jsonpath.GetBytes(e.structuralBody(), "max_tokens")),
	}

	if msgCount > 0 {
		feats.LastKind = classifyLastMessageGJSON(lastMsg.Get("role").String(), lastMsg.Get("content"))
		feats.LastPreview = previewGJSON(lastMsg.Get("content"))
	}

	if onlyUserB.Len() > 0 {
		feats.OnlyUserMessageText = onlyUserB.String()
	}

	return feats
}

func intGJSON(v jsonpath.Result) int {
	if !v.Exists() || v.Type != jsonpath.Number {
		return 0
	}
	n := v.Int()
	if n < 0 {
		return 0
	}
	return int(n)
}

func openAIMaxTokens(body []byte) int {
	if n := intGJSON(jsonpath.GetBytes(body, "max_completion_tokens")); n > 0 {
		return n
	}
	return intGJSON(jsonpath.GetBytes(body, "max_tokens"))
}

func classifyLastMessageOpenAI(role string) string {
	switch role {
	case "assistant":
		return "assistant"
	case "tool":
		return "tool_result"
	default:
		return "user_prompt"
	}
}

func previewText(text string) string {
	if text == "" {
		return ""
	}
	return strings.Clone(observability.Preview(strings.Join(strings.Fields(text), " "), previewMaxChars))
}

func (e *RequestEnvelope) anthropicLastUserMessage() LastUserMessageInfo {
	msgs := jsonpath.BorrowBytes(e.structuralBody(), "messages")
	if !msgs.IsArray() {
		return LastUserMessageInfo{}
	}
	var lastUser jsonpath.Result
	msgs.ForEach(func(index, msg jsonpath.Result) bool {
		if msg.Get("role").String() == "user" {
			lastUser = e.originalMessage(int(index.Int()), msg)
		}
		return true
	})
	if !lastUser.Exists() {
		return LastUserMessageInfo{}
	}
	content := lastUser.Get("content")
	if content.Type == jsonpath.String {
		s := content.String()
		return LastUserMessageInfo{HasText: s != "", Text: strings.Clone(s)}
	}
	if !content.IsArray() {
		return LastUserMessageInfo{}
	}
	info := LastUserMessageInfo{}
	var b strings.Builder
	content.ForEach(func(_, block jsonpath.Result) bool {
		switch block.Get("type").String() {
		case "tool_result":
			info.HasToolResult = true
			info.ToolResultCount++
			info.ToolResultBytes += len(block.Get("content").Raw)
		case "text":
			text := block.Get("text").String()
			if text == "" {
				return true
			}
			info.HasText = true
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(text)
		}
		return true
	})
	if info.HasText {
		info.Text = b.String()
	}
	return info
}

func openAILastUserMessage(body []byte) LastUserMessageInfo {
	msgs := jsonpath.BorrowBytes(body, "messages")
	if !msgs.IsArray() {
		return LastUserMessageInfo{}
	}
	all := msgs.Array()
	if len(all) == 0 {
		return LastUserMessageInfo{}
	}
	info := LastUserMessageInfo{}
	for i := len(all) - 1; i >= 0; i-- {
		role := all[i].Get("role").String()
		switch role {
		case "tool":
			info.HasToolResult = true
			info.ToolResultCount++
			info.ToolResultBytes += len(all[i].Get("content").Raw)
			continue
		case "user":
			text := openAIContentTextGJSON(all[i].Get("content"))
			if text != "" {
				info.HasText = true
				info.Text = strings.Clone(text)
			}
		}
		break
	}
	return info
}

func openAISystemText(body []byte) string {
	msgs := jsonpath.BorrowBytes(body, "messages")
	if !msgs.IsArray() {
		return ""
	}
	var b strings.Builder
	msgs.ForEach(func(_, msg jsonpath.Result) bool {
		if msg.Get("role").String() != "system" {
			return true
		}
		text := openAIContentTextGJSON(msg.Get("content"))
		if text == "" {
			return true
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
		return true
	})
	return b.String()
}

func systemTextGJSON(v jsonpath.Result) string {
	if !v.Exists() {
		return ""
	}
	if v.Type == jsonpath.String {
		return v.String()
	}
	return contentTextGJSON(v)
}

func contentTextGJSON(v jsonpath.Result) string {
	if !v.Exists() {
		return ""
	}
	if v.Type == jsonpath.String {
		return v.String()
	}
	if !v.IsArray() {
		return ""
	}
	var b strings.Builder
	v.ForEach(func(_, block jsonpath.Result) bool {
		text := block.Get("text").String()
		if text == "" {
			return true
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
		return true
	})
	return b.String()
}

func classifyLastMessageGJSON(role string, content jsonpath.Result) string {
	if role == "assistant" {
		return "assistant"
	}
	if !content.IsArray() {
		return "user_prompt"
	}
	hasToolResult := false
	content.ForEach(func(_, block jsonpath.Result) bool {
		if block.Get("type").String() == "tool_result" {
			hasToolResult = true
			return false
		}
		return true
	})
	if hasToolResult {
		return "tool_result"
	}
	return "user_prompt"
}

func previewGJSON(content jsonpath.Result) string {
	return previewText(contentTextGJSON(content))
}

var claudeCodeInjectedBlockPrefixes = []string{
	"<system-reminder>",
	"<command-name>",
	"<command-message>",
	"<command-args>",
	"<local-command-stdout>",
	"<local-command-stderr>",
	"<local-command-caveat>",
	"<task-notification>",
	"</summary>\n<result>",
}

func isClaudeCodeInjectedBlock(text string) bool {
	trimmed := strings.TrimLeft(text, " \t\r\n")
	for _, prefix := range claudeCodeInjectedBlockPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

func leadingClaudeCodeInjectedBlockEnd(trimmed string) int {
	if strings.HasPrefix(trimmed, "</summary>\n<result>") {
		resultEnd := strings.Index(trimmed, "</result>")
		if resultEnd < 0 {
			return 0
		}
		blockEnd := resultEnd + len("</result>")
		remainder := strings.TrimLeft(trimmed[blockEnd:], " \t\r\n")
		if strings.HasPrefix(remainder, "<usage>") {
			usageEnd := strings.Index(remainder, "</usage>")
			if usageEnd < 0 {
				return 0
			}
			blockEnd = len(trimmed) - len(remainder) + usageEnd + len("</usage>")
		}
		return blockEnd
	}
	if !isClaudeCodeInjectedBlock(trimmed) {
		return 0
	}
	openingTagEnd := strings.IndexByte(trimmed, '>')
	if openingTagEnd < 0 {
		return 0
	}
	closingTag := "</" + trimmed[1:openingTagEnd] + ">"
	closingTagStart := strings.Index(trimmed[openingTagEnd+1:], closingTag)
	if closingTagStart < 0 {
		return 0
	}
	return openingTagEnd + 1 + closingTagStart + len(closingTag)
}

func openAIContentTextGJSON(v jsonpath.Result) string {
	if !v.Exists() {
		return ""
	}
	if v.Type == jsonpath.String {
		return v.String()
	}
	if !v.IsArray() {
		return ""
	}
	var b strings.Builder
	v.ForEach(func(_, part jsonpath.Result) bool {
		if part.Get("type").String() != "text" {
			return true
		}
		text := part.Get("text").String()
		if text == "" {
			return true
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
		return true
	})
	return b.String()
}

func appendText(b *strings.Builder, s string) {
	if s == "" {
		return
	}
	if b.Len() > 0 {
		b.WriteByte('\n')
	}
	b.WriteString(s)
}

func anthropicImageCount(body []byte) int {
	count := 0
	forEachAnthropicImage(body, func(jsonpath.Result) { count++ })
	return count
}

func forEachAnthropicImage(body []byte, visit func(jsonpath.Result)) {
	jsonpath.BorrowBytes(body, "messages").ForEach(func(_, msg jsonpath.Result) bool {
		if !mayContainJSONString(msg.Raw, `"image"`) {
			return true
		}
		content := msg.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(_, block jsonpath.Result) bool {
			switch block.Get("type").String() {
			case "image":
				visit(block)
			case "tool_result":
				block.Get("content").ForEach(func(_, inner jsonpath.Result) bool {
					if inner.Get("type").String() == "image" {
						visit(inner)
					}
					return true
				})
			}
			return true
		})
		return true
	})
}

func openAIImageCount(body []byte) int {
	count := 0
	jsonpath.BorrowBytes(body, "messages").ForEach(func(_, msg jsonpath.Result) bool {
		if !mayContainJSONString(msg.Raw, `"image_url"`) {
			return true
		}
		content := msg.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(_, part jsonpath.Result) bool {
			if part.Get("type").String() == "image_url" {
				count++
			}
			return true
		})
		return true
	})
	return count
}
