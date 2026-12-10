package auth

import (
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	UpstreamGatewayTokenMaxBytes      = 8192
	DefaultUpstreamGatewayMaxLifetime = time.Hour
	DefaultUpstreamGatewayLeeway      = 30 * time.Second
	MaxUpstreamGatewayLeeway          = 5 * time.Minute
)

var DefaultUpstreamGatewayAlgorithms = []string{"RS256", "ES256"}

type UpstreamGatewaySurface string

const (
	UpstreamGatewaySurfaceRoute    UpstreamGatewaySurface = "route"
	UpstreamGatewaySurfaceMessages UpstreamGatewaySurface = "messages"
)

var DefaultUpstreamGatewaySurfaces = []UpstreamGatewaySurface{UpstreamGatewaySurfaceRoute}

var upstreamGatewaySurfaces = []UpstreamGatewaySurface{UpstreamGatewaySurfaceRoute, UpstreamGatewaySurfaceMessages}

var upstreamGatewayAlgorithms = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA"}

var ErrInvalidUpstreamGatewayIssuer = errors.New("auth: invalid upstream gateway issuer config")

type UpstreamGatewayIssuer struct {
	Issuer           string
	PublicKeys       []UpstreamGatewayPublicKey
	Leeway           time.Duration
	Audience         string
	Subjects         []string
	Algorithms       []string
	MaxLifetime      time.Duration
	SessionIssuerKID string
	SessionHeaders   []string
	Surfaces         []UpstreamGatewaySurface
	storeManaged     bool
}

type UpstreamGatewayPrincipal struct {
	Issuer         string
	Subject        string
	SessionID      string
	SessionHeaders []string
	Surfaces       []UpstreamGatewaySurface
}

func (p *UpstreamGatewayPrincipal) Serves(surface UpstreamGatewaySurface) bool {
	return p != nil && slices.Contains(p.Surfaces, surface)
}

type OIDCKeySet interface {
	VerificationKey(ctx context.Context, issuerURL, kid string) (crypto.PublicKey, error)
}

type upstreamGatewayIssuerJSON struct {
	IssuerURL        string   `json:"issuer_url"`
	Issuer           string   `json:"issuer"`
	PublicKeys       []string `json:"public_keys"`
	Leeway           string   `json:"leeway"`
	Audience         string   `json:"audience"`
	Subjects         []string `json:"subjects"`
	Algorithms       []string `json:"algorithms"`
	MaxLifetime      string   `json:"max_lifetime"`
	SessionIssuerKID string   `json:"session_issuer_kid"`
	SessionHeaders   []string `json:"session_headers"`
	Surfaces         []string `json:"surfaces"`
}

func ParseUpstreamGatewayIssuers(raw string) ([]UpstreamGatewayIssuer, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var entries []upstreamGatewayIssuerJSON
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entries); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidUpstreamGatewayIssuer, err)
	}
	if decoder.More() {
		return nil, fmt.Errorf("%w: unexpected data after the issuer list", ErrInvalidUpstreamGatewayIssuer)
	}
	issuers := make([]UpstreamGatewayIssuer, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	boundSessionIssuers := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		issuer, err := entry.validate()
		if err != nil {
			return nil, err
		}
		if _, dup := seen[issuer.Issuer]; dup {
			return nil, fmt.Errorf("%w: issuer %q is configured twice", ErrInvalidUpstreamGatewayIssuer, issuer.Issuer)
		}
		if _, dup := boundSessionIssuers[issuer.SessionIssuerKID]; dup {
			return nil, fmt.Errorf("%w: session issuer %q is bound to more than one gateway issuer", ErrInvalidUpstreamGatewayIssuer, issuer.SessionIssuerKID)
		}
		seen[issuer.Issuer] = struct{}{}
		boundSessionIssuers[issuer.SessionIssuerKID] = struct{}{}
		issuers = append(issuers, issuer)
	}
	return issuers, nil
}

