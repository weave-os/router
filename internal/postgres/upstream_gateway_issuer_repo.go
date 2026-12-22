package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type UpstreamGatewayIssuerRepo struct {
	tx sqlc.DBTX
}

func NewUpstreamGatewayIssuerRepo(tx sqlc.DBTX) *UpstreamGatewayIssuerRepo {
	return &UpstreamGatewayIssuerRepo{tx: tx}
}

func (r *UpstreamGatewayIssuerRepo) ListUpstreamGatewayIssuers(ctx context.Context) ([]auth.UpstreamGatewayIssuerRecord, error) {
	rows, err := dbbudget.Queries(r.tx).ListUpstreamGatewayIssuers(ctx)
	if err != nil {
		return nil, err
	}
	records := make([]auth.UpstreamGatewayIssuerRecord, 0, len(rows))
	for _, row := range rows {
		surfaces := make([]auth.UpstreamGatewaySurface, 0, len(row.Surfaces))
		for _, surface := range row.Surfaces {
			surfaces = append(surfaces, auth.UpstreamGatewaySurface(surface))
		}
		keys := make([]auth.UpstreamGatewayPublicKeyRecord, 0, len(row.PublicKeyKids))
		for n, kid := range row.PublicKeyKids {
			if n < len(row.PublicKeyPems) {
				keys = append(keys, auth.UpstreamGatewayPublicKeyRecord{KID: kid, PEM: row.PublicKeyPems[n]})
			}
		}
		records = append(records, auth.UpstreamGatewayIssuerRecord{
			Issuer:                   row.Issuer,
			Audience:                 row.Audience,
			Subjects:                 row.Subjects,
			Algorithms:               row.Algorithms,
			MaxLifetime:              time.Duration(row.MaxLifetimeSeconds) * time.Second,
			Leeway:                   time.Duration(row.LeewaySeconds) * time.Second,
			SessionIssuerKID:         row.SessionIssuerKid,
			SessionHeaders:           row.SessionHeaders,
			Surfaces:                 surfaces,
			Disabled:                 row.DisabledAt.Valid,
			RetiredSessionIssuerKIDs: row.RetiredSessionIssuerKids,
			PublicKeys:               keys,
		})
	}
	return records, nil
}

func (r *UpstreamGatewayIssuerRepo) UpsertUpstreamGatewayIssuer(ctx context.Context, record auth.UpstreamGatewayIssuerRecord) error {
	surfaces := make([]string, 0, len(record.Surfaces))
	for _, surface := range record.Surfaces {
		surfaces = append(surfaces, string(surface))
	}
	err := dbbudget.Queries(r.tx).UpsertUpstreamGatewayIssuer(ctx, sqlc.UpsertUpstreamGatewayIssuerParams{
		Issuer:             record.Issuer,
		Audience:           record.Audience,
		Subjects:           record.Subjects,
		Algorithms:         record.Algorithms,
		MaxLifetimeSeconds: int32(record.MaxLifetime / time.Second),
		LeewaySeconds:      int32(record.Leeway / time.Second),
		SessionIssuerKid:   record.SessionIssuerKID,
		SessionHeaders:     append([]string{}, record.SessionHeaders...),
		Surfaces:           surfaces,
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolationCode {
		return fmt.Errorf("%w: session issuer is already bound to another gateway issuer", auth.ErrInvalidUpstreamGatewayIssuer)
	}
	return err
}

func (r *UpstreamGatewayIssuerRepo) DisableUpstreamGatewayIssuer(ctx context.Context, issuer string) error {
	rows, err := dbbudget.Queries(r.tx).DisableUpstreamGatewayIssuer(ctx, issuer)
	return notFoundIfNoRows(rows, err, auth.ErrUpstreamGatewayIssuerNotFound)
}

func (r *UpstreamGatewayIssuerRepo) DeleteUpstreamGatewayIssuer(ctx context.Context, issuer string) error {
	rows, err := dbbudget.Queries(r.tx).DeleteUpstreamGatewayIssuer(ctx, issuer)
	return notFoundIfNoRows(rows, err, auth.ErrUpstreamGatewayIssuerNotFound)
}

func (r *UpstreamGatewayIssuerRepo) ListRetiredUpstreamGatewaySessionIssuerKIDs(ctx context.Context, retiredAfter time.Time) ([]string, error) {
	return dbbudget.Queries(r.tx).ListRetiredUpstreamGatewaySessionIssuerKIDs(ctx, pgtype.Timestamptz{Time: retiredAfter, Valid: true})
}

func (r *UpstreamGatewayIssuerRepo) AddUpstreamGatewayPublicKey(ctx context.Context, issuer string, key auth.UpstreamGatewayPublicKeyRecord) error {
	rows, err := dbbudget.Queries(r.tx).AddUpstreamGatewayPublicKey(ctx, sqlc.AddUpstreamGatewayPublicKeyParams{Issuer: issuer, Kid: key.KID, PublicKeyPem: key.PEM})
	return notFoundIfNoRows(rows, err, auth.ErrUpstreamGatewayIssuerNotFound)
}

func (r *UpstreamGatewayIssuerRepo) RevokeUpstreamGatewayPublicKey(ctx context.Context, issuer, kid string) error {
	rows, err := dbbudget.Queries(r.tx).MarkUpstreamGatewayPublicKeyRevoked(ctx, sqlc.MarkUpstreamGatewayPublicKeyRevokedParams{Issuer: issuer, Kid: kid})
	return notFoundIfNoRows(rows, err, auth.ErrUpstreamGatewayPublicKeyNotFound)
}

func notFoundIfNoRows(rows int64, err, notFound error) error {
	if err != nil {
		return err
	}
	if rows == 0 {
		return notFound
	}
	return nil
}
