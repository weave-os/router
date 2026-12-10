package translate

import (
	"fmt"
	"net/http"

	"github.com/tidwall/gjson"
)

func anthropicErrorTypeForStatus(status int) string {
	switch {
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status == http.StatusServiceUnavailable:
		return "overloaded_error"
	case status >= 500:
		return "api_error"
	case status == http.StatusBadRequest:
		return "invalid_request_error"
	case status == http.StatusUnauthorized:
		return "authentication_error"
	case status == http.StatusForbidden:
		return "permission_error"
	case status == http.StatusNotFound:
		return "not_found_error"
	default:
		return "api_error"
	}
}

func anthropicErrorTypeForGoogleRPCStatus(status string) string {
	switch status {
	case "RESOURCE_EXHAUSTED":
		return "rate_limit_error"
	case "UNAVAILABLE", "DEADLINE_EXCEEDED":
		return "overloaded_error"
	case "INVALID_ARGUMENT", "FAILED_PRECONDITION", "OUT_OF_RANGE":
		return "invalid_request_error"
	case "UNAUTHENTICATED":
		return "authentication_error"
	case "PERMISSION_DENIED":
		return "permission_error"
	case "NOT_FOUND":
		return "not_found_error"
	default:
		return ""
	}
}

func anthropicErrorTypeForUpstreamBody(body []byte) string {
	if status := gjson.GetBytes(body, "error.status").String(); status != "" {
		if errType := anthropicErrorTypeForGoogleRPCStatus(status); errType != "" {
			return errType
		}
	}
	if code := gjson.GetBytes(body, "error.code").Int(); code > 0 {
		return anthropicErrorTypeForStatus(int(code))
	}
	return "api_error"
}

func upstreamErrorMessage(body string, status int) string {
	if body != "" {
		if m := gjson.Get(body, "error.message"); m.Exists() && m.String() != "" {
			return m.String()
		}
		if m := gjson.Get(body, "message"); m.Exists() && m.String() != "" {
			return m.String()
		}
	}
	return fmt.Sprintf("upstream provider returned HTTP %d", status)
}
