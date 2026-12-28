package translate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func TestConversationCarriesMedia_Gemini(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{
			name: "inlineData camelCase",
			body: `{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"what is this"},{"inlineData":{"mimeType":"image/png","data":"AAA"}}]}]}`,
			want: true,
		},
		{
			name: "inline_data snake_case",
			body: `{"model":"weave-auto","contents":[{"role":"user","parts":[{"inline_data":{"mime_type":"image/png","data":"AAA"}}]}]}`,
			want: true,
		},
		{
			name: "fileData",
			body: `{"model":"weave-auto","contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"gs://b/x"}}]}]}`,
			want: true,
		},
		{
			name: "file_data",
			body: `{"model":"weave-auto","contents":[{"role":"user","parts":[{"file_data":{"mime_type":"image/png","file_uri":"gs://b/x"}}]}]}`,
			want: true,
		},
		{
			name: "text only",
			body: `{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hello"}]}]}`,
			want: false,
		},
		{
			name: "no contents",
			body: `{"model":"weave-auto"}`,
			want: false,
		},
		{
			name: "media in a later content entry",
			body: `{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"AAA"}}]}]}`,
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, translate.ConversationCarriesMedia([]byte(tc.body), router.EndpointGeminiGenerate))
		})
	}
}

func TestConversationCarriesMedia_GeminiDoesNotReadChatMessages(t *testing.T) {
	body := []byte(`{"model":"weave-auto","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AAA"}}]}]}`)

	assert.False(t, translate.ConversationCarriesMedia(body, router.EndpointGeminiGenerate))
	assert.True(t, translate.ConversationCarriesMedia(body, router.EndpointOpenAIChat))
}