func (e upstreamGatewayIssuerJSON) validate() (UpstreamGatewayIssuer, error) {
	invalid := func(format string, args ...any) (UpstreamGatewayIssuer, error) {
		return UpstreamGatewayIssuer{}, fmt.Errorf("%w: "+format, append([]any{ErrInvalidUpstreamGatewayIssuer}, args...)...)
	}
	issuerName, publicKeys, err := e.issuerKeys()
	if err != nil {
		return UpstreamGatewayIssuer{}, err
	}
	leeway, err := e.leeway(issuerName)
	if err != nil {
		return UpstreamGatewayIssuer{}, err
	}
	if strings.TrimSpace(e.Audience) == "" {
		return invalid("issuer %q needs an audience", issuerName)
	}
	if len(e.Subjects) == 0 || slices.Contains(e.Subjects, "") {
		return invalid("issuer %q needs non-empty allowed subjects", issuerName)
	}
	if strings.TrimSpace(e.SessionIssuerKID) == "" {
		return invalid("issuer %q needs a session_issuer_kid", issuerName)
	}
	algorithms := e.Algorithms
	if len(algorithms) == 0 {
		algorithms = DefaultUpstreamGatewayAlgorithms
	}
	for _, alg := range algorithms {
		if !slices.Contains(upstreamGatewayAlgorithms, alg) {
			return invalid("issuer %q algorithm %q is not an allowed asymmetric algorithm", issuerName, alg)
		}
	}
	for _, name := range e.SessionHeaders {
		if !validHeaderName(name) {
			return invalid("issuer %q session header %q is not a valid header name", issuerName, name)
		}
	}
	if e.Surfaces != nil && len(e.Surfaces) == 0 {
		return invalid("issuer %q surfaces must name at least one of route, messages", issuerName)
	}
	surfaces := slices.Clone(DefaultUpstreamGatewaySurfaces)
	if len(e.Surfaces) > 0 {
		surfaces = make([]UpstreamGatewaySurface, 0, len(e.Surfaces))
		for _, name := range e.Surfaces {
			surface := UpstreamGatewaySurface(name)
			if !slices.Contains(upstreamGatewaySurfaces, surface) {
				return invalid("issuer %q surface %q is not one of route, messages", issuerName, name)
			}
			surfaces = append(surfaces, surface)
		}
	}
	maxLifetime := DefaultUpstreamGatewayMaxLifetime
	if e.MaxLifetime != "" {
		maxLifetime, err = time.ParseDuration(e.MaxLifetime)
		if err != nil || maxLifetime <= 0 {
			return invalid("issuer %q max_lifetime %q must be a positive duration", issuerName, e.MaxLifetime)
		}
	}
	return UpstreamGatewayIssuer{
		Issuer:           issuerName,
		PublicKeys:       publicKeys,
		Leeway:           leeway,
		Audience:         e.Audience,
		Subjects:         slices.Clone(e.Subjects),
		Algorithms:       slices.Clone(algorithms),
		MaxLifetime:      maxLifetime,
		SessionIssuerKID: e.SessionIssuerKID,
		SessionHeaders:   slices.Clone(e.SessionHeaders),
		Surfaces:         surfaces,
	}, nil
}

type upstreamGatewayVerifier struct {
	issuers     []UpstreamGatewayIssuer
	keys        OIDCKeySet
	issuerCache *upstreamGatewayIssuerCache
}

func (s *Service) WithUpstreamGatewayIssuers(issuers []UpstreamGatewayIssuer, keys OIDCKeySet) *Service {
	s.upstreamGateway.issuers = issuers
	s.upstreamGateway.keys = keys
	return s
}

func IsUpstreamGatewayToken(token string) bool {
	return strings.HasPrefix(token, "eyJ") && strings.Count(token, ".") == 2
}

func (i UpstreamGatewayIssuer) maxLifetime() time.Duration {
	if i.MaxLifetime <= 0 {
		return DefaultUpstreamGatewayMaxLifetime
	}
	return i.MaxLifetime
}

func (i UpstreamGatewayIssuer) leeway() time.Duration {
	if i.Leeway <= 0 {
		return DefaultUpstreamGatewayLeeway
	}
	return i.Leeway
}

func (i UpstreamGatewayIssuer) surfaces() []UpstreamGatewaySurface {
	if len(i.Surfaces) == 0 {
		return slices.Clone(DefaultUpstreamGatewaySurfaces)
	}
	return slices.Clone(i.Surfaces)
}

func (i UpstreamGatewayIssuer) algorithms() []string {
	if len(i.Algorithms) == 0 {
		return DefaultUpstreamGatewayAlgorithms
	}
	return i.Algorithms
}

func upstreamGatewayIssuerNamed(issuers []UpstreamGatewayIssuer, iss string) (UpstreamGatewayIssuer, bool) {
	for _, issuer := range issuers {
		if issuer.Issuer == iss {
			return issuer, true
		}
	}
	return UpstreamGatewayIssuer{}, false
}

