package trafficcapture

import (
	"errors"
	"net/url"
	"strings"
)

type credentialQueryKey string

const (
	queryAPIKey            credentialQueryKey = "api_key"
	queryAPIKeyCompact     credentialQueryKey = "apikey"
	queryAccessToken       credentialQueryKey = "access_token"
	queryAuthToken         credentialQueryKey = "auth_token"
	queryAuthorization     credentialQueryKey = "authorization"
	queryClientSecret      credentialQueryKey = "client_secret"
	queryCredential        credentialQueryKey = "credential"
	queryCredentials       credentialQueryKey = "credentials"
	queryIDToken           credentialQueryKey = "id_token"
	queryKey               credentialQueryKey = "key"
	queryPassword          credentialQueryKey = "password"
	querySecret            credentialQueryKey = "secret"
	querySignature         credentialQueryKey = "signature"
	querySig               credentialQueryKey = "sig"
	queryToken             credentialQueryKey = "token"
	queryRefreshToken      credentialQueryKey = "refresh_token"
	queryXAPIKey           credentialQueryKey = "x_api_key"
	queryXGoogAPIKey       credentialQueryKey = "x_goog_api_key"
	queryXAMZCredential    credentialQueryKey = "x_amz_credential"
	queryXAMZSecurityToken credentialQueryKey = "x_amz_security_token"
	queryXAMZSignature     credentialQueryKey = "x_amz_signature"
	queryXGoogCredential   credentialQueryKey = "x_goog_credential"
	queryXGoogSignature    credentialQueryKey = "x_goog_signature"
)

func RedactURL(rawURL string) string {
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return "[REDACTED URL]"
	}
	if parsedURL.User != nil {
		parsedURL.User = url.User("[REDACTED]")
	}
	if parsedURL.RawQuery != "" {
		queryParts := strings.Split(parsedURL.RawQuery, "&")
		for index, queryPart := range queryParts {
			rawKey, _, _ := strings.Cut(queryPart, "=")
			key, err := url.QueryUnescape(rawKey)
			if err != nil {
				parsedURL.RawQuery = "[REDACTED]"
				break
			}
			if isCredentialQueryKey(key) {
				queryParts[index] = rawKey + "=%5BREDACTED%5D"
			}
		}
		if parsedURL.RawQuery != "[REDACTED]" {
			parsedURL.RawQuery = strings.Join(queryParts, "&")
		}
	}
	return parsedURL.String()
}

func RedactRequestError(err error) string {
	if err == nil {
		return ""
	}
	_, redacted := redactURLError(err)
	var requestURLError *url.Error
	if errors.As(redacted, &requestURLError) {
		return requestURLError.Error()
	}
	return redacted.Error()
}

type redactedSingleError struct {
	message string
	cause   error
	matchIs func(error) bool
}

func (e *redactedSingleError) Error() string {
	return e.message
}

func (e *redactedSingleError) Unwrap() error {
	return e.cause
}

func (e *redactedSingleError) Is(target error) bool {
	if e.matchIs != nil && e.matchIs(target) {
		return true
	}
	return false
}

type redactedMultiError struct {
	message  string
	children []error
}

func (e *redactedMultiError) Error() string {
	return e.message
}

func (e *redactedMultiError) Unwrap() []error {
	return e.children
}

func RedactURLError(err error) error {
	_, redacted := redactURLError(err)
	return redacted
}

func redactURLError(err error) (bool, error) {
	if err == nil {
		return false, nil
	}
	if direct, ok := err.(*url.Error); ok {
		return redactDirectURLError(direct)
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		return redactMultiURLError(err, multi.Unwrap())
	}
	if single, ok := err.(interface{ Unwrap() error }); ok {
		return redactSingleURLError(err, single.Unwrap())
	}
	var asURLError *url.Error
	if errors.As(err, &asURLError) {
		return redactSingleURLError(err, asURLError)
	}
	return false, err
}

func redactDirectURLError(direct *url.Error) (bool, error) {
	redactedURL := RedactURL(direct.URL)
	innerChanged, redactedInner := redactURLError(direct.Err)
	if redactedURL == direct.URL && !innerChanged {
		return false, direct
	}
	return true, &url.Error{
		Op:  direct.Op,
		URL: redactedURL,
		Err: redactedInner,
	}
}

func redactMultiURLError(outer error, children []error) (bool, error) {
	redactedChildren := make([]error, len(children))
	changed := false
	message := outer.Error()
	for index, child := range children {
		childChanged, redactedChild := redactURLError(child)
		redactedChildren[index] = redactedChild
		if childChanged {
			changed = true
			message = replaceRedactedMessage(message, child, redactedChild)
		}
	}
	if !changed {
		return false, outer
	}
	return true, &redactedMultiError{
		message:  message,
		children: redactedChildren,
	}
}

func redactSingleURLError(outer, inner error) (bool, error) {
	changed, redactedInner := redactURLError(inner)
	if !changed {
		return false, outer
	}
	var matchIs func(error) bool
	if matcher, ok := outer.(interface{ Is(error) bool }); ok {
		matchIs = matcher.Is
	}
	return true, &redactedSingleError{
		message: replaceRedactedMessage(outer.Error(), inner, redactedInner),
		cause:   redactedInner,
		matchIs: matchIs,
	}
}

func replaceRedactedMessage(message string, original, redacted error) string {
	updated := strings.ReplaceAll(message, original.Error(), redacted.Error())
	var origURLErr *url.Error
	if errors.As(original, &origURLErr) && origURLErr.URL != "" {
		updated = strings.ReplaceAll(updated, origURLErr.URL, RedactURL(origURLErr.URL))
	}
	return updated
}

func isCredentialQueryKey(key string) bool {
	switch credentialQueryKey(strings.ToLower(strings.ReplaceAll(key, "-", "_"))) {
	case queryAPIKey, queryAPIKeyCompact, queryAccessToken,
		queryAuthToken, queryAuthorization, queryClientSecret,
		queryCredential, queryCredentials, queryIDToken,
		queryKey, queryPassword, querySecret, querySignature,
		querySig, queryToken, queryRefreshToken, queryXAPIKey,
		queryXGoogAPIKey, queryXAMZCredential, queryXAMZSecurityToken,
		queryXAMZSignature, queryXGoogCredential, queryXGoogSignature:
		return true
	default:
		return false
	}
}
