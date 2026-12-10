package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/sqlc"
)

const responseSessionWriteTimeout = 250 * time.Millisecond

func (r *SessionPinRepo) updateUsageAndLinkResponse(ctx context.Context, key [sessionpin.SessionKeyLen]byte, usage sqlc.UpdateSessionPinUsageParams, link sessionpin.ResponseSessionLink) error {
	return pgx.BeginFunc(ctx, dbbudget.NewDBTX(r.tx), func(tx pgx.Tx) error {
		updated, err := dbbudget.Queries(tx).UpdateSessionPinUsage(ctx, usage)
		if err != nil {
			return fmt.Errorf("update session pin usage: %w", err)
		}
		if updated == 0 && usage.ExpectedTurnEndedAt.Valid {
			return sessionpin.ErrUsageSuperseded
		}
		txRepo := *r
		txRepo.tx = tx
		linkCtx, cancel := context.WithTimeout(ctx, responseSessionWriteTimeout)
		defer cancel()
		if err := txRepo.LinkResponseSession(linkCtx, link.InstallationID, link.Digest, key, link.TTL); err != nil {
			return fmt.Errorf("link response to session: %w", err)
		}
		return nil
	})
}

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
