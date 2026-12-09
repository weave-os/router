package postgres

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"
	"weave-os/router/internal/subscriptions"
)

type SessionHoldRepo struct {
	tx sqlc.DBTX
}

func NewSessionHoldRepo(tx sqlc.DBTX) *SessionHoldRepo {
	return &SessionHoldRepo{tx: tx}
}

var _ credentials.SessionHoldStore = (*SessionHoldRepo)(nil)

func (r *SessionHoldRepo) GetSessionHold(ctx context.Context, owner string, pool subscriptions.Provider) (credentials.SessionHold, bool, error) {
	row, err := dbbudget.Queries(r.tx).GetSessionSubscriptionHold(ctx, sqlc.GetSessionSubscriptionHoldParams{
		Owner: []byte(owner),
		Pool:  string(pool),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return credentials.SessionHold{}, false, nil
		}
		return credentials.SessionHold{}, false, err
	}
	return credentials.SessionHold{
		HeldUntil: row.HeldUntil.Time.UTC(),
		Strikes:   int(row.Strikes),
	}, true, nil
}

func (r *SessionHoldRepo) UpsertSessionHold(ctx context.Context, owner string, pool subscriptions.Provider, until time.Time, strikes int) error {
	clamped := int32(min(max(strikes, 1), math.MaxInt32))
	return dbbudget.Queries(r.tx).UpsertSessionSubscriptionHold(ctx, sqlc.UpsertSessionSubscriptionHoldParams{
		Owner:     []byte(owner),
		Pool:      string(pool),
		HeldUntil: pgtype.Timestamptz{Time: until.UTC(), Valid: true},
		Strikes:   clamped,
	})
}

func (r *SessionHoldRepo) DeleteSessionHold(ctx context.Context, owner string, pool subscriptions.Provider) (bool, error) {
	rows, err := dbbudget.Queries(r.tx).DeleteSessionSubscriptionHold(ctx, sqlc.DeleteSessionSubscriptionHoldParams{
		Owner: []byte(owner),
		Pool:  string(pool),
	})
	return rows > 0, err
}

func (r *SessionHoldRepo) SweepExpired(ctx context.Context) error {
	return dbbudget.Queries(r.tx).SweepExpiredSessionSubscriptionHolds(ctx)
}
