package providers

import (
	"bytes"
	"errors"
	"net/http"
	"strings"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/sse"
)

const CyberPolicyErrorCode = "cyber_policy"

const CyberPolicyRefusalMessage = "This content was flagged for possible cybersecurity risk."

const cyberPolicyRefusalPhrase = "flagged for possible cybersecurity risk"

func ContainsCyberPolicyRefusal(b []byte) bool {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '{' {
		return cyberPolicyRefusalPayload(b)
	}
	for len(b) > 0 {
		event, n := sse.SplitNext(b)
		if n == 0 {
			event, n = b, len(b)
		}
		eventType, payload := sse.ParseJSONEvent(event)
		if (string(eventType) == "error" && namesCyberPolicyRefusal(string(payload))) || cyberPolicyRefusalPayload(payload) {
			return true
		}
		b = b[n:]
	}
	return false
}

func cyberPolicyRefusalPayload(payload []byte) bool {
	if jsonpath.GetBytes(payload, "type").Str == "error" {
		return namesCyberPolicyRefusal(string(payload))
	}
	return namesCyberPolicyRefusal(jsonpath.GetBytes(payload, "error").Raw) ||
		namesCyberPolicyRefusal(jsonpath.GetBytes(payload, "response.error").Raw)
}

func namesCyberPolicyRefusal(errorJSON string) bool {
	lower := strings.ToLower(errorJSON)
	return strings.Contains(lower, cyberPolicyRefusalPhrase) ||
		strings.Contains(lower, `"`+CyberPolicyErrorCode+`"`)
}

func IsUpstreamCyberPolicyRefusal(err error) bool {
	var buffered *UpstreamErrorResponse
	if !errors.As(err, &buffered) {
		return false
	}
	return ContainsCyberPolicyRefusal(buffered.Body)
}

func CyberPolicyRefusalError() *UpstreamErrorResponse {
	return &UpstreamErrorResponse{
		Status: http.StatusBadRequest,
		Body: []byte(`{"error":{"message":"` + CyberPolicyRefusalMessage +
			`","type":"invalid_request_error","code":"` + CyberPolicyErrorCode + `"}}`),
	}
}
