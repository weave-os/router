package ingress_test

import (
	"testing"

	"weave-os/router/internal/ingress"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateRequestShape(t *testing.T) {
	for _, test := range []struct {
		name     string
		validate func([]byte) error
		body     string
		field    string
	}{
		{"messages missing", ingress.ValidateMessagesRequest, `{}`, "messages"},
		{"messages present", ingress.ValidateMessagesRequest, `{"messages":[{}]}`, ""},
		{"chat messages null", ingress.ValidateChatCompletionsRequest, `{"messages":null}`, "messages"},
		{"chat validates both limits", ingress.ValidateChatCompletionsRequest, `{"messages":[{}],"max_tokens":9,"max_completion_tokens":0}`, "max_completion_tokens"},
		{"chat validates older limit too", ingress.ValidateChatCompletionsRequest, `{"messages":[{}],"max_tokens":false,"max_completion_tokens":9}`, "max_tokens"},
		{"responses missing input", ingress.ValidateResponsesRequest, `{}`, "input"},
		{"responses string input", ingress.ValidateResponsesRequest, `{"input":"hi"}`, ""},
		{"responses array input", ingress.ValidateResponsesRequest, `{"input":[{}]}`, ""},
		{"responses messages defer to translation", ingress.ValidateResponsesRequest, `{"messages":[{}]}`, ""},
		{"responses continuation missing input", ingress.ValidateResponsesRequest, `{"previous_response_id":"resp_test"}`, ""},
		{"responses continuation empty string", ingress.ValidateResponsesRequest, `{"previous_response_id":"resp_test","input":""}`, ""},
		{"responses continuation empty array", ingress.ValidateResponsesRequest, `{"previous_response_id":"resp_test","input":[]}`, ""},
		{"responses continuation with input", ingress.ValidateResponsesRequest, `{"previous_response_id":"resp_test","input":"hi"}`, ""},
		{"responses continuation null input", ingress.ValidateResponsesRequest, `{"previous_response_id":"resp_test","input":null}`, "input"},
		{"responses continuation invalid limit without input", ingress.ValidateResponsesRequest, `{"previous_response_id":"resp_test","max_output_tokens":0}`, "max_output_tokens"},
		{"responses continuation invalid limit", ingress.ValidateResponsesRequest, `{"previous_response_id":"resp_test","input":"hi","max_output_tokens":-1}`, "max_output_tokens"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.validate([]byte(test.body))
			if test.field == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ingress.ErrInvalidClientRequest)
			var invalid *ingress.InvalidRequestError
			require.ErrorAs(t, err, &invalid)
			assert.Equal(t, test.field, invalid.Field)
		})
	}

	for _, validate := range []func([]byte) error{ingress.ValidateMessagesRequest, ingress.ValidateChatCompletionsRequest, ingress.ValidateResponsesRequest} {
		require.ErrorIs(t, validate([]byte(`[]`)), ingress.ErrRequestNotJSONObject)
	}
}

func TestValidateRequestTokenLimits(t *testing.T) {
	for _, test := range []struct {
		value string
		valid bool
	}{
		{"null", true}, {"1", true}, {"10000000", true}, {"4096.0", true}, {"1e3", true},
		{"0.01E+2", true}, {"100e-2", true}, {"9223372036854775807", true}, {"9223372036854775807.0", true},
		{"9.223372036854775807e18", true}, {"9223372036854775808", false}, {"9.223372036854775808e18", false},
		{"9223372036854775806.99", false}, {"1.0000000000000000001", false}, {"1e-99999", false},
		{"1e99999999999999999999", false}, {"0e10", false}, {"-1", false}, {"0", false}, {"1.5", false},
		{`"4096"`, false}, {"true", false}, {"[]", false}, {"{}", false},
	} {
		t.Run(test.value, func(t *testing.T) {
			body := `{"messages":[{}],"max_tokens":` + test.value + `}`
			err := ingress.ValidateMessagesRequest([]byte(body))
			if test.valid {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ingress.ErrInvalidClientRequest)
			}
		})
	}
}
