package translate

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type historyPass struct {
	name     string
	format   Format
	rewrites bool
	run      func(tb testing.TB, body []byte) any
}

type rewrittenHistory struct {
	reported any
	body     []byte
	edited   bool
}

func rewritten(reported any, out, body []byte) rewrittenHistory {
	if len(out) == len(body) && &out[0] == &body[0] {
		return rewrittenHistory{reported: reported}
	}
	return rewrittenHistory{reported: reported, body: out, edited: true}
}

func readPass(name string, format Format, read func(body []byte) any) historyPass {
	return historyPass{name: name, format: format, run: func(_ testing.TB, body []byte) any { return read(body) }}
}

func envelopeReadPass(name string, format Format, read func(e *RequestEnvelope) any) historyPass {
	return readPass(name, format, func(body []byte) any { return read(&RequestEnvelope{body: body, format: format}) })
}

func rewritePass(name string, format Format, rewrite func(body []byte) ([]byte, error)) historyPass {
	return historyPass{name: name, format: format, rewrites: true, run: func(tb testing.TB, body []byte) any {
		tb.Helper()
		out, err := rewrite(body)
		require.NoError(tb, err)
		return rewritten(nil, out, body)
	}}
}

func envelopeRewritePass(name string, format Format, rewrite func(e *RequestEnvelope) any) historyPass {
	return historyPass{name: name, format: format, rewrites: true, run: func(_ testing.TB, body []byte) any {
		envelope := &RequestEnvelope{body: body, format: format}
		reported := rewrite(envelope)
		return rewritten(reported, envelope.body, body)
	}}
}

