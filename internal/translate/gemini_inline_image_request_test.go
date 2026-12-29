package translate_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"
)

func TestPrepareGemini_OpenAIImageByteParity(t *testing.T) {
	prefix := strings.Repeat("AAAA", 2047)
	contiguous := prefix + "AAAAYWI="
	const image = `{"type":"image_url","image_url":{"url":`
	body := []byte(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":[` +
		`{"type":"text","text":"before"},` +
		image + `"data:image/png;base64,` + prefix + `YQ==AAAA"}},` +
		image + `"data:;base64,YR=="}},` +
		image + `"data:image/webp;base64,` + contiguous + `"}},` +
		image + `"data:image/png;base64,` + prefix + `\r\nYWI="}},` +
		image + `"https://example.invalid/image.png","url":"data:image/png;base64,YQ=="}},` +
		image + `"data:image/gif;base64,YQ==","url":"https://example.invalid/image.gif"}},` +
		`{"type":"text","text":"after"}]}]}`)
	original := bytes.Clone(body)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	opts := translate.EmitOptions{TargetModel: "gemini-2.5-pro"}
	want := providers.PreparedRequest{
		Body: []byte(`{"contents":[{"role":"user","parts":[{"text":"before"},` +
			`{"inlineData":{"mimeType":"image/jpeg","data":"YR=="}},` +
			`{"inlineData":{"mimeType":"image/webp","data":"` + contiguous + `"}},` +
			`{"inlineData":{"mimeType":"image/png","data":"` + prefix + `\u000d\u000aYWI="}},` +
			`{"inlineData":{"mimeType":"image/gif","data":"YQ=="}},{"text":"after"}]}]}`),
		Headers: http.Header{http.CanonicalHeaderKey(translate.GeminiStreamHintHeader): {"true"}},
	}
	got, err := env.PrepareGemini(nil, opts)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, original, body)

	again, err := env.PrepareGemini(nil, opts)
	require.NoError(t, err)
	got.Body[0] = '!'
	require.Equal(t, want, again)
	require.Equal(t, original, body)

	for raw, detail := range map[string]string{
		`{"messages":[}`:                     "invalid JSON",
		`{"messages":[],"\u006dessages":[]}`: `duplicate top-level key "messages"`,
	} {
		_, err := translate.ParseOpenAI([]byte(raw))
		require.ErrorIs(t, err, translate.ErrNotJSONObject)
		require.EqualError(t, err, translate.ErrNotJSONObject.Error()+": "+detail)
	}
}
