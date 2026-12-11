package translate

import (
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBodyStatsCacheInvalidatesOnMutation(t *testing.T) {
	imageBody := []byte(`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAAA"}}]}]}`)
	env, err := ParseAnthropic(imageBody)
	require.NoError(t, err)
	require.Equal(t, 1, env.ImageCount(), "first read counts the image")
	require.True(t, env.HasImages())

	textBody := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`)
	env.setBody(textBody)
	assert.Equal(t, 0, env.ImageCount(), "a body mutation resets the cached image count")
	assert.False(t, env.HasImages())

	env.setBody(imageBody)
	assert.Equal(t, 1, env.ImageCount(), "re-mutating back restores the recomputed count")
}

func TestBodyStatsCacheInvalidatesReasoningBytes(t *testing.T) {
	minted := encodeOpenAIReasoningSignature("rs_1", strings.Repeat("E", 6000), "scope")
	withReasoning := []byte(`{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"` + minted + `"}]}]}`)
	env, err := ParseAnthropic(withReasoning)
	require.NoError(t, err)
	sig, _ := env.routerReasoningTransportBytes()
	require.Equal(t, len(minted), sig, "router reasoning signature is measured on first read")

	plain := []byte(`{"messages":[{"role":"assistant","content":[{"type":"text","text":"hi"}]}]}`)
	env.setBody(plain)
	sig, ids := env.routerReasoningTransportBytes()
	assert.Zero(t, sig, "a body mutation clears cached reasoning signature bytes")
	assert.Zero(t, ids)
	assert.Zero(t, env.SignatureTokenSavings())
}

func TestBodyStatsDistinguishesBase64FromTotalImages(t *testing.T) {
	cases := []struct {
		name      string
		format    Format
		body      string
		wantTotal int
		wantB64   int
	}{
		{"anthropic url-source image", FormatAnthropic, `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"https://x/y.png"}}]}]}`, 1, 0},
		{"anthropic base64 image", FormatAnthropic, `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAAA"}}]}]}`, 1, 1},
		{"openai http url", FormatOpenAI, `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://x/y.png"}}]}]}`, 1, 0},
		{"openai data url", FormatOpenAI, `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`, 1, 1},
		{"gemini fileData", FormatGemini, `{"contents":[{"parts":[{"fileData":{"fileUri":"gs://x"}}]}]}`, 1, 0},
		{"gemini inlineData", FormatGemini, `{"contents":[{"parts":[{"inlineData":{"data":"AAAA"}}]}]}`, 1, 1},
		{"anthropic tool_result nested image", FormatAnthropic, `{"messages":[{"role":"user","content":[{"type":"tool_result","content":[{"type":"image","source":{"data":"AAAA"}}]}]}]}`, 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := &RequestEnvelope{body: []byte(tc.body), format: tc.format}
			stats := env.bodyStats()
			assert.Equal(t, tc.wantTotal, stats.imageTotalCount, "total image count drives capability gates")
			assert.Equal(t, tc.wantB64, stats.imageB64Count, "base64 payload count drives token repricing")
			assert.Equal(t, tc.wantTotal, env.ImageCount())
		})
	}
}

func TestBodyStatsConcurrentReads(t *testing.T) {
	var blocks []string
	for range 20 {
		blocks = append(blocks, `{"type":"image","source":{"type":"base64","data":"`+strings.Repeat("A", 128)+`"}}`)
	}
	body := []byte(`{"messages":[{"role":"user","content":[` + strings.Join(blocks, ",") + `]},{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"` + encodeOpenAIReasoningSignature("rs_1", strings.Repeat("E", 256), "scope") + `"}]}]}`)
	env, err := ParseAnthropic(body)
	require.NoError(t, err)

	wantCount := env.ImageCount()
	wantOverflow := env.ContextOverflowTokenEstimate()
	wantFull := env.FullTokenEstimate()
	env.stats.Store(nil)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 200 {
				assert.Equal(t, wantCount, env.ImageCount())
				assert.Equal(t, wantOverflow, env.ContextOverflowTokenEstimate())
				assert.Equal(t, wantFull, env.FullTokenEstimate())
				_ = env.SignatureTokenSavings()
				_ = env.HasImages()
			}
		}()
	}
	close(start)
	wg.Wait()
}

func TestBodyStatsClonePreservesMeasuredStats(t *testing.T) {
	imageBody := []byte(`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAAA"}}]}]}`)
	env, err := ParseAnthropic(imageBody)
	require.NoError(t, err)
	want := env.bodyStats()

	clone := env.Clone()
	assert.Equal(t, want, clone.bodyStats(), "a clone shares the measured stats")
	assert.Equal(t, 1, clone.ImageCount())

	clone.setBody([]byte(`{"messages":[]}`))
	assert.Equal(t, 0, clone.ImageCount())
	assert.Equal(t, 1, env.ImageCount(), "mutating the clone leaves the original cache intact")
}

func TestBodyStatsCloneUnderConcurrentReads(t *testing.T) {
	imageBody := []byte(`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAAA"}}]}]}`)
	env, err := ParseAnthropic(imageBody)
	require.NoError(t, err)
	require.Equal(t, 1, env.ImageCount())

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				clone := env.Clone()
				assert.Equal(t, 1, clone.ImageCount())
				assert.Equal(t, 1, env.ImageCount())
			}
		}()
	}
	wg.Wait()
}
