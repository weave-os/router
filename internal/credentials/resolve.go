package credentials

import (
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

type Suppression struct {
	Claude bool
	Codex  bool
	Google bool
}

type Resolution struct {
	Credentials         *requestcontext.Credentials
	Clear               bool
	InboundSubscription bool
}

func Resolve(facts requestcontext.RequestFacts, provider string, skip Suppression) Resolution {
	byok := BuildCredentialsMap(facts.ExternalKeys)
	if byok[provider] != nil && byok[provider].FundingPriority == auth.FundingPriorityKeyFirst && !facts.ByokFeeUnpayable {
		return Resolution{Credentials: byok[provider]}
	}
	suppressed := provider == providers.ProviderAnthropic && skip.Claude ||
		provider == providers.ProviderOpenAI && skip.Codex ||
		provider == providers.ProviderGoogle && skip.Google
	if !suppressed {
		var stored *requestcontext.Credentials
		switch provider {
		case providers.ProviderAnthropic:
			stored = requestcontext.SubscriptionCredsFromToken(strings.TrimSpace(facts.AnthropicSubscription))
		case providers.ProviderOpenAI:
			stored = requestcontext.CodexSubscriptionCreds(facts.OpenAISubscription, facts.OpenAIAccountID)
		case providers.ProviderGoogle:
			stored = requestcontext.CloudCodeSubscriptionCreds(facts.Headers)
		}
		if stored != nil {
			return Resolution{Credentials: stored}
		}
		if provider == providers.ProviderAnthropic || provider == providers.ProviderOpenAI {
			if inbound := requestcontext.ExtractClientCredentials(provider, facts.Headers); inbound != nil && inbound.OAuth {
				return Resolution{Credentials: inbound, InboundSubscription: true}
			}
		}
	}
	creds := byok[provider]
	if creds == nil && !facts.RouterKeyed() {
		client := inboundClientCredentials(provider, facts.Headers)
		if client != nil && client.OAuth && suppressed {
			client = nil
		}
		creds = client
	}
	if creds != nil {
		return Resolution{Credentials: creds}
	}
	return Resolution{Clear: shouldClearCredentials(provider, suppressed)}
}

func shouldClearCredentials(provider string, suppressed bool) bool {
	return suppressed || !providers.AcceptsInboundCredentials(provider)
}

func inboundClientCredentials(provider string, headers http.Header) *requestcontext.Credentials {
	if !providers.AcceptsInboundCredentials(provider) {
		return nil
	}
	return requestcontext.ExtractClientCredentials(provider, headers)
}

func KeyFirst(keys []*auth.ExternalAPIKey, provider string) bool {
	keyFirst := false
	for _, key := range keys {
		if key.Provider == provider && (len(key.Plaintext) > 0 || key.CredentialError != nil) {
			keyFirst = key.FundingPriority == auth.FundingPriorityKeyFirst
		}
	}
	return keyFirst
}
