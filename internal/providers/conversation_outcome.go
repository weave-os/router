package providers

import (
	"errors"
	"fmt"
	"net/http"
)

var ErrConversationOutcomeUnknown = errors.New("upstream conversation outcome is unknown")

const (
	ConversationOutcomeUnknownCode    = "conversation_outcome_unknown"
	ConversationOutcomeUnknownMessage = "The upstream may have appended this turn to the conversation. Check the conversation before submitting the turn again."
)

func ConversationOutcomeUnknown(cause error) error {
	return &UpstreamErrorResponse{
		Status:  http.StatusBadGateway,
		Headers: http.Header{"Content-Type": {"application/json"}, "X-Should-Retry": {"false"}},
		Body:    []byte(fmt.Sprintf(`{"error":{"type":"server_error","code":%q,"message":%q}}`, ConversationOutcomeUnknownCode, ConversationOutcomeUnknownMessage)),
		Cause:   errors.Join(ErrConversationOutcomeUnknown, cause),
	}
}
