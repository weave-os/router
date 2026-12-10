package translate_test

import (
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const responsesTestImage = "data:image/png;base64,iVBORw0KGgo="

func TestConvertResponsesToChatCompletions_UserImageProjected(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[{"type":"message","role":"user","content":[
			{"type":"input_text","text":"what colour is this?"},
			{"type":"input_image","image_url":"` + responsesTestImage + `","detail":"high"}
		]}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.False(t, converted.Requirements.NativeOnly)
	assert.True(t, converted.Requirements.Images)

	content := gjson.GetBytes(converted.Body, "messages.0.content").Array()
	require.Len(t, content, 2)
	assert.Equal(t, "text", content[0].Get("type").Str)
	assert.Equal(t, "what colour is this?", content[0].Get("text").Str)
	assert.Equal(t, "image_url", content[1].Get("type").Str)
	assert.Equal(t, responsesTestImage, content[1].Get("image_url.url").Str)
	assert.Equal(t, "high", content[1].Get("image_url.detail").Str)
	assertReportCode(t, converted.Report, "responses_message_image_projected")
}

func TestConvertResponsesToChatCompletions_RolelessImageMessageProjected(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[{"type":"message","content":[{"type":"input_image","image_url":"https://example.test/one.png"}]}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.False(t, converted.Requirements.NativeOnly)

	messages := gjson.GetBytes(converted.Body, "messages").Array()
	require.Len(t, messages, 1)
	assert.Equal(t, "user", messages[0].Get("role").Str)
	assert.Equal(t, "https://example.test/one.png", messages[0].Get("content.0.image_url.url").Str)
	assert.False(t, messages[0].Get("content.0.image_url.detail").Exists())
}

func TestConvertResponsesToChatCompletions_ImageAndTextKeepRequestOrder(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[{"type":"message","role":"user","content":[
			{"type":"input_image","image_url":"https://example.test/before.png"},
			{"type":"input_text","text":"versus"},
			{"type":"input_image","image_url":"https://example.test/after.png"}
		]}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)

	content := gjson.GetBytes(converted.Body, "messages.0.content").Array()
	require.Len(t, content, 3)
	assert.Equal(t, "https://example.test/before.png", content[0].Get("image_url.url").Str)
	assert.Equal(t, "versus", content[1].Get("text").Str)
	assert.Equal(t, "https://example.test/after.png", content[2].Get("image_url.url").Str)
}

func TestConvertResponsesToChatCompletions_AdjacentTextStaysOnePart(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[{"type":"message","role":"user","content":[
			{"type":"input_text","text":"hello "},
			{"type":"input_text","text":"world"},
			{"type":"input_image","image_url":"https://example.test/one.png"},
			{"type":"input_text","text":"after"}
		]}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)

	content := gjson.GetBytes(converted.Body, "messages.0.content").Array()
	require.Len(t, content, 3)
	assert.Equal(t, "hello world", content[0].Get("text").Str)
	assert.Equal(t, "image_url", content[1].Get("type").Str)
	assert.Equal(t, "after", content[2].Get("text").Str)
}

func TestConvertResponsesToChatCompletions_PortableImageSurvivesBesideUnportableMedia(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[{"type":"message","role":"user","content":[
			{"type":"input_text","text":"compare"},
			{"type":"input_image","image_url":"https://example.test/one.png"},
			{"type":"input_file","file_id":"file_1"}
		]}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.True(t, converted.Requirements.NativeOnly)

	content := gjson.GetBytes(converted.Body, "messages.0.content").Array()
	require.Len(t, content, 2)
	assert.Equal(t, "compare", content[0].Get("text").Str)
	assert.Equal(t, "https://example.test/one.png", content[1].Get("image_url.url").Str)
	assert.Equal(t, []translate.ResponseTransform{
		{Code: "responses_message_content_native_only", Action: "preserved", Path: "input.0.content.2"},
		{Code: "responses_message_image_projected", Action: "projected", Path: "input.0.content.1"},
	}, converted.Report)
}

func TestConvertResponsesToChatCompletions_TextOnlyPartsStayOneString(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[{"type":"message","role":"user","content":[
			{"type":"input_text","text":"hello "},
			{"type":"input_text","text":"world"}
		]}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.False(t, converted.Requirements.NativeOnly)
	assert.False(t, converted.Requirements.Images)
	assert.Equal(t, "hello world", gjson.GetBytes(converted.Body, "messages.0.content").Str)
	assert.Empty(t, converted.Report)
}

func TestConvertResponsesToChatCompletions_UnportableMessageMediaFailsClosed(t *testing.T) {
	for name, part := range map[string]string{
		"image by file id":       `{"type":"input_image","file_id":"file_1"}`,
		"image without a source": `{"type":"input_image"}`,
		"file":                   `{"type":"input_file","file_id":"file_1"}`,
		"audio":                  `{"type":"input_audio","input_audio":{"data":"QQ==","format":"wav"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{
				"model":"weave-auto",
				"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"read this"},` + part + `]}]
			}`)

			converted, err := translate.ConvertResponsesToChatCompletions(body)
			require.NoError(t, err)
			assert.True(t, converted.Requirements.NativeOnly)
			assert.Equal(t, "read this", gjson.GetBytes(converted.Body, "messages.0.content").Str)
			require.Len(t, converted.Report, 1)
			assert.Equal(t, translate.ResponseTransform{
				Code: "responses_message_content_native_only", Action: "preserved", Path: "input.0.content.1",
			}, converted.Report[0])
		})
	}
}

func TestConvertResponsesToChatCompletions_ImageOutsideAUserMessageFailsClosed(t *testing.T) {
	for _, role := range []string{"assistant", "developer", "system"} {
		t.Run(role, func(t *testing.T) {
			body := []byte(`{
				"model":"weave-auto",
				"input":[
					{"type":"message","role":"user","content":"draw a cat"},
					{"type":"message","role":"` + role + `","content":[
						{"type":"output_text","text":"here it is"},
						{"type":"input_image","image_url":"` + responsesTestImage + `"}
					]}
				]
			}`)

			converted, err := translate.ConvertResponsesToChatCompletions(body)
			require.NoError(t, err)
			assert.True(t, converted.Requirements.NativeOnly)
			assert.Equal(t, role, gjson.GetBytes(converted.Body, "messages.1.role").Str)
			assert.Equal(t, "here it is", gjson.GetBytes(converted.Body, "messages.1.content").Str)
			assert.Equal(t, []translate.ResponseTransform{
				{Code: "responses_message_content_native_only", Action: "preserved", Path: "input.1.content.1"},
			}, converted.Report)
		})
	}
}
