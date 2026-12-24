package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
)

const bearerPoolPrefix = "byok-pool-v1:"

var ErrInvalidBearerKeys = errors.New("provide up to three distinct bearer keys, one per line, each longer than 12 characters")

func normalizeBearerKeys(raw string) (string, error) {
	if !strings.Contains(raw, "\n") {
		return raw, nil
	}
	keys := strings.Split(raw, "\n")
	if len(keys) > 3 {
		return "", ErrInvalidBearerKeys
	}
	seen := make(map[string]struct{}, len(keys))
	for i, value := range keys {
		key := strings.TrimSpace(value)
		_, duplicate := seen[key]
		if len(key) <= 12 || duplicate || strings.ContainsAny(key, "\r\x00") {
			return "", ErrInvalidBearerKeys
		}
		seen[key] = struct{}{}
		keys[i] = key
	}
	return strings.Join(keys, "\n"), nil
}

func encryptProviderSecret(enc Encryptor, raw, externalID, provider string, authType AuthType) ([]byte, error) {
	if authType != AuthTypeBearer || !strings.Contains(raw, "\n") {
		return enc.Encrypt([]byte(raw), externalID, provider)
	}
	sealed, err := enc.Encrypt([]byte(raw), externalID, bearerPoolPrefix+provider)
	if err != nil {
		return nil, err
	}
	return append([]byte(bearerPoolPrefix), sealed...), nil
}

func DecryptProviderSecret(enc Encryptor, sealed []byte, externalID, provider string, authType AuthType) ([]byte, error) {
	if payload, ok := bytes.CutPrefix(sealed, []byte(bearerPoolPrefix)); authType == AuthTypeBearer && ok {
		return enc.Decrypt(payload, externalID, bearerPoolPrefix+provider)
	}
	return enc.Decrypt(sealed, externalID, provider)
}

type providerSecret struct {
	ciphertext           []byte
	hash, prefix, suffix string
}

func (s *Service) prepareProviderSecret(raw, externalID, provider string, authType AuthType) (providerSecret, error) {
	if authType == AuthTypeWIF || authType == AuthTypeAnthropicWIF {
		return providerSecret{ciphertext: []byte{}}, nil
	}
	displayKey := raw
	if authType == AuthTypeBearer {
		normalized, err := normalizeBearerKeys(raw)
		if err != nil {
			return providerSecret{}, err
		}
		raw = normalized
		displayKey, _, _ = strings.Cut(raw, "\n")
	}
	sealed, err := encryptProviderSecret(s.encryptor, raw, externalID, provider, authType)
	if err != nil {
		return providerSecret{}, err
	}
	hash, prefix, suffix := APITokenFingerprint(displayKey)
	return providerSecret{ciphertext: sealed, hash: hash, prefix: prefix, suffix: suffix}, nil
}

func (s *Service) ReplaceBearerKeys(ctx context.Context, installationID, id, provider, raw string) (*ExternalAPIKey, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) <= 12 {
		return nil, ErrInvalidBearerKeys
	}
	externalID := GenerateID(bearerRevisionPrefix)
	secret, err := s.prepareProviderSecret(raw, externalID, provider, AuthTypeBearer)
	if err != nil {
		return nil, err
	}
	key, err := s.externalKeys.ReplaceBearerKeys(ctx, id, CreateExternalAPIKeyParams{
		InstallationID: installationID,
		Provider:       provider,
		ExternalID:     externalID,
		KeyCiphertext:  secret.ciphertext,
		KeyPrefix:      secret.prefix,
		KeySuffix:      secret.suffix,
		KeyFingerprint: secret.hash,
	})
	if err != nil {
		return nil, err
	}
	s.invalidateInstallation(installationID)
	return key, nil
}

const bearerRevisionPrefix = "ekrev"

func (key *ExternalAPIKey) UpstreamPrincipal() string {
	principal := strings.Join([]string{"external-key", key.ID, key.AuthAccount, key.AuthUser}, ":")
	if strings.HasPrefix(key.ExternalID, bearerRevisionPrefix+"_") {
		return principal + ":" + key.ExternalID
	}
	return principal
}