func historyPasses() []historyPass {
	var passes []historyPass
	for _, format := range []Format{FormatAnthropic, FormatOpenAI} {
		passes = append(passes,
			readPass("FeedbackFooterInHistory", format, func(b []byte) any { return FeedbackFooterInHistory(b) }),
			readPass("LastAnnouncedMessagesModel", format, func(b []byte) any { return LastAnnouncedMessagesModel(b) }),
			readPass("EchoedInAssistantText", format, func(b []byte) any { return EchoedInAssistantText(b, []string{"continue", "absent"}) }),
			rewritePass("stripFromMessages", format, func(b []byte) ([]byte, error) {
				return stripFromMessages(b, func(text string) (string, bool) {
					before, _, found := strings.Cut(text, feedbackFooterMarker)
					return before, found
				}), nil
			}),
			rewritePass("stripCommandOutcomes", format, func(b []byte) ([]byte, error) { return stripCommandOutcomes(b, "messages") }),
			envelopeReadPass("EndsWithUserPrompt", format, func(e *RequestEnvelope) any { return e.EndsWithUserPrompt() }),
			envelopeReadPass("LastUserMessage", format, func(e *RequestEnvelope) any { return e.LastUserMessage() }),
			envelopeReadPass("RoutingFeatures", format, func(e *RequestEnvelope) any { return e.RoutingFeatures() }),
			envelopeReadPass("AssistantToolCallSignatures", format, func(e *RequestEnvelope) any { return e.AssistantToolCallSignatures() }),
			envelopeReadPass("AssistantToolCallArgsPreview", format, func(e *RequestEnvelope) any { return e.AssistantToolCallArgsPreview(0, 1<<20) }),
			envelopeReadPass("HasUnsignedToolCallHistory", format, func(e *RequestEnvelope) any { return e.HasUnsignedToolCallHistory() }),
			envelopeReadPass("bodyStats", format, func(e *RequestEnvelope) any { return *e.bodyStats() }),
			envelopeRewritePass("CoalesceDuplicateToolResults", format, func(e *RequestEnvelope) any { return e.CoalesceDuplicateToolResults() }),
			envelopeRewritePass("StripRouterFeedbackArtifacts", format, func(e *RequestEnvelope) any { return e.StripRouterFeedbackArtifacts() }),
			envelopeRewritePass("StripRetiredBetaHistory", format, func(e *RequestEnvelope) any { return e.StripRetiredBetaHistory() }),
			envelopeRewritePass("StripRetiredBetaNotices", format, func(e *RequestEnvelope) any { return e.StripRetiredBetaNotices() }),
			envelopeRewritePass("StripHistoricalCommands", format, func(e *RequestEnvelope) any {
				changed, err := e.StripHistoricalCommands(true)
				return []any{changed, err}
			}),
			envelopeRewritePass("ExtractForceModelCommand", format, func(e *RequestEnvelope) any {
				command, found := e.ExtractForceModelCommand()
				return []any{command, found}
			}),
			envelopeRewritePass("ExtractRouterFeedbackCommand", format, func(e *RequestEnvelope) any {
				command, found := e.ExtractRouterFeedbackCommand()
				return []any{command, found}
			}),
		)
	}
	return append(passes,
		readPass("containsAnthropicSystemOnlyContentBlocks", FormatAnthropic, func(b []byte) any { return containsAnthropicSystemOnlyContentBlocks(b) }),
		readPass("anthropicMediaRequirements", FormatAnthropic, func(b []byte) any {
			audio, files := anthropicMediaRequirements(b)
			return []bool{audio, files}
		}),
		readPass("readAnthropicToolHistory", FormatAnthropic, func(b []byte) any { return *readAnthropicToolHistory(b) }),
		envelopeRewritePass("sanitizeOrphanedAnthropicToolCalls", FormatAnthropic, func(e *RequestEnvelope) any { return e.sanitizeOrphanedAnthropicToolCalls() }),
		rewritePass("withUnambiguousReadPrefixes", FormatAnthropic, func(b []byte) ([]byte, error) {
			envelope, err := (&RequestEnvelope{body: b, format: FormatAnthropic}).withUnambiguousReadPrefixes()
			if err != nil {
				return nil, err
			}
			return envelope.body, nil
		}),
		rewritePass("stripThinkingBlocksBytes", FormatAnthropic, stripThinkingBlocksBytes),
		rewritePass("normalizeAnthropicSystemOnlyContentBlocks", FormatAnthropic, normalizeAnthropicSystemOnlyContentBlocks),
		rewritePass("hoistAnthropicSystemMessages", FormatAnthropic, hoistAnthropicSystemMessages),
		rewritePass("placeAnthropicSystemMessagesBytes", FormatAnthropic, placeAnthropicSystemMessagesBytes),
		rewritePass("normalizeAnthropicFinalAssistant", FormatAnthropic, normalizeAnthropicFinalAssistant),
		rewritePass("dropAnthropicFinalAssistant", FormatAnthropic, dropAnthropicFinalAssistant),
		envelopeReadPass("SystemText", FormatOpenAI, func(e *RequestEnvelope) any { return e.SystemText() }),
		readPass("openAIContentNeedsChatCompletions", FormatOpenAI, func(b []byte) any { return openAIContentNeedsChatCompletions(b) }),
		envelopeRewritePass("sanitizeOrphanedOpenAIToolCalls", FormatOpenAI, func(e *RequestEnvelope) any { return e.sanitizeOrphanedOpenAIToolCalls() }),
		rewritePass("clampChatToolCallIDs", FormatOpenAI, clampChatToolCallIDs),
		readPass("FeedbackFooterInResponsesHistory", FormatOpenAIResponses, func(b []byte) any { return FeedbackFooterInResponsesHistory(b) }),
		readPass("EchoedInResponsesText", FormatOpenAIResponses, func(b []byte) any { return EchoedInAssistantText(b, []string{"continue", "absent"}) }),
		readPass("LastAnnouncedResponsesModel", FormatOpenAIResponses, func(b []byte) any { return LastAnnouncedResponsesModel(b) }),
		readPass("LastReplayedResponsesModel", FormatOpenAIResponses, func(b []byte) any { return LastReplayedResponsesModel(b) }),
		readPass("CodexSubagentPath", FormatOpenAIResponses, func(b []byte) any { return CodexSubagentPath(b) }),
		rewritePass("StripRoutingBadgeFromResponsesInput", FormatOpenAIResponses, StripRoutingBadgeFromResponsesInput),
		rewritePass("StripFeedbackFooterFromResponsesInput", FormatOpenAIResponses, StripFeedbackFooterFromResponsesInput),
		rewritePass("ClampResponsesInputCallIDs", FormatOpenAIResponses, ClampResponsesInputCallIDs),
		rewritePass("restoreGeminiSignaturesInResponsesInput", FormatOpenAIResponses, restoreGeminiSignaturesInResponsesInput),
	)
}

type historyRand struct{ source *rand.ChaCha8 }

func newHistoryRand() historyRand { return historyRand{source: rand.NewChaCha8([32]byte{1})} }

func (r historyRand) IntN(n int) int { return int(r.source.Uint64() % uint64(n)) }

func pick(rng historyRand, options ...string) string { return options[rng.IntN(len(options))] }

func historyText(rng historyRand) string {
	return pick(rng, "continue", "Fix the build and run the tests.", "", "  trailing space  ", "line one\nline \"two\"\t\\ é 漢 \u2028",
		"/force-model claude-opus-5-6\nkeep going", "/force-model gpt-5.5", "/router-feedback up nice", "/rf down wrong model", "/beta", "/beta\nreal question",
		"<system-reminder>be careful</system-reminder>", "<user_query>\n/force-model claude-opus-5-6\n</user_query>",
		"✦ **Weave Router** → claude-sonnet-5-6 (best pick)\n\nI will look.", routerNoticeSentinel+"✦ **Weave Router** → gpt-5.5 · subscription\n\nDone.",
		"✦ **Weave Router** → Beta is unavailable for this session.",
		"All done.\n\n"+feedbackFooterMarker+"/rf up or down", "1\tpackage a\n2\t\tfunc f() {}")
}

