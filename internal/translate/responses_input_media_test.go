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

func TestConvertResponsesToChatCompletions_TranslatedImagesMatchRoutedImageCount(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[
			{"type":"message","role":"user","content":[
				{"type":"input_text","text":"compare"},
				{"type":"input_image","image_url":"` + responsesTestImage + `"},
				{"type":"input_image","image_url":"` + responsesTestImage + `"}
			]},
			{"type":"function_call","call_id":"call_1","name":"shot","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":[
				{"type":"input_image","image_url":"` + responsesTestImage + `"}
			]}
		]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.False(t, converted.Requirements.NativeOnly)

	env, err := translate.ParseOpenAI(converted.Body)
	require.NoError(t, err)
	assert.Equal(t, 3, translate.ResponsesInputImageCount(body))
	assert.Equal(t, translate.ResponsesInputImageCount(body), env.ImageCount())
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

func TestConvertResponsesToChatCompletions_ToolOutputPartsJoined(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[
			{"type":"function_call","call_id":"call_1","name":"run","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":[
				{"type":"input_text","text":"Script completed"},
				{"type":"input_text","text":"exit 0"}
			]}
		]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.False(t, converted.Requirements.NativeOnly)

	messages := gjson.GetBytes(converted.Body, "messages").Array()
	require.Len(t, messages, 2)
	assert.Equal(t, "tool", messages[1].Get("role").Str)
	assert.Equal(t, "call_1", messages[1].Get("tool_call_id").Str)
	assert.Equal(t, "Script completed\nexit 0", messages[1].Get("content").Str)
}

func TestConvertResponsesToChatCompletions_ToolOutputImagesFollowTheToolRun(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[
			{"type":"function_call","call_id":"call_1","name":"shot","arguments":"{}"},
			{"type":"function_call","call_id":"call_2","name":"ls","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":[
				{"type":"input_text","text":"captured"},
				{"type":"input_image","image_url":"` + responsesTestImage + `","detail":"low"}
			]},
			{"type":"function_call_output","call_id":"call_2","output":"a.go"},
			{"type":"message","role":"user","content":"next"}
		]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.False(t, converted.Requirements.NativeOnly)
	assert.True(t, converted.Requirements.Images)

	messages := gjson.GetBytes(converted.Body, "messages").Array()
	require.Len(t, messages, 6)
	assert.Equal(t, "assistant", messages[0].Get("role").Str)
	assert.Equal(t, "assistant", messages[1].Get("role").Str)
	assert.Equal(t, "call_1", messages[2].Get("tool_call_id").Str)
	assert.Equal(t, "captured", messages[2].Get("content").Str)
	assert.Equal(t, "call_2", messages[3].Get("tool_call_id").Str)
	assert.Equal(t, "a.go", messages[3].Get("content").Str)
	assert.Equal(t, "user", messages[4].Get("role").Str, "images follow the whole tool-output run so every result stays adjacent to its call")
	assert.Equal(t, "Images returned by tool call call_1:", messages[4].Get("content.0.text").Str)
	assert.Equal(t, responsesTestImage, messages[4].Get("content.1.image_url.url").Str)
	assert.Equal(t, "low", messages[4].Get("content.1.image_url.detail").Str)
	assert.Equal(t, "next", messages[5].Get("content").Str)
	assertReportCode(t, converted.Report, "responses_tool_output_image_hoisted")
}

func TestConvertResponsesToChatCompletions_TrailingToolOutputImageIsFlushed(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[
			{"type":"function_call","call_id":"call_1","name":"shot","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":[
				{"type":"input_image","image_url":"` + responsesTestImage + `"}
			]}
		]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)

	messages := gjson.GetBytes(converted.Body, "messages").Array()
	require.Len(t, messages, 3)
	assert.Equal(t, "tool", messages[1].Get("role").Str)
	assert.Equal(t, gjson.String, messages[1].Get("content").Type)
	assert.Empty(t, messages[1].Get("content").Str)
	assert.Equal(t, "user", messages[2].Get("role").Str)
	assert.Equal(t, responsesTestImage, messages[2].Get("content.1.image_url.url").Str)
}

