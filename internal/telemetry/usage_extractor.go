package telemetry

import (
	"bytes"
	"maps"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/usage"
)

var (
	_ usage.Sink = (*UsageExtractor)(nil)
)

type anthropicSSEEvent string

const (
	anthropicEventMessageStart      anthropicSSEEvent = "message_start"
	anthropicEventMessageDelta      anthropicSSEEvent = "message_delta"
	anthropicEventContentBlockStart anthropicSSEEvent = "content_block_start"
)

type anthropicBlockType string

const anthropicBlockToolUse anthropicBlockType = "tool_use"

const (
	anthropicStopMaxTokens = "max_tokens"
	openAIFinishLength     = "length"
	geminiFinishMaxTokens  = "MAX_TOKENS"
)

type UsageExtractor struct {
	provider string

	facts              usage.Facts
	outputLimitReached bool
	requestCacheTTL1h  func() bool

	stopReason    string
	toolUseBlocks int

	finishReason string
	toolCallIdxs map[int]struct{}

	leftover []byte
	framing  sse.Scanner
}

func NewUsageExtractor(provider string) *UsageExtractor {
	return &UsageExtractor{
		provider: provider,
	}
}

func (u *UsageExtractor) Consume(p []byte) {
	if u == nil {
		return
	}
	u.leftover = append(u.leftover, p...)
	u.scanBuffer(p)
}

func (u *UsageExtractor) RecordProviderUsage(facts usage.Facts) {
	if u == nil {
		return
	}
	if providers.OutputExcludesReasoning(u.provider) {
		facts.OutputBasis = usage.OutputExcludesReasoning
	}
	u.facts.Merge(facts)
}

func (u *UsageExtractor) UsageFacts() usage.Facts {
	if u == nil {
		return usage.Facts{}
	}
	return u.withPendingSSE().facts
}

func (u *UsageExtractor) SetRequestCacheTTL1h(oneHour func() bool) {
	if u != nil {
		u.requestCacheTTL1h = oneHour
	}
}

func (u *UsageExtractor) RequestCacheTTL1h() (oneHour, known bool) {
	if u == nil || u.requestCacheTTL1h == nil {
		return false, false
	}
	return u.requestCacheTTL1h(), true
}

func (u *UsageExtractor) RecordOutputLimitReached() {
	if u != nil {
		u.outputLimitReached = true
	}
}

func (u *UsageExtractor) OutputLimitReached() bool {
	return u != nil && u.withPendingSSE().outputLimitReached
}

func (u *UsageExtractor) Tokens() (input, output int) {
	facts := u.UsageFacts()
	return facts.Input.Value, facts.BilledOutputTokens()
}

func (u *UsageExtractor) CacheTokens() (creation, read int) {
	facts := u.UsageFacts()
	return facts.CacheWrite.Value, facts.CacheRead.Value
}

func (u *UsageExtractor) UsageModifiers() catalog.UsageModifiers {
	if u == nil {
		return catalog.UsageModifiers{}
	}
	facts := u.UsageFacts()
	oneHour := facts.CacheWrite1h.Value
	if !facts.CacheSplitReported() && facts.CacheWrite.Value > 0 && u.requestCacheTTL1h != nil && u.requestCacheTTL1h() {
		oneHour = facts.CacheWrite.Value
	}
	return catalog.UsageModifiers{CacheCreation1h: oneHour, InferenceGeo: facts.InferenceGeo}
}

func (u *UsageExtractor) Speed() catalog.Speed {
	return u.UsageFacts().Speed
}

func (u *UsageExtractor) InferenceGeo() catalog.InferenceGeo {
	return u.UsageFacts().InferenceGeo
}

func (u *UsageExtractor) ReasoningTokens() int {
	return u.UsageFacts().Reasoning.Value
}

func (u *UsageExtractor) AnthropicResponse() (stopReason string, toolUseBlocks int, observed bool) {
	if u == nil {
		return "", 0, false
	}
	u = u.withPendingSSE()
	return u.stopReason, u.toolUseBlocks, u.stopReason != ""
}

func (u *UsageExtractor) OpenAIChatResponse() (finishReason string, toolCalls int, observed bool) {
	u = u.withPendingSSE()
	if u == nil || u.finishReason == "" {
		return "", 0, false
	}
	return u.finishReason, len(u.toolCallIdxs), true
}

func (u *UsageExtractor) scanBuffer(chunk []byte) {
	data := u.leftover
	for !sse.StartsJSONBody(data) {
		event, n := u.framing.Next(data)
		if n == 0 {
			break
		}
		data = data[n:]

		eventType, payload := sse.ParseEventWithMultilineData(event)
		if len(payload) == 0 {
			continue
		}

		u.extractFromSSEEvent(eventType, payload)
	}

	n := copy(u.leftover, data)
	u.leftover = u.leftover[:n]
	if sse.StartsJSONBody(u.leftover) && (u.facts.Present || bytes.ContainsRune(chunk, '}')) {
		u.tryExtractFromJSON()
	}
}

func (u *UsageExtractor) withPendingSSE() *UsageExtractor {
	if u == nil || len(u.leftover) == 0 || sse.StartsJSONBody(u.leftover) {
		return u
	}
	eventType, payload := sse.ParseJSONEvent(u.leftover)
	if !jsonpath.ValidBytes(payload) {
		return u
	}
	view := *u
	view.toolCallIdxs = maps.Clone(u.toolCallIdxs)
	view.extractFromSSEEvent(eventType, payload)
	return &view
}

