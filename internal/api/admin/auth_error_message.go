package admin

import "strings"

func publicAuthErrorMessage(err error) string {
	message := strings.TrimSpace(err.Error())
	message = strings.ReplaceAll(message, ": auth: ", ": ")
	message = strings.TrimPrefix(message, "auth: ")
	message = strings.TrimSpace(message)
	if message == "" || message == "auth:" {
		return "Invalid request."
	}
	return message
}
