package translate

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBase64SignatureBytes sums the byte length of every base64
// thought-signature payload and ignores everything else.
func TestBase64SignatureBytes(t *testing.T) {
	assert.Equal(t, 0, base64SignatureBytes([]byte(`{"messages":[]}`)), "no signature field")
	assert.Equal(t, 6, base64SignatureBytes([]byte(`{"signature":"ABCabc"}`)), "single payload counts its base64 bytes only")
	assert.Equal(t, 10, base64SignatureBytes([]byte(`{"signature":"AAAA"},{"signature":"BBBBBB"}`)), "two payloads sum (4 + 6)")
	// A marker with no closing quote is not counted (truncated / malformed).
	assert.Equal(t, 0, base64SignatureBytes([]byte(`{"signature":"AAAA`)), "unterminated payload is skipped")
}

// TestContextOverflowTokenEstimate_FullBody divides the full body bytes
// (signatures included — the count a signature-keeping target receives) by the
// dense-content ratio.
func TestContextOverflowTokenEstimate_FullBody(t *testing.T) {
	body := []byte(strings.Repeat("x", 400))
	e := &RequestEnvelope{body: body, format: FormatAnthropic}
	assert.Equal(t, 100, e.ContextOverflowTokenEstimate(), "400 bytes / 4 = 100 tokens")
}

// TestSignatureTokenSavings returns the token savings a signature-stripping
// target gets from dropping the base64 payloads — but only for Anthropic-format
// input; other formats carry no Anthropic thought-signatures to strip.
func TestSignatureTokenSavings(t *testing.T) {
	sig := strings.Repeat("A", 800)
	body := []byte(`{"content":"` + strings.Repeat("x", 400) + `","signature":"` + sig + `"}`)

	anthropic := &RequestEnvelope{body: body, format: FormatAnthropic}
	assert.Equal(t, 200, anthropic.SignatureTokenSavings(), "800 signature bytes / 4 = 200 tokens saved")

	// Same bytes arriving as an OpenAI body: the "signature" field is caller
	// data, not an Anthropic block, so nothing is stripped and nothing is saved.
	openai := &RequestEnvelope{body: body, format: FormatOpenAI}
	assert.Equal(t, 0, openai.SignatureTokenSavings(), "non-Anthropic format saves nothing")
}

// TestContextOverflowTokenEstimate_TicketRegression is the regression for the
// 262K-overflow ticket: a signature-light, content-dense ~1.05MB body is a real
// ~263K-token prompt. The old ÷6 estimate (~175K) let it pass the pre-filter
// onto a 256K OSS model, which then hard-400'd on context overflow. The
// strip-aware ÷4 estimate must land above that window so the model is excluded.
func TestContextOverflowTokenEstimate_TicketRegression(t *testing.T) {
	const kimiWindow = 262_143
	body := []byte(strings.Repeat("x", 1_050_000))
	e := &RequestEnvelope{body: body, format: FormatAnthropic}

	assert.Greater(t, e.ContextOverflowTokenEstimate(), kimiWindow, "dense ~263K-token body must estimate above a 256K window")
	assert.Less(t, e.FullTokenEstimate(), kimiWindow, "the old ÷6 estimate undercounted below the window — the bug this fixes")
}

// TestBase64ImageStats sums inline base64 image payloads per inbound format,
// covering top-level and tool_result-nested Anthropic images, OpenAI data URLs
// (http URLs skipped), and Gemini inlineData (camelCase + snake_case).
func TestBase64ImageStats(t *testing.T) {
	anthropic := []byte(`{"messages":[{"role":"user","content":[` +
		`{"type":"image","source":{"type":"base64","data":"AAAA"}},` +
		`{"type":"tool_result","content":[{"type":"image","source":{"data":"BBBBBB"}}]}]}]}`)
	b, c := (&RequestEnvelope{body: anthropic, format: FormatAnthropic}).base64ImageStats()
	assert.Equal(t, 10, b, "top-level (4) + tool_result-nested (6) image bytes")
	assert.Equal(t, 2, c, "counts both images")

	openai := []byte(`{"messages":[{"role":"user","content":[` +
		`{"type":"image_url","image_url":{"url":"data:image/png;base64,ABCDEFGH"}},` +
		`{"type":"image_url","image_url":{"url":"https://example.com/y.png"}}]}]}`)
	b, c = (&RequestEnvelope{body: openai, format: FormatOpenAI}).base64ImageStats()
	assert.Equal(t, 8, b, "only the data-URL base64 payload counts")
	assert.Equal(t, 1, c, "http image URL is not an in-body payload")

	gemini := []byte(`{"contents":[{"parts":[` +
		`{"inlineData":{"mimeType":"image/png","data":"AAAA"}},` +
		`{"inline_data":{"data":"BB"}}]}]}`)
	b, c = (&RequestEnvelope{body: gemini, format: FormatGemini}).base64ImageStats()
	assert.Equal(t, 6, b, "camelCase (4) + snake_case (2) inlineData bytes")
	assert.Equal(t, 2, c, "counts both inline parts")
}