func historyID(rng historyRand) string {
	return pick(rng, "call_1", "call_2", "call_3", "call_"+strings.Repeat("x", 80), "call_4"+thoughtSignatureIDDelimiter+"c2ln")
}

func quoted(rng historyRand, text string) string {
	encoded := string(appendJSONStringNoHTMLEscape(nil, text))
	if rng.IntN(4) == 0 {
		return strings.ReplaceAll(encoded, "e", `\u0065`)
	}
	return encoded
}

func joined(rng historyRand, limit int, element func() string) string {
	elements := make([]string, rng.IntN(limit+1))
	for i := range elements {
		elements[i] = element()
	}
	return "[" + strings.Join(elements, pick(rng, ",", ", ", ",\n ")) + "]"
}

func anthropicHistoryBlock(rng historyRand) string {
	text := `{"type":"text","text":` + quoted(rng, historyText(rng)) + `}`
	return pick(rng, text, text, text,
		`{"type":"tool_use","id":`+quoted(rng, historyID(rng))+`,"name":"`+pick(rng, "Read", "Edit", "Bash")+`","input":`+pick(rng, `{}`, `{"file_path":"a.go"}`, `{"command":"go test ./...","n":[1,2]}`)+`}`,
		`{"type":"tool_result","tool_use_id":`+quoted(rng, historyID(rng))+`,"content":`+quoted(rng, historyText(rng))+pick(rng, ``, `,"is_error":true`, `,"cache_control":{"type":"ephemeral"}`)+`}`,
		`{"type":"tool_result","tool_use_id":`+quoted(rng, historyID(rng))+`,"content":[`+text+`,{"type":"image","source":{"type":"base64","media_type":"image/png","data":"QUJD"}}]}`,
		`{"type":"thinking","thinking":"hm","signature":"c2ln"}`, `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"QUJD"}}`,
		`{"type":"tool_use","id":"call_1","name":"Read","input":{"file_path":"a.go"}}`,
		`{"type":"tool_result","tool_use_id":"call_1","content":"1\tpackage a\n2\t\tfunc f() {}"}`,
		`{"type":"document"}`, `{"type":"tool_addition","tool":{"name":"x"}}`, `{"type":"tool_removal"}`, `null`, `7`)
}

func chatHistoryPart(rng historyRand) string {
	text := `{"type":"text","text":` + quoted(rng, historyText(rng)) + `}`
	return pick(rng, text, text, `{"type":"image_url","image_url":{"url":"data:image/png;base64,QUJD"}}`, `{"type":"input_audio"}`, `null`)
}

func chatHistoryCall(rng historyRand) string {
	return `{"id":` + quoted(rng, historyID(rng)) + `,"type":"function","function":{"name":"` + pick(rng, "exec", "read") + `","arguments":` + pick(rng, `"{}"`, `"{\"path\":\"a.go\"}"`) + `}}`
}

func responsesHistoryItem(rng historyRand) string {
	text := `{"type":"` + pick(rng, "input_text", "output_text") + `","text":` + quoted(rng, historyText(rng)) + `}`
	content := pick(rng, quoted(rng, historyText(rng)), `[`+text+`]`, `[`+text+`,`+text+`]`, `[]`, `null`)
	message := `{"type":"message","role":"` + pick(rng, "user", "assistant", "developer") + `","content":` + content + `}`
	id := quoted(rng, historyID(rng))
	return pick(rng, message, message, message, `{"role":"assistant","content":`+content+`}`,
		`{"type":"function_call","call_id":`+id+`,"name":"exec","arguments":"{}"}`,
		`{"type":"function_call_output","call_id":`+id+`,"output":`+quoted(rng, historyText(rng))+`}`,
		`{"type":"agent_message","author":"/root","recipient":`+quoted(rng, "/root/tester")+`,"content":[]}`,
		`{"type":"reasoning","id":"`+geminiSignatureCarrierIDPrefix+`_1","encrypted_content":"`+geminiSignatureCarrierContent("call_1", "sig")+`"}`, `null`, `7`)
}

