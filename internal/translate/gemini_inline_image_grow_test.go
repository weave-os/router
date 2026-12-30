package translate_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/translate"
)

func TestPrepareGemini_OpenAIImageGrowByteParity(t *testing.T) {
	encoded := strings.Repeat("AAAA", 1<<20)
	body := []byte(`{"model":"gpt-4o","stream":true,"messages":[` +
		`{"role":"user","content":[{"type":"text","text":"before"},` +
		`{"type":"image_url","image_url":{"detail":"high"},"image_url":{"url":"data:image\/svg+xml;charset=\"x<&\"\t\u2028;base64,` +
		encoded + `\r\n\u0041\u0041\/A"}},` +
		`{"type":"image_url","image_url":{"url":"https://example.invalid/image.png"},"image_url":{"url":"data:image/png;base64,YQ=="}},` +
		`{"type":"image_url","image_url":{"url":"data:;base64,YR=="}}]},` +
		`{"role":"user","content":"after"}]}`)
	original := bytes.Clone(body)
	want := []byte(`{"contents":[{"role":"user","parts":[{"text":"before"},` +
		`{"inlineData":{"mimeType":"image/svg+xml;charset=\"x<&\"\u0009\u2028","data":"` + encoded + `\u000d\u000aAA/A"}},` +
		`{"inlineData":{"mimeType":"image/jpeg","data":"YR=="}},{"text":"after"}]}]}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	opts := translate.EmitOptions{TargetModel: "gemini-2.5-pro"}
	got, err := env.PrepareGemini(nil, opts)
	require.NoError(t, err)
	require.True(t, bytes.Equal(want, got.Body), "Gemini body differs from the expected bytes")
	require.Equal(t, "true", got.Headers.Get(translate.GeminiStreamHintHeader))
	require.True(t, bytes.Equal(original, body), "prepare changed the OpenAI body")

	again, err := env.PrepareGemini(nil, opts)
	require.NoError(t, err)
	got.Body[0] = '!'
	require.True(t, bytes.Equal(want, again.Body), "prepared bodies share mutable bytes")
	require.True(t, bytes.Equal(original, body), "prepared body shares bytes with the input")
}
