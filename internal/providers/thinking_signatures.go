package providers

import (
	"errors"
	"net/http"
	"strings"
)

func AcceptsCrossModelThinkingSignatures(provider string) bool {
	return provider == ProviderAnthropic
}

var thinkingBlockSignatureRejectionPhrases = []string{
	"invalid `signature` in `thinking` block",
	"invalid signature in thinking block",
}

func IsUpstreamThinkingBlockSignatureRejection(err error) bool {
	var buffered *UpstreamErrorResponse
	if !errors.As(err, &buffered) || buffered.Status != http.StatusBadRequest {
		return false
	}
	body := strings.ToLower(string(buffered.Body))
	for _, phrase := range thinkingBlockSignatureRejectionPhrases {
		if strings.Contains(body, phrase) {
			return true
		}
	}
	return false
}
