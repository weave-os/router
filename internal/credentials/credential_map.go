package credentials

import (
	"bytes"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func usableExternalKey(key *auth.ExternalAPIKey) bool {
	return !providers.IsRetired(key.Provider) && (len(key.Plaintext) > 0 || key.CredentialError != nil)
}

func BuildCredentialsMap(keys []*auth.ExternalAPIKey) map[string]*requestcontext.Credentials {
	m := make(map[string]*requestcontext.Credentials, len(keys))
	for _, key := range keys {
		if !usableExternalKey(key) {
			continue
		}
		primary := key.Plaintext
		var backups [][]byte
		if key.AuthType == auth.AuthTypeBearer && bytes.Contains(key.Plaintext, []byte("\n")) {
			lines := bytes.Split(key.Plaintext, []byte("\n"))
			primary, backups = lines[0], lines[1:]
		}
		m[key.Provider] = &requestcontext.Credentials{
			APIKey:       primary,
			BYOKProvider: key.Provider,
			BackupKeys:   backups,
			Source:       requestcontext.SourceBYOK,
			BaseURL:      key.BaseURL,
			ModelAliases: wireModelAliases(key.ModelAliases),

			IdentityHeader:         key.IdentityHeader,
			IdentityHeaderFormat:   key.IdentityHeaderFormat,
			ForwardedClientHeaders: append([]string(nil), key.ForwardedClientHeaders...),
			BaggageHeader:          key.BaggageHeader,
			AuthType:               key.AuthType,
			FundingPriority:        key.FundingPriority,
			CredentialError:        key.CredentialError,
			PrincipalID:            strings.Join([]string{"external-key", key.ID, key.AuthAccount, key.AuthUser}, ":"),
			ExternalKeyID:          key.ID,
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func wireModelAliases(aliases map[string]string) map[string]string {
	if aliases == nil {
		return nil
	}
	out := make(map[string]string, len(aliases))
	for model, alias := range aliases {
		if !router.IsRoutingModel(alias) {
			out[model] = alias
		}
	}
	return out
}