func (u *UsageExtractor) extractFromSSEEvent(eventType []byte, data []byte) {
	switch providers.FamilyFor(u.provider) {
	case providers.FamilyAnthropic:
		u.extractAnthropicSSE(eventType, data)
	case providers.FamilyOpenAICompat, providers.FamilyGemini:
		u.extractOpenAISSE(data)
	case providers.FamilyUnknown:
	}
}

func (u *UsageExtractor) extractAnthropicSSE(eventType []byte, data []byte) {
	if bytes.Equal(eventType, []byte(anthropicEventContentBlockStart)) {
		if jsonpath.GetBytes(data, "content_block.type").String() == string(anthropicBlockToolUse) {
			u.toolUseBlocks++
		}
		return
	}
	if !bytes.Equal(eventType, []byte(anthropicEventMessageStart)) && !bytes.Equal(eventType, []byte(anthropicEventMessageDelta)) {
		return
	}

	if bytes.Equal(eventType, []byte(anthropicEventMessageDelta)) {
		if stop := jsonpath.GetBytes(data, "delta.stop_reason").String(); stop != "" {
			u.stopReason = stop
			if stop == anthropicStopMaxTokens {
				u.RecordOutputLimitReached()
			}
		}
	}

	u.RecordProviderUsage(u.parseUsage(data))
}

func (u *UsageExtractor) extractOpenAISSE(data []byte) {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("[DONE]")) {
		return
	}

	u.extractOpenAIChatSSEResponse(trimmed)
	if providers.FamilyFor(u.provider) == providers.FamilyGemini && jsonpath.GetBytes(trimmed, "candidates.0.finishReason").String() == geminiFinishMaxTokens {
		u.RecordOutputLimitReached()
	}

	u.RecordProviderUsage(u.parseUsage(trimmed))
}

func (u *UsageExtractor) tryExtractFromJSON() {
	if len(u.leftover) == 0 {
		return
	}

	facts := u.parseUsage(u.leftover)
	if !facts.Present {
		return
	}

	switch providers.FamilyFor(u.provider) {
	case providers.FamilyAnthropic:
		u.extractAnthropicJSONResponse(u.leftover)
	case providers.FamilyOpenAICompat:
		u.extractOpenAIChatJSONResponse(u.leftover)
	case providers.FamilyGemini:
		if jsonpath.GetBytes(u.leftover, "candidates.0.finishReason").String() == geminiFinishMaxTokens {
			u.RecordOutputLimitReached()
		}
	case providers.FamilyUnknown:
	}

	u.RecordProviderUsage(facts)
}

func (u *UsageExtractor) extractAnthropicJSONResponse(data []byte) {
	stop := jsonpath.GetBytes(data, "stop_reason").String()
	if stop == "" {
		return
	}
	u.stopReason = stop
	if stop == anthropicStopMaxTokens {
		u.RecordOutputLimitReached()
	}
	u.toolUseBlocks = 0
	for _, block := range jsonpath.GetBytes(data, "content").Array() {
		if block.Get("type").String() == string(anthropicBlockToolUse) {
			u.toolUseBlocks++
		}
	}
}

func (u *UsageExtractor) extractOpenAIChatSSEResponse(data []byte) {
	if providers.FamilyFor(u.provider) != providers.FamilyOpenAICompat {
		return
	}
	jsonpath.GetBytes(data, "choices").ForEach(func(_, choice jsonpath.Result) bool {
		if reason := choice.Get("finish_reason").String(); reason != "" {
			u.finishReason = reason
			if reason == openAIFinishLength {
				u.RecordOutputLimitReached()
			}
		}
		choice.Get("delta.tool_calls").ForEach(func(_, call jsonpath.Result) bool {
			u.observeOpenAIToolCall(int(call.Get("index").Int()))
			return true
		})
		return true
	})
}

func (u *UsageExtractor) extractOpenAIChatJSONResponse(data []byte) {
	choice := jsonpath.GetBytes(data, "choices.0")
	reason := choice.Get("finish_reason").String()
	if reason == "" {
		return
	}
	u.finishReason = reason
	if reason == openAIFinishLength {
		u.RecordOutputLimitReached()
	}
	for i := range choice.Get("message.tool_calls").Array() {
		u.observeOpenAIToolCall(i)
	}
}

func (u *UsageExtractor) observeOpenAIToolCall(index int) {
	if u.toolCallIdxs == nil {
		u.toolCallIdxs = make(map[int]struct{})
	}
	u.toolCallIdxs[index] = struct{}{}
}

func (u *UsageExtractor) parseUsage(body []byte) usage.Facts {
	family := providers.FamilyFor(u.provider)
	if family == providers.FamilyAnthropic {
		return usage.ParseAnthropic(completeUsageObject(anthropicUsage(body)))
	}
	if family == providers.FamilyGemini {
		if meta := jsonpath.GetBytes(body, "usageMetadata"); meta.IsObject() {
			return usage.ParseGemini(completeUsageObject(meta))
		}
	}
	if family == providers.FamilyOpenAICompat || family == providers.FamilyGemini {
		object := jsonpath.GetBytes(body, "usage")
		if !object.IsObject() {
			object = jsonpath.GetBytes(body, "response.usage")
		}
		return usage.ParseOpenAI(completeUsageObject(object))
	}
	return usage.Facts{}
}

func anthropicUsage(body []byte) jsonpath.Result {
	if object := jsonpath.GetBytes(body, "usage"); object.IsObject() {
		return object
	}
	return jsonpath.GetBytes(body, "message.usage")
}

func completeUsageObject(object jsonpath.Result) jsonpath.Result {
	if !object.IsObject() || !jsonpath.Valid(object.Raw) {
		return jsonpath.Result{}
	}
	return object
}
