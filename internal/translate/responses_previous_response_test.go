package translate_test

import (
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const responsesContinuationBodyForTest = `{"model":"gpt-5","previous_response_id":"resp_prior","input":"now add tests"}`

func TestConvertResponsesToChatCompletionsWithOptions_PreviousResponseIDStaysNative(t *testing.T) {
	body := []byte(responsesContinuationBodyForTest)
	for name, options := range map[string]translate.ResponsesConversionOptions{
		"plain":          {},
		"portable codex": {PortableCodex: true},
		"lossy rescue":   {PortableCodex: true, LossyRescue: true},
	} {
		t.Run(name, func(t *testing.T) {
			converted, err := translate.ConvertResponsesToChatCompletionsWithOptions(body, options)
			require.NoError(t, err)
			assert.True(t, converted.Requirements.NativeOnly, "the prior turns exist only upstream, so no other wire family can answer")
			assert.Equal(t, body, converted.OriginalBody)
			assert.Contains(t, converted.Report, translate.ResponseTransform{
				Code: "responses_previous_response_native_only", Action: "preserved", Path: "previous_response_id",
			})
		})
	}
}

func TestConvertResponsesToChatCompletionsWithOptions_WithoutPreviousResponseIDStaysPortable(t *testing.T) {
	for name, body := range map[string]string{
		"absent": `{"model":"gpt-5","input":"now add tests"}`,
		"empty":  `{"model":"gpt-5","previous_response_id":"","input":"now add tests"}`,
		"null":   `{"model":"gpt-5","previous_response_id":null,"input":"now add tests"}`,
		"number": `{"model":"gpt-5","previous_response_id":7,"input":"now add tests"}`,
		"object": `{"model":"gpt-5","previous_response_id":{"id":"resp_prior"},"input":"now add tests"}`,
	} {
		for _, options := range []translate.ResponsesConversionOptions{{}, {PortableCodex: true}} {
			converted, err := translate.ConvertResponsesToChatCompletionsWithOptions([]byte(body), options)
			require.NoError(t, err, name)
			assert.False(t, converted.Requirements.NativeOnly, "%s (portable codex %t)", name, options.PortableCodex)
		}
	}
}

func TestConvertResponsesToChatCompletions_PreviousResponseIDKeepsRouteDecisionProjectionPortable(t *testing.T) {
	converted, err := translate.ConvertResponsesToChatCompletions([]byte(responsesContinuationBodyForTest))
	require.NoError(t, err)
	assert.False(t, converted.Requirements.NativeOnly, "a decision-only caller serves the turn itself and holds the prior conversation")
	assert.Empty(t, converted.Report)
}