func TestConvertResponsesToChatCompletions_ToolOutputImageTurnRoutesAsToolResult(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"instructions":"be brief",
		"input":[
			{"type":"message","role":"user","content":"take a screenshot"},
			{"type":"function_call","call_id":"call_1","name":"shot","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":[
				{"type":"input_image","image_url":"` + responsesTestImage + `"}
			]}
		]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)

	sent := gjson.GetBytes(converted.Body, "messages").Array()
	require.Len(t, sent, 5)
	assert.Equal(t, "user", sent[4].Get("role").Str)

	routed := gjson.GetBytes(converted.RoutingBody, "messages").Array()
	require.Len(t, routed, 5)
	assert.Equal(t, "tool", routed[4].Get("role").Str)
	assert.Equal(t, "call_1", routed[4].Get("tool_call_id").Str)
	assert.Equal(t, responsesTestImage, routed[4].Get("content.1.image_url.url").Str)
	assert.Equal(t, "take a screenshot", routed[1].Get("content").Str)

	env, err := translate.ParseOpenAI(converted.RoutingBody)
	require.NoError(t, err)
	assert.Equal(t, "tool_result", env.RoutingFeatures().LastKind)
}

func TestConvertResponsesToChatCompletions_MessageImageNeedsNoRoutingBody(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[{"type":"message","role":"user","content":[
			{"type":"input_text","text":"what colour is this?"},
			{"type":"input_image","image_url":"` + responsesTestImage + `"}
		]}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.Empty(t, converted.RoutingBody)
}

func TestConvertResponsesToChatCompletions_EachToolRunHoistsItsOwnImages(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[
			{"type":"function_call","call_id":"call_1","name":"shot","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_image","image_url":"https://example.test/one.png"}]},
			{"type":"message","role":"user","content":"again"},
			{"type":"function_call","call_id":"call_2","name":"shot","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_2","output":[{"type":"input_image","image_url":"https://example.test/two.png"}]}
		]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)

	messages := gjson.GetBytes(converted.Body, "messages").Array()
	require.Len(t, messages, 7)
	require.Len(t, messages[2].Get("content").Array(), 2)
	assert.Equal(t, "Images returned by tool call call_1:", messages[2].Get("content.0.text").Str)
	assert.Equal(t, "https://example.test/one.png", messages[2].Get("content.1.image_url.url").Str)
	assert.Equal(t, "again", messages[3].Get("content").Str)
	require.Len(t, messages[6].Get("content").Array(), 2)
	assert.Equal(t, "Images returned by tool call call_2:", messages[6].Get("content.0.text").Str)
	assert.Equal(t, "https://example.test/two.png", messages[6].Get("content.1.image_url.url").Str)

	routed := gjson.GetBytes(converted.RoutingBody, "messages").Array()
	require.Len(t, routed, 7)
	assert.Equal(t, "call_1", routed[2].Get("tool_call_id").Str)
	assert.Equal(t, "call_2", routed[6].Get("tool_call_id").Str)
}

func TestConvertResponsesToChatCompletions_SilentItemDoesNotSplitAToolRun(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[
			{"type":"function_call","call_id":"call_1","name":"shot","arguments":"{}"},
			{"type":"function_call","call_id":"call_2","name":"ls","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_image","image_url":"` + responsesTestImage + `"}]},
			{"type":"message","role":"assistant","content":[]},
			{"type":"function_call_output","call_id":"call_2","output":"a.go"}
		]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)

	messages := gjson.GetBytes(converted.Body, "messages").Array()
	require.Len(t, messages, 5)
	assert.Equal(t, "call_1", messages[2].Get("tool_call_id").Str)
	assert.Equal(t, "call_2", messages[3].Get("tool_call_id").Str)
	assert.Equal(t, "user", messages[4].Get("role").Str)
}

func TestConvertResponsesToChatCompletions_UnportableToolOutputFailsClosed(t *testing.T) {
	for name, tc := range map[string]struct {
		item string
		path string
	}{
		"image by file id": {
			item: `{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_text","text":"saved"},{"type":"input_image","file_id":"file_1"}]}`,
			path: "input.1.output.1",
		},
		"file": {
			item: `{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_text","text":"saved"},{"type":"input_file","file_id":"file_1"}]}`,
			path: "input.1.output.1",
		},
		"image with no call to attach to": {
			item: `{"type":"function_call_output","output":[{"type":"input_text","text":"saved"},{"type":"input_image","image_url":"` + responsesTestImage + `"}]}`,
			path: "input.1.output.1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{
				"model":"weave-auto",
				"input":[{"type":"function_call","call_id":"call_1","name":"save","arguments":"{}"},` + tc.item + `]
			}`)

			converted, err := translate.ConvertResponsesToChatCompletions(body)
			require.NoError(t, err)
			assert.True(t, converted.Requirements.NativeOnly)

			messages := gjson.GetBytes(converted.Body, "messages").Array()
			require.Len(t, messages, 2)
			assert.Equal(t, "saved", messages[1].Get("content").Str)
			require.Len(t, converted.Report, 1)
			assert.Equal(t, translate.ResponseTransform{
				Code: "responses_tool_output_native_only", Action: "preserved", Path: tc.path,
			}, converted.Report[0])
		})
	}
}
