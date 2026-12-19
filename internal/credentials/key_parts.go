package credentials

import "weave-os/router/internal/auth"

func KeyParts(apiKey []byte) (prefix, suffix string) {
	return auth.APITokenDisplayParts(string(apiKey))
}
