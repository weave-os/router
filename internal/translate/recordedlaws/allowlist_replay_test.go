package recordedlaws_test

import "regexp"

var mintedGeminiChatCallID = regexp.MustCompile(`^call_[0-9a-f]{8}$`)

func addsMintedGeminiChatCallID(_, after string) bool {
	return mintedGeminiChatCallID.MatchString(after)
}

func replayLossAllowlist() []lossRule {
	return []lossRule{
		{hop: "replay:responses_*>chat_*+*", kind: dropped, key: "thinking.*.*", why: "docs/RESPONSES_TRANSLATION.md: encrypted reasoning has no Chat field, so a Chat client has nothing replayable"},
		{hop: "replay:chat_sse>responses_sse+*", kind: dropped, key: "thinking.*.text", why: "docs/RESPONSES_TRANSLATION.md: Chat-derived reasoning has no encrypted_content, and Responses reasoning is dropped when projected to Chat"},
		{hop: "replay:responses_*>anthropic_*+*", kind: dropped, key: "thinking.*.text", why: "docs/RESPONSES_TRANSLATION.md: the summary is a display digest of the encrypted reasoning; replay carries the encrypted item"},
		{hop: "replay:anthropic_*>*+*", kind: dropped, key: "thinking.*.*", why: "follows from the anthropic>chat signature drop: without a signature Anthropic cannot accept the block (docs/REQUEST_ENVELOPE.md)"},
		{hop: "replay:chat_*>anthropic_*+*", kind: changed, key: "tool.*.id", holds: nonceSuffixed, why: "the client echoes the nonce-suffixed tool_use id; call and result stay paired (TestAnthropicSSETranslator_StreamedToolUseIDUniqueAcrossResponses)"},
		{hop: "replay:chat_*>anthropic_*+*", kind: dropped, key: "thinking.*.text", why: "unsigned cross-format thinking is not replayed upstream (docs/REQUEST_ENVELOPE.md, Anthropic same-format overrides)"},
		{hop: "replay:gemini_*>chat_*+*", kind: added, key: "tool.*.signature", why: "docs/TRANSLATION_COMPATIBILITY.md: the first call's signature is replayed on later calls (TestGeminiStream_FirstFunctionCallSignatureLatchesToLaterCalls)"},
		{hop: "replay:gemini_*>chat_*+chat_req>gemini_req@gemini3", kind: added, key: "tool.*.id", holds: addsMintedGeminiChatCallID, why: "Gemini calls without IDs gain a Chat ID that is retained on replay to correlate parallel results (TestPrepareGemini_ParallelSameNameToolResultsKeepCallIDs)"},
		{hop: "replay:gemini_*>responses_*@chat+chat_req>gemini_req@gemini3", kind: added, key: "tool.*.id", holds: addsMintedGeminiChatCallID, why: "the Chat ID survives the Responses projection and is retained on replay to correlate parallel results (TestPrepareGemini_ParallelSameNameToolResultsKeepCallIDs)"},
		{hop: "replay:gemini_*>responses_*@chat+*", kind: added, key: "tool.*.signature", why: "the first call's latched signature rides the rs_gsig reasoning carrier and is restored on every later call (TestResponsesWriter_GeminiThoughtSignatureSurvivesCodexRoundTrip)"},
	}
}
