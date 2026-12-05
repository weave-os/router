package conversation

import (
	"encoding/json"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
)

const (
	RouteUsageTokenTTL    = time.Hour
	routeUsageTokenIssuer = "weave-route-usage-v2"
)

type RouteUsageTokens struct {
	Secret []byte
	Now    func() time.Time
}

func (l *Lifecycle) RouteUsageTokens(now func() time.Time) RouteUsageTokens {
	return RouteUsageTokens{Secret: l.PiHandoff(now).Secret, Now: now}
}

func (t RouteUsageTokens) Enabled() bool { return len(t.Secret) > 0 }

func (t RouteUsageTokens) Mint(routeID uuid.UUID) (string, error) {
	if !t.Enabled() {
		return "", ErrHandoffUnavailable
	}
	claims := jwt.RegisteredClaims{Issuer: routeUsageTokenIssuer, ExpiresAt: jwt.NewNumericDate(t.Now().Add(RouteUsageTokenTTL)), ID: routeID.String()}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.Secret)
}

func (t RouteUsageTokens) ParseRouteID(raw string) (uuid.UUID, error) {
	claims := jwt.RegisteredClaims{}
	if !t.Enabled() {
		return uuid.Nil, router.ErrRouteUsageTokenInvalid
	}
	if _, err := jwt.ParseWithClaims(raw, &claims, t.key, t.parserOptions(routeUsageTokenIssuer)...); err != nil {
		return uuid.Nil, router.ErrRouteUsageTokenInvalid
	}
	routeID, err := uuid.Parse(claims.ID)
	if err != nil || routeID == uuid.Nil {
		return uuid.Nil, router.ErrRouteUsageTokenInvalid
	}
	return routeID, nil
}

func (t RouteUsageTokens) key(_ *jwt.Token) (any, error) { return t.Secret, nil }

func (t RouteUsageTokens) parserOptions(issuer string) []jwt.ParserOption {
	return []jwt.ParserOption{jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(), jwt.WithIssuer(issuer), jwt.WithTimeFunc(t.Now)}
}

const legacyRouteUsageTokenIssuer = "weave-route-usage-v1"

type LegacyRouteUsageClaims struct {
	jwt.RegisteredClaims
	InstallationID      uuid.UUID                      `json:"installation"`
	SessionKey          [sessionpin.SessionKeyLen]byte `json:"thread"`
	PinRole             string                         `json:"role"`
	Strategy            router.Strategy                `json:"strategy"`
	ServedModel         string                         `json:"served"`
	ServedProvider      string                         `json:"provider"`
	DecidedAtMicros     int64                          `json:"decided"`
	PriorServedModel    string                         `json:"prior,omitempty"`
	SessionEverSwitched bool                           `json:"switched,omitempty"`
	MessageCount        int                            `json:"messages,omitempty"`
	CacheWriteTTL       time.Duration                  `json:"cache_ttl,omitempty"`
	Telemetry           json.RawMessage                `json:"tel,omitempty"`
}

const LegacyRouteUsageTokenIssuer = legacyRouteUsageTokenIssuer

func (t RouteUsageTokens) ParseLegacy(raw string, installationID uuid.UUID) (LegacyRouteUsageClaims, error) {
	claims := LegacyRouteUsageClaims{}
	if !t.Enabled() {
		return claims, router.ErrRouteUsageTokenInvalid
	}
	_, err := jwt.ParseWithClaims(raw, &claims, t.key, t.parserOptions(legacyRouteUsageTokenIssuer)...)
	if err != nil || installationID == uuid.Nil || claims.InstallationID != installationID {
		return LegacyRouteUsageClaims{}, router.ErrRouteUsageTokenInvalid
	}
	return claims, nil
}
