package credentials

import (
	"errors"
	"net/http"
	"strings"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
)

func AnthropicSubscriptionModelRejected(err error) bool {
	var upstream *providers.UpstreamErrorResponse
	if !errors.As(err, &upstream) || upstream.Status != http.StatusNotFound {
		return false
	}
	return jsonpath.GetBytes(upstream.Body, "error.type").String() == "not_found_error" &&
		strings.HasPrefix(strings.ToLower(jsonpath.GetBytes(upstream.Body, "error.message").String()), "model:")
}
