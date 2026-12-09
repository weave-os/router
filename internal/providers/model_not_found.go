package providers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
)

func IsUpstreamModelNotFoundBody(err error) bool {
	var buffered *UpstreamErrorResponse
	if !errors.As(err, &buffered) || buffered.Status != http.StatusNotFound || !gjson.ValidBytes(buffered.Body) {
		return false
	}
	for _, path := range []string{"error.code", "code"} {
		if gjson.GetBytes(buffered.Body, path).String() == "model_not_found" {
			return true
		}
	}
	for _, path := range []string{"error.type", "type"} {
		if gjson.GetBytes(buffered.Body, path).String() == string(ProviderErrorTypeNotFound) {
			message := gjson.GetBytes(buffered.Body, "error.message").String()
			if message == "" {
				message = gjson.GetBytes(buffered.Body, "message").String()
			}
			return strings.HasPrefix(message, "model:")
		}
	}
	return false
}

