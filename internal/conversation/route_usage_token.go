package conversation

import (
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
)

const (
	routeUsageTokenTTL    = time.Hour
	routeUsageTokenIssuer = "weave-route-usage-v1"
)

type RouteUsageClaims struct {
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
}

func (c RouteUsageClaims) DecidedAt() time.Time { return time.UnixMicro(c.DecidedAtMicros) }

type RouteUsageTokens struct {
	Secret []byte
	Now    func() time.Time
}

func (l *Lifecycle) RouteUsageTokens(now func() time.Time) RouteUsageTokens {
	return RouteUsageTokens{Secret: l.PiHandoff(now).Secret, Now: now}
}

func (t RouteUsageTokens) Mint(claims RouteUsageClaims) (string, error) {
	if len(t.Secret) == 0 {
		return "", ErrHandoffUnavailable
	}
	claims.RegisteredClaims = jwt.RegisteredClaims{Issuer: routeUsageTokenIssuer, ExpiresAt: jwt.NewNumericDate(t.Now().Add(routeUsageTokenTTL))}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.Secret)
}

func (t RouteUsageTokens) Parse(raw string, installationID uuid.UUID) (RouteUsageClaims, error) {
	claims := RouteUsageClaims{}
	if len(t.Secret) == 0 {
		return claims, router.ErrRouteUsageTokenInvalid
	}
	_, err := jwt.ParseWithClaims(raw, &claims, func(_ *jwt.Token) (any, error) {
		return t.Secret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(), jwt.WithIssuer(routeUsageTokenIssuer), jwt.WithTimeFunc(t.Now))
	if err != nil || installationID == uuid.Nil || claims.InstallationID != installationID {
		return RouteUsageClaims{}, router.ErrRouteUsageTokenInvalid
	}
	return claims, nil
}
