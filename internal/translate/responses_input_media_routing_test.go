package translate_test

import (
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertResponsesToChatCompletions_RoutingFeaturesSeeTranslatedImages(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[{"type":"message","role":"user","content":[
			{"type":"input_text","text":"compare these screenshots"},
			{"type":"input_image","image_url":"` + responsesTestImage + `"},
			{"type":"input_image","image_url":"` + responsesTestImage + `"}
		]}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)

	env, err := translate.ParseOpenAI(converted.Body)
	require.NoError(t, err)
	feats := env.RoutingFeatures()
	assert.True(t, feats.HasImages)
	assert.Equal(t, 2, feats.ImageCount)
	assert.Equal(t, "compare these screenshots", feats.OnlyUserMessageText)
	assert.Equal(t, "compare these screenshots", feats.LastPreview)
}

func TestConvertResponsesToChatCompletions_TextOnlyRequestHasNoImageFeatures(t *testing.T) {
	body := []byte(`{
		"model":"weave-auto",
		"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)

	env, err := translate.ParseOpenAI(converted.Body)
	require.NoError(t, err)
	feats := env.RoutingFeatures()
	assert.False(t, feats.HasImages)
	assert.Zero(t, feats.ImageCount)
}

func TestConvertResponsesToChatCompletions_LargeImageIsSizedAsAnImage(t *testing.T) {
	const imageBytes = 4 << 20
	image := "data:image/png;base64," + strings.Repeat("A", imageBytes)

	for name, input := range map[string]string{
		"message": `[{"type":"message","role":"user","content":[
			{"type":"input_text","text":"describe this"},
			{"type":"input_image","image_url":"` + image + `"}
		]}]`,
		"tool output": `[
			{"type":"function_call","call_id":"call_1","name":"shot","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":[
				{"type":"input_image","image_url":"` + image + `"}
			]}
		]`,
	} {
		t.Run(name, func(t *testing.T) {
			converted, err := translate.ConvertResponsesToChatCompletions([]byte(`{"model":"weave-auto","input":` + input + `}`))
			require.NoError(t, err)
			require.Greater(t, len(converted.Body), imageBytes)

			env, err := translate.ParseOpenAI(converted.Body)
			require.NoError(t, err)
			assert.Less(t, env.ContextOverflowTokenEstimate(), 5000)
			assert.Less(t, env.FullTokenEstimate(), 5000)
		})
	}
}