// TestContextOverflowTokenEstimate_ImagesRepriced is the regression for
// phantom token inflation on multi-page PDF reads: base64 transport size
// must not be counted at the content byte ratio.
func TestContextOverflowTokenEstimate_ImagesRepriced(t *testing.T) {
	const pages = 20
	const pageBytes = 250_000 // ~250KB base64 per rendered page
	page := strings.Repeat("A", pageBytes)
	blocks := make([]string, pages)
	for i := range blocks {
		blocks[i] = `{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"` + page + `"}}`
	}
	body := []byte(`{"messages":[{"role":"user","content":[` + strings.Join(blocks, ",") +
		`,{"type":"text","text":"summarize this paper"}]}]}`)
	e := &RequestEnvelope{body: body, format: FormatAnthropic}

	imgBytes, imgCount := e.base64ImageStats()
	assert.Equal(t, pages, imgCount, "counts one image per page")
	assert.Equal(t, pages*pageBytes, imgBytes, "sums each page's base64 bytes")

	// The naive len/4 estimate is a phantom >1M-token overflow (the bug).
	assert.Greater(t, len(body)/contentBytesPerToken, 1_000_000, "raw body ÷4 falsely overflows")
	// Repriced, the same body is well below any compaction trigger.
	assert.Less(t, e.ContextOverflowTokenEstimate(), 100_000, "repriced estimate stays far below the window")
}

