package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/sqlc"
)

func (r *SessionPinRepo) LinkResponseSession(ctx context.Context, installationID uuid.UUID, responseDigest [sessionpin.ResponseDigestLen]byte, sessionKey [sessionpin.SessionKeyLen]byte, ttl time.Duration) error {
	return dbbudget.Queries(r.tx).UpsertRouteResponseSession(ctx, sqlc.UpsertRouteResponseSessionParams{
		InstallationID: installationID, ResponseDigest: responseDigest[:], SessionKey: sessionKey[:], TtlSeconds: ttl.Seconds(),
	})
}

func (r *SessionPinRepo) ResponseSession(ctx context.Context, installationID uuid.UUID, responseDigest [sessionpin.ResponseDigestLen]byte) ([sessionpin.SessionKeyLen]byte, bool, error) {
	var key [sessionpin.SessionKeyLen]byte
	raw, err := dbbudget.Queries(r.tx).GetRouteResponseSession(ctx, sqlc.GetRouteResponseSessionParams{InstallationID: installationID, ResponseDigest: responseDigest[:]})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return key, false, nil
	case err != nil:
		return key, false, err
	}
	copy(key[:], raw)
	return key, true, nil
}
