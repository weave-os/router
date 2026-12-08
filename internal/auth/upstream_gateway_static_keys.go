package auth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	MinUpstreamGatewayRSAKeyBits     = 2048
	upstreamGatewayKIDFingerprintTag = "SHA256:"
)

type UpstreamGatewayPublicKey struct {
	KID string
	Key crypto.PublicKey
}

func (i UpstreamGatewayIssuer) UsesOIDCDiscovery() bool {
	return !i.storeManaged && len(i.PublicKeys) == 0
}

func (i UpstreamGatewayIssuer) staticKey(kid string) (crypto.PublicKey, bool) {
	fingerprints := upstreamGatewayKIDFingerprints(kid)
	for _, key := range i.PublicKeys {
		want := upstreamGatewayKIDFingerprints(key.KID)
		for _, got := range fingerprints {
			if len(want) > 0 && bytes.Equal(got, want[0]) {
				return key.Key, true
			}
		}
	}
	return nil, false
}

func upstreamGatewayKIDFingerprints(kid string) [][]byte {
	encoded, ok := strings.CutPrefix(kid, upstreamGatewayKIDFingerprintTag)
	if !ok {
		return nil
	}
	var fingerprints [][]byte
	for _, encoding := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.StdEncoding, base64.RawStdEncoding} {
		if decoded, err := encoding.DecodeString(encoded); err == nil && len(decoded) == sha256.Size {
			fingerprints = append(fingerprints, decoded)
		}
	}
	return fingerprints
}

func (v upstreamGatewayVerifier) verificationKey(ctx context.Context, issuer UpstreamGatewayIssuer, kid string) (crypto.PublicKey, error) {
	if !issuer.UsesOIDCDiscovery() {
		if key, ok := issuer.staticKey(kid); ok {
			return key, nil
		}
		return nil, rejectToken(RejectionUnknownKID)
	}
	if v.keys == nil {
		return nil, rejectToken(RejectionUnknownKID)
	}
	return v.keys.VerificationKey(ctx, issuer.Issuer, kid)
}

func (e upstreamGatewayIssuerJSON) issuerKeys() (string, []UpstreamGatewayPublicKey, error) {
	invalid := func(format string, args ...any) (string, []UpstreamGatewayPublicKey, error) {
		return "", nil, fmt.Errorf("%w: "+format, append([]any{ErrInvalidUpstreamGatewayIssuer}, args...)...)
	}
	switch {
	case e.IssuerURL != "" && e.Issuer != "":
		return invalid("issuer %q sets both issuer_url and issuer", e.Issuer)
	case e.IssuerURL != "":
		if e.PublicKeys != nil {
			return invalid("issuer_url %q uses OIDC discovery and cannot set public_keys; use issuer for static keys", e.IssuerURL)
		}
		parsed, err := url.Parse(e.IssuerURL)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			return invalid("issuer_url %q must be an https URL", e.IssuerURL)
		}
		return e.IssuerURL, nil, nil
	case strings.TrimSpace(e.Issuer) == "":
		return invalid("an issuer entry needs issuer_url (OIDC discovery) or issuer with public_keys")
	case len(e.PublicKeys) == 0:
		return invalid("issuer %q needs at least one PEM public key in public_keys", e.Issuer)
	}
	keys := make([]UpstreamGatewayPublicKey, 0, len(e.PublicKeys))
	seen := make(map[string]struct{}, len(e.PublicKeys))
	for n, raw := range e.PublicKeys {
		key, err := parseUpstreamGatewayPublicKey(raw)
		if err != nil {
			return invalid("issuer %q public_keys[%d]: %w", e.Issuer, n, err)
		}
		if _, dup := seen[key.KID]; dup {
			return invalid("issuer %q public_keys[%d] repeats key %s", e.Issuer, n, key.KID)
		}
		seen[key.KID] = struct{}{}
		keys = append(keys, key)
	}
	return e.Issuer, keys, nil
}

func (e upstreamGatewayIssuerJSON) leeway(issuerName string) (time.Duration, error) {
	if e.Leeway == "" {
		return DefaultUpstreamGatewayLeeway, nil
	}
	leeway, err := time.ParseDuration(e.Leeway)
	if err != nil || leeway <= 0 || leeway > MaxUpstreamGatewayLeeway {
		return 0, fmt.Errorf("%w: issuer %q leeway %q must be a positive duration of at most %s",
			ErrInvalidUpstreamGatewayIssuer, issuerName, e.Leeway, MaxUpstreamGatewayLeeway)
	}
	return leeway, nil
}

func parseUpstreamGatewayPublicKey(raw string) (UpstreamGatewayPublicKey, error) {
	block, rest := pem.Decode([]byte(strings.TrimSpace(raw)))
	if block == nil {
		return UpstreamGatewayPublicKey{}, fmt.Errorf("not a PEM public key")
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return UpstreamGatewayPublicKey{}, fmt.Errorf("unexpected data after the PEM block")
	}
	var key crypto.PublicKey
	var err error
	switch block.Type {
	case "PUBLIC KEY":
		key, err = x509.ParsePKIXPublicKey(block.Bytes)
	case "RSA PUBLIC KEY":
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
	default:
		return UpstreamGatewayPublicKey{}, fmt.Errorf("PEM block %q is not PUBLIC KEY or RSA PUBLIC KEY", block.Type)
	}
	if err != nil {
		return UpstreamGatewayPublicKey{}, err
	}
	switch k := key.(type) {
	case *rsa.PublicKey:
		if k.N.BitLen() < MinUpstreamGatewayRSAKeyBits {
			return UpstreamGatewayPublicKey{}, fmt.Errorf("RSA key is %d bits, below the %d-bit minimum", k.N.BitLen(), MinUpstreamGatewayRSAKeyBits)
		}
	case *ecdsa.PublicKey, ed25519.PublicKey:
	default:
		return UpstreamGatewayPublicKey{}, fmt.Errorf("unsupported public key type %T", key)
	}
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return UpstreamGatewayPublicKey{}, err
	}
	sum := sha256.Sum256(der)
	return UpstreamGatewayPublicKey{KID: upstreamGatewayKIDFingerprintTag + base64.RawURLEncoding.EncodeToString(sum[:]), Key: key}, nil
}
