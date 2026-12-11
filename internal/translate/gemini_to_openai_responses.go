package translate

import (
	"net/http"

	"weave-os/router/internal/providers"
)

func (e *RequestEnvelope) PrepareOpenAIResponsesFromGemini(in http.Header, opts EmitOptions) (providers.PreparedRequest, error) {
	chat, err := e.openAIChatEnvelopeFromGemini()
	if err != nil {
		return providers.PreparedRequest{}, err
	}
	return chat.PrepareOpenAIResponses(in, opts)
}
