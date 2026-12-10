package admin

import (
	"errors"
	"strings"

	"weave-os/router/internal/auth"
)

func publicAuthErrorMessage(err error) string {
	if errors.Is(err, auth.ErrInvalidKeypairAuth) {
		return "Invalid keypair authentication configuration."
	}
	message := strings.TrimSpace(err.Error())
	message = strings.ReplaceAll(message, ": auth: ", ": ")
	message = strings.TrimPrefix(message, "auth: ")
	message = strings.TrimSpace(message)
	if message == "" || message == "auth:" {
		return "Invalid request."
	}
	return message
}
