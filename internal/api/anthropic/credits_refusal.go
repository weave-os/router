package anthropic

import (
	"errors"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/refusal"
)

func weaveCreditsDisabledMessage(err error) string {
	var missingSubscriber *credentials.MissingSubscriberAllowanceError
	if errors.As(err, &missingSubscriber) {
		return missingSubscriber.UserMessage()
	}
	return refusal.WeaveCreditsDisabled.Contract().Message
}
