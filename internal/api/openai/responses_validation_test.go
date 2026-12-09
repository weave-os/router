package openai_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/api/openai"

	"github.com/stretchr/testify/assert"
	"github.com/tidwall/gjson"
)

func TestResponsesHandlerValidation(t *testing.T) {
	const path = "/v1/responses"
	svc := &openAIValidationService{}
	handler := openai.ResponsesHandler(svc, nil, validationVocab)
	invalid := []string{`{}`, `{"input":null}`, `{"input":""}`, `{"input":[]}`, `{"input":{}}`, `{"input":5}`}
	invalid = append(invalid, `{"previous_response_id":"resp_test"}`, `{"previous_response_id":"resp_test","input":[]}`)
	invalid = append(invalid, invalidTokenBodies(`{"input":"hi",`, "max_output_tokens")...)
	assertOpenAIValidationRejections(t, path, handler, svc, invalid)

	const continuationBody = `{"previous_response_id":"resp_test","input":"hi"}`
	svc.bodies = nil
	rec := serveOpenAIValidation(t, path, handler, continuationBody)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{continuationBody}, svc.bodies)

	const messagesBody = `{"messages":[{"role":"user","content":"hi"}]}`
	svc.bodies = nil
	rec = serveOpenAIValidation(t, path, handler, messagesBody)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	assert.Equal(t, "Unsupported parameter: 'messages'. In the Responses API, this parameter has moved to 'input'. Try again with the new parameter, or POST this body to /v1/chat/completions.", gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
	assert.Equal(t, []string{messagesBody}, svc.bodies)
}
