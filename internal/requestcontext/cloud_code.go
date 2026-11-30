package requestcontext

import (
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
)

const (
	CloudCodeAuthorizationHeader = "X-Weave-Cloud-Code-Authorization"
	CloudCodeProjectHeader       = "X-Weave-Cloud-Code-Project"
)

func CloudCodeSignInToken(authorization string) string {
	token, found := strings.CutPrefix(authorization, "Bearer ")
	token = strings.TrimSpace(token)
	if !found || auth.HasAPIKeyPrefix(token) {
		return ""
	}
	return token
}

func CloudCodeSubscriptionCreds(headers http.Header) *Credentials {
	token := CloudCodeSignInToken(headers.Get(CloudCodeAuthorizationHeader))
	if token == "" {
		return nil
	}
	return &Credentials{APIKey: []byte(token), Source: SourceGoogleSubscription, OAuth: true}
}