func randomHistory(rng historyRand, format Format) []byte {
	key, element := "messages", func() string {
		content := pick(rng, quoted(rng, historyText(rng)), joined(rng, 3, func() string { return anthropicHistoryBlock(rng) }), `null`)
		return `{"role":"` + pick(rng, "user", "user", "assistant", "assistant", "system") + `","content":` + content + pick(rng, ``, ``, ``, `,"router_command":{"id":"1"},"model":"weave-router"`) + `}`
	}
	switch format {
	case FormatOpenAI:
		element = func() string {
			content := pick(rng, quoted(rng, historyText(rng)), joined(rng, 3, func() string { return chatHistoryPart(rng) }), `null`)
			switch pick(rng, "user", "user", "assistant", "assistant", "tool", "system") {
			case "assistant":
				return `{"role":"assistant","content":` + content + pick(rng, ``, `,"router_command":{"id":"1"},"model":"weave-router"`, `,"tool_calls":`+joined(rng, 2, func() string { return chatHistoryCall(rng) })) + `}`
			case "tool":
				return `{"role":"tool","tool_call_id":` + quoted(rng, historyID(rng)) + `,"content":` + content + `}`
			case "system":
				return `{"role":"system","content":` + content + `}`
			}
			return `{"role":"user","content":` + content + `}`
		}
	case FormatOpenAIResponses:
		key, element = "input", func() string { return responsesHistoryItem(rng) }
	case FormatAnthropic, FormatGemini:
	}
	if format != FormatOpenAIResponses {
		single := element
		element = func() string {
			if rng.IntN(12) == 0 {
				return `{"role":"user","content":"/beta\nreal question"},{"role":"assistant","content":"✦ **Weave Router** → Beta is unavailable for this session."}`
			}
			return single()
		}
	}
	history := joined(rng, 8, element)
	if rng.IntN(40) == 0 {
		history = pick(rng, `null`, `"text"`, `{"0":{"role":"user"}}`)
	}
	return []byte(`{"model":"claude-opus-5-6","` + key + `":` + history + pick(rng, ``, `,"system":"be brief"`, ` , "stream":true`) + `}`)
}

func TestHistoryPassResultsOutliveTheRequestBody(t *testing.T) {
	const bodiesPerPass = 400
	for _, pass := range historyPasses() {
		t.Run(pass.name+"/"+strconv.Itoa(int(pass.format)), func(t *testing.T) {
			rng := newHistoryRand()
			edited := false
			for range bodiesPerPass {
				original := randomHistory(rng, pass.format)
				body := slices.Clone(original)

				result := pass.run(t, body)

				require.Equal(t, string(original), string(body), "the pass must not edit the request body")
				if history, ok := result.(rewrittenHistory); ok {
					edited = edited || history.edited
				}
				before := fmt.Sprintf("%#v", result)
				copy(body, bytes.Repeat([]byte("#"), len(body)))
				require.Equal(t, before, fmt.Sprintf("%#v", result), "the result must not share memory with %s", original)
			}
			assert.Equal(t, pass.rewrites, edited, "no generated history makes this pass edit the body")
		})
	}
}

func TestReadOnlyHistoryPassesDoNotCopyTheHistory(t *testing.T) {
	output := strings.Repeat("ok  weave-os/router/internal/translate 1.2s ", 1<<10)
	var messages, chat, input []string
	for i := range 40 {
		id := "call_" + strconv.Itoa(i)
		messages = append(messages, `{"role":"assistant","content":[{"type":"tool_use","id":"`+id+`","name":"Bash","input":{"command":"ls"}}]}`,
			`{"role":"user","content":[{"type":"tool_result","tool_use_id":"`+id+`","content":"`+output+`"}]}`)
		chat = append(chat, `{"role":"assistant","content":null,"tool_calls":[{"id":"`+id+`","type":"function","function":{"name":"exec","arguments":"{\"c\":1}"}}]}`,
			`{"role":"tool","tool_call_id":"`+id+`","content":"`+output+`"}`)
		input = append(input, `{"type":"function_call","call_id":"`+id+`","name":"exec","arguments":"{}"}`,
			`{"type":"function_call_output","call_id":"`+id+`","output":"`+output+`"}`)
	}
	bodies := map[Format][]byte{
		FormatAnthropic:       []byte(`{"messages":[` + strings.Join(messages, ",") + `]}`),
		FormatOpenAI:          []byte(`{"messages":[` + strings.Join(chat, ",") + `]}`),
		FormatOpenAIResponses: []byte(`{"input":[` + strings.Join(input, ",") + `]}`),
	}
	for _, pass := range historyPasses() {
		if pass.name == "RoutingFeatures" {
			continue
		}
		t.Run(pass.name+"/"+strconv.Itoa(int(pass.format)), func(t *testing.T) {
			body := bodies[pass.format]
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			pass.run(t, body)
			runtime.ReadMemStats(&after)
			assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(len(body)/4))
		})
	}
}