// TestContextOverflowTokenEstimate_ExcludesRouterReasoning is the regression
// for Claude Code sessions served by GPT reasoning models: every echoed tool id
// and thinking signature carries router-minted reasoning, which inflated a
// ~20K-token request to a multi-million-token estimate and tripped compaction.
func TestContextOverflowTokenEstimate_ExcludesRouterReasoning(t *testing.T) {
	minted := encodeOpenAIReasoningSignature("rs_1", strings.Repeat("E", 6000), "scope")
	var sb strings.Builder
	sb.WriteString(`{"messages":[`)
	for i := range 200 {
		if i > 0 {
			sb.WriteString(",")
		}
		id := embedOpenAIReasoningSignatureInID(fmt.Sprintf("call_%d", i), minted)
		sb.WriteString(`{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"` + minted + `"},` +
			`{"type":"tool_use","id":"` + id + `","name":"Read","input":{}}]},`)
		sb.WriteString(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"ok"}]}`)
	}
	sb.WriteString(`]}`)
	body := []byte(sb.String())
	e := &RequestEnvelope{body: body, format: FormatAnthropic}

	assert.Greater(t, len(body)/contentBytesPerToken, 1_000_000, "raw ÷4 counts every echoed carrier")
	assert.Less(t, e.ContextOverflowTokenEstimate(), 20_000, "router reasoning is transport, not prompt")
	assert.Less(t, e.FullTokenEstimate(), 20_000)
}

// TestRouterReasoningTransportBytes_OnlyDecodableEnvelopes pins the carriers
// the estimate may exclude to the ones dispatch strips or consumes: anything a
// client can put in the prompt without a valid envelope keeps counting.
func TestRouterReasoningTransportBytes_OnlyDecodableEnvelopes(t *testing.T) {
	minted := encodeOpenAIReasoningSignature("rs_1", "ENC", "scope")
	validID := embedOpenAIReasoningSignatureInID("call_a", minted)
	forgedPrefix := base64.StdEncoding.EncodeToString([]byte(`{"v":1,"provider":"openai",`)) + strings.Repeat("A", 400)
	undecodableID := "call_b" + openAIReasoningSignatureIDDelimiter + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 300)))
	markerText := strings.Repeat("y", 50) + openAIReasoningSignatureIDDelimiter + strings.Repeat("z", 500)
	body := []byte(`{"messages":[{"role":"assistant","content":[` +
		`{"type":"thinking","thinking":"","signature":"` + minted + `"},` +
		`{"type":"thinking","thinking":"","signature":"` + forgedPrefix + `"},` +
		`{"type":"tool_use","id":"` + validID + `","name":"Read","input":{}},` +
		`{"type":"tool_use","id":"` + undecodableID + `","name":"Read","input":{}},` +
		`{"type":"text","text":"` + markerText + `"}]}]}`)

	signatureBytes, idBytes := (&RequestEnvelope{body: body, format: FormatAnthropic}).routerReasoningTransportBytes()
	assert.Equal(t, len(minted), signatureBytes, "only the decodable router signature is excluded")
	assert.Equal(t, len(validID)-len("call_a"), idBytes, "only the decodable id carrier is excluded")

	signatureBytes, idBytes = (&RequestEnvelope{body: body, format: FormatOpenAI}).routerReasoningTransportBytes()
	assert.Zero(t, signatureBytes+idBytes, "router carriers only ride Anthropic-format history")
}

func TestSignatureTokenSavings_ExcludesRouterMintedSignatures(t *testing.T) {
	minted := encodeOpenAIReasoningSignature("rs_1", strings.Repeat("E", 6000), "scope")
	anthropicSig := strings.Repeat("S", 800)
	body := []byte(`{"messages":[{"role":"assistant","content":[` +
		`{"type":"thinking","thinking":"","signature":"` + minted + `"},` +
		`{"type":"thinking","thinking":"","signature":"` + anthropicSig + `"},` +
		`{"type":"text","text":"` + strings.Repeat("x", 400) + `"}]}]}`)
	e := &RequestEnvelope{body: body, format: FormatAnthropic}

	assert.Equal(t, (len(body)-len(minted))/contentBytesPerToken, e.ContextOverflowTokenEstimate(), "router-minted signature is never dispatched as prompt")
	assert.Equal(t, len(anthropicSig)/contentBytesPerToken, e.SignatureTokenSavings(), "only real Anthropic signatures remain to be saved")
}

func TestSignatureTokenSavings_NeverNegative(t *testing.T) {
	minted := encodeOpenAIReasoningSignature("rs_1", strings.Repeat("E", 6000), "scope")
	body := []byte(`{"messages": [{"role": "assistant", "content": [{"type": "thinking", "thinking": "", "signature": "` + minted + `"}]}]}`)
	e := &RequestEnvelope{body: body, format: FormatAnthropic}
	assert.Zero(t, e.SignatureTokenSavings(), "a spaced body the byte scan misses must not shrink the window")
}

// TestUserPromptText_KeepsInstructionAfterLeadingClientWrapper is the
// regression for a quoted-result wrapper and a real instruction sharing one
// text block: the routing feature must see the instruction, exactly as it does
// when the same instruction arrives in its own block. A block that is only a
// wrapper, or whose leading wrapper never closes, stays dropped.
func TestUserPromptText_KeepsInstructionAfterLeadingClientWrapper(t *testing.T) {
	const wrapper = `</summary>\n<result>background task completed</result>\n<usage><total_tokens>0</total_tokens></usage>`

	for name, tc := range map[string]struct {
		content string
		want    string
	}{
		"plain instruction": {
			content: `[{"type":"text","text":"please run the tests"}]`,
			want:    "please run the tests",
		},
		"wrapper then instruction in one block": {
			content: `[{"type":"text","text":"` + wrapper + `please run the tests"}]`,
			want:    "please run the tests",
		},
		"wrapper and instruction in separate blocks": {
			content: `[{"type":"text","text":"` + wrapper + `"},{"type":"text","text":"please run the tests"}]`,
			want:    "please run the tests",
		},
		"wrapper only": {
			content: `[{"type":"text","text":"` + wrapper + `"}]`,
			want:    "",
		},
		"unterminated leading wrapper": {
			content: `[{"type":"text","text":"</summary>\n<result>background task completed"}]`,
			want:    "",
		},
		"system reminder then instruction": {
			content: `[{"type":"text","text":"<system-reminder>be careful</system-reminder>please run the tests"}]`,
			want:    "please run the tests",
		},
	} {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{"model":"test","max_tokens":100,"messages":[{"role":"user","content":` + tc.content + `}]}`)
			e, err := ParseAnthropic(body)
			require.NoError(t, err)
			assert.Equal(t, tc.want, e.RoutingFeatures().OnlyUserMessageText)
		})
	}
}
