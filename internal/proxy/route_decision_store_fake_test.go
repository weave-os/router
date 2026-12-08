package proxy_test

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"weave-os/router/internal/router/sessionpin"
)

type fakeRouteDecision struct {
	decision  sessionpin.RouteDecision
	consumed  bool
	completed bool
	expiresAt time.Time
}

// fakeRouteDecisions is the in-memory route decision table the test pin
// stores share, keyed by route ID like router.route_decisions.
type fakeRouteDecisions struct {
	mu       sync.Mutex
	rows     map[uuid.UUID]fakeRouteDecision
	writeErr error
}

func (f *fakePinStore) InsertRouteDecision(_ context.Context, d sessionpin.RouteDecision, ttl time.Duration) error {
	f.routeDecisions.mu.Lock()
	defer f.routeDecisions.mu.Unlock()
	if f.routeDecisions.writeErr != nil {
		return f.routeDecisions.writeErr
	}
	if f.routeDecisions.rows == nil {
		f.routeDecisions.rows = map[uuid.UUID]fakeRouteDecision{}
	}
	f.routeDecisions.rows[d.RouteID] = fakeRouteDecision{decision: d, expiresAt: time.Now().Add(ttl)}
	return nil
}

func (f *fakePinStore) ConsumeRouteDecision(_ context.Context, routeID, installationID uuid.UUID) (sessionpin.RouteDecision, bool, error) {
	f.routeDecisions.mu.Lock()
	defer f.routeDecisions.mu.Unlock()
	row, ok := f.routeDecisions.rows[routeID]
	switch {
	case !ok || !row.expiresAt.After(time.Now()):
		return sessionpin.RouteDecision{}, false, nil
	case row.decision.InstallationID != installationID:
		return sessionpin.RouteDecision{}, false, sessionpin.ErrRouteDecisionInstallationMismatch
	case row.consumed || row.completed:
		return sessionpin.RouteDecision{}, false, nil
	}
	row.consumed = true
	f.routeDecisions.rows[routeID] = row
	return row.decision, true, nil
}

func (f *fakePinStore) CompleteRouteDecision(_ context.Context, routeID, installationID uuid.UUID) error {
	f.routeDecisions.mu.Lock()
	defer f.routeDecisions.mu.Unlock()
	if row, ok := f.routeDecisions.rows[routeID]; ok && row.decision.InstallationID == installationID {
		row.completed = true
		f.routeDecisions.rows[routeID] = row
	}
	return nil
}

func (f *fakePinStore) ReleaseRouteDecision(_ context.Context, routeID, installationID uuid.UUID) error {
	f.routeDecisions.mu.Lock()
	defer f.routeDecisions.mu.Unlock()
	if row, ok := f.routeDecisions.rows[routeID]; ok && row.decision.InstallationID == installationID && !row.completed {
		row.consumed = false
		f.routeDecisions.rows[routeID] = row
	}
	return nil
}