func (s *Service) VerifyUpstreamGatewayToken(ctx context.Context, rawToken string) (*Installation, *APIKey, []*ExternalAPIKey, []ClusterModelList, *UpstreamGatewayPrincipal, error) {
	switch {
	case !IsUpstreamGatewayToken(rawToken):
		return nil, nil, nil, nil, nil, rejectToken(RejectionMalformedToken)
	case len(rawToken) > UpstreamGatewayTokenMaxBytes:
		return nil, nil, nil, nil, nil, rejectToken(RejectionTokenTooLarge)
	}
	issuers, _, err := s.upstreamGateway.currentBindings(ctx)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if len(issuers) == 0 {
		return nil, nil, nil, nil, nil, rejectToken(RejectionNoIssuersConfigured)
	}
	unverified := &jwt.RegisteredClaims{}
	token, _, err := jwt.NewParser().ParseUnverified(rawToken, unverified)
	if errors.Is(err, jwt.ErrTokenUnverifiable) {
		return nil, nil, nil, nil, nil, rejectToken(RejectionDisallowedAlgorithm)
	}
	if err != nil {
		return nil, nil, nil, nil, nil, rejectToken(RejectionMalformedToken)
	}
	issuer, ok := upstreamGatewayIssuerNamed(issuers, unverified.Issuer)
	if !ok {
		return nil, nil, nil, nil, nil, rejectToken(RejectionUnknownIssuer)
	}
	if !slices.Contains(issuer.algorithms(), token.Method.Alg()) {
		return nil, nil, nil, nil, nil, rejectToken(RejectionDisallowedAlgorithm)
	}
	claims, err := s.verifyUpstreamGatewayClaims(ctx, rawToken, issuer)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	bound, err := s.sessionIssuer(ctx, issuer.SessionIssuerKID, true)
	if errors.Is(err, ErrInvalidToken) {
		return nil, nil, nil, nil, nil, rejectToken(RejectionSessionIssuerUnbound)
	}
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	principal := &UpstreamGatewayPrincipal{
		Issuer:         issuer.Issuer,
		Subject:        claims.Subject,
		SessionHeaders: issuer.SessionHeaders,
		Surfaces:       issuer.surfaces(),
	}
	s.fireMarkUsed(ctx, bound.APIKey, bound.Installation)
	s.fireMarkFirstRequestServed(ctx, bound.APIKey.InstallationID, bound.Installation)
	return bound.Installation, bound.APIKey, s.resolveUpstreamSecrets(ctx, bound.ExternalKeys), bound.ClusterModelLists, principal, nil
}

func (s *Service) verifyUpstreamGatewayClaims(ctx context.Context, rawToken string, issuer UpstreamGatewayIssuer) (*jwt.RegisteredClaims, error) {
	var lookupErr error
	claims := &jwt.RegisteredClaims{}
	_, err := jwt.ParseWithClaims(rawToken, claims,
		func(token *jwt.Token) (any, error) {
			kid, _ := token.Header["kid"].(string)
			if kid == "" {
				lookupErr = rejectToken(RejectionMissingKID)
				return nil, lookupErr
			}
			var key crypto.PublicKey
			key, lookupErr = s.upstreamGateway.verificationKey(ctx, issuer, kid)
			return key, lookupErr
		},
		jwt.WithValidMethods(issuer.algorithms()),
		jwt.WithIssuer(issuer.Issuer),
		jwt.WithAudience(issuer.Audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(issuer.leeway()),
		jwt.WithTimeFunc(s.now),
	)
	var rejection *RejectionError
	switch {
	case errors.As(lookupErr, &rejection):
		return nil, lookupErr
	case errors.Is(lookupErr, ErrInvalidToken):
		return nil, rejectToken(RejectionUnknownKID)
	case lookupErr != nil:
		return nil, lookupErr
	case err != nil:
		return nil, rejectToken(jwtRejectionReason(err))
	case claims.IssuedAt == nil:
		return nil, rejectToken(RejectionMissingClaim)
	case claims.ExpiresAt.Sub(claims.IssuedAt.Time) > issuer.maxLifetime():
		return nil, rejectToken(RejectionLifetimeExceedsMax)
	case !slices.Contains(issuer.Subjects, claims.Subject):
		return nil, rejectToken(RejectionSubjectNotAllowed)
	}
	return claims, nil
}

func (s *Service) UpstreamGatewayForSessionToken(ctx context.Context, issuerKey *APIKey, session *DelegatedSession) (*UpstreamGatewayPrincipal, error) {
	if issuerKey == nil || session == nil {
		return nil, nil
	}
	issuers, retiredSessionIssuerKIDs, err := s.upstreamGateway.currentBindings(ctx)
	if err != nil {
		return nil, err
	}
	for _, issuer := range issuers {
		if issuerKey.KeyHash == SessionIssuerKeyHash(issuer.SessionIssuerKID) {
			return &UpstreamGatewayPrincipal{Issuer: issuer.Issuer, Subject: session.SessionID, SessionID: session.SessionID, Surfaces: issuer.surfaces()}, nil
		}
	}
	for _, kid := range retiredSessionIssuerKIDs {
		if issuerKey.KeyHash == SessionIssuerKeyHash(kid) {
			return nil, ErrInvalidToken
		}
	}
	return nil, nil
}
