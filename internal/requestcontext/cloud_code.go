package requestcontext

import (
	"net/http"
	"strings"
)

const (
	CloudCodeAuthorizationHeader = "X-Weave-Cloud-Code-Authorization"
	CloudCodeProjectHeader       = "X-Weave-Cloud-Code-Project"
	CloudCodeModelHeader         = "X-Weave-Cloud-Code-Model"
)

func CloudCodeSubscriptionCreds(headers http.Header) *Credentials {
	token, found := strings.CutPrefix(headers.Get(CloudCodeAuthorizationHeader), "Bearer ")
	token = strings.TrimSpace(token)
	if !found || token == "" {
		return nil
	}
	return &Credentials{APIKey: []byte(token), Source: SourceGoogleSubscription, OAuth: true}
}
