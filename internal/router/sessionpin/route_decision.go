package sessionpin

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"weave-os/router/internal/router"
)

type RouteDecisionTarget string

const (
	RouteDecisionSwitchHistory RouteDecisionTarget = "switch_history"
	RouteDecisionForceHistory  RouteDecisionTarget = "force_history"
)

var ErrRouteDecisionInstallationMismatch = errors.New("route decision belongs to another installation")

type RouteDecision struct {
	RouteID             uuid.UUID
	InstallationID      uuid.UUID
	SessionKey          [SessionKeyLen]byte
	PinRole             string
	Target              RouteDecisionTarget
	Strategy            router.Strategy
	DecidedModel        string
	DecidedProvider     string
	DecidedAt           time.Time
	ReplacesTurnEndedAt time.Time
	ReplacesServedModel string
	PriorServedModel    string
	SessionEverSwitched bool
	MessageCount        int
	CacheWriteTTL       time.Duration
	Telemetry           []byte
}

type RouteDecisionStore interface {
	InsertRouteDecision(ctx context.Context, decision RouteDecision, ttl time.Duration) error
	ConsumeRouteDecision(ctx context.Context, routeID, installationID uuid.UUID) (decision RouteDecision, found bool, err error)
	ReleaseRouteDecision(ctx context.Context, routeID, installationID uuid.UUID) error
}
