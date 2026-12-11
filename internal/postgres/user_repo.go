package postgres

import (
	"context"
	"errors"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type userRepo struct {
	tx sqlc.DBTX
}

func NewUserRepository(tx sqlc.DBTX) auth.UserRepository {
	return &userRepo{tx: tx}
}

func (r *userRepo) UpsertByEmail(ctx context.Context, params auth.UpsertUserParams) (*auth.User, error) {
	installationID, err := uuid.Parse(params.InstallationID)
	if err != nil {
		return nil, err
	}
	q := dbbudget.Queries(r.tx)
	row, err := q.UpsertModelRouterUserByEmail(ctx, sqlc.UpsertModelRouterUserByEmailParams{
		InstallationID:    installationID,
		Email:             params.Email,
		ClaudeAccountUUID: nullableUUIDArg(params.ClaudeAccountUUID),
		DisplayName:       nullableTextArg(params.DisplayName),
	})
	if err != nil {
		return nil, err
	}
	return toAuthUser(sqlc.RouterModelRouterUser(row)), nil
}

func (r *userRepo) UpsertByAccountUUID(ctx context.Context, params auth.UpsertUserByAccountUUIDParams) (*auth.User, error) {
	installationID, err := uuid.Parse(params.InstallationID)
	if err != nil {
		return nil, err
	}
	accountUUID, err := uuid.Parse(params.ClaudeAccountUUID)
	if err != nil {
		return nil, err
	}
	q := dbbudget.Queries(r.tx)
	queryParams := sqlc.UpsertModelRouterUserByAccountUUIDParams{
		InstallationID:      installationID,
		ClaudeAccountUUID:   accountUUID,
		CredentialSubjectID: nullableUUIDArg(params.CredentialSubjectID),
		DisplayName:         nullableTextArg(params.DisplayName),
	}
	const maxUniqueConflictRetries = 3
	var row sqlc.UpsertModelRouterUserByAccountUUIDRow
	for range maxUniqueConflictRetries {
		row, err = q.UpsertModelRouterUserByAccountUUID(ctx, queryParams)
		if err == nil {
			return toAuthUser(sqlc.RouterModelRouterUser(row)), nil
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != uniqueViolationCode {
			return nil, err
		}
	}
	return nil, err
}

func (r *userRepo) UpsertByCredentialSubject(ctx context.Context, params auth.UpsertUserByCredentialSubjectParams) (*auth.User, error) {
	return upsertScopedUser(params.InstallationID, params.CredentialSubjectID, func(installationID, credentialSubjectID uuid.UUID) (sqlc.RouterModelRouterUser, error) {
		row, err := dbbudget.Queries(r.tx).UpsertModelRouterUserByCredentialSubject(ctx, sqlc.UpsertModelRouterUserByCredentialSubjectParams{
			InstallationID:      installationID,
			CredentialSubjectID: credentialSubjectID,
			DisplayName:         nullableTextArg(params.DisplayName),
		})
		if err != nil {
			return sqlc.RouterModelRouterUser{}, err
		}
		return sqlc.RouterModelRouterUser(row), nil
	})
}

func (r *userRepo) UpsertByUnidentifiedKey(ctx context.Context, params auth.UpsertUserByUnidentifiedKeyParams) (*auth.User, error) {
	return upsertScopedUser(params.InstallationID, params.SharedKeyID, func(installationID, sharedKeyID uuid.UUID) (sqlc.RouterModelRouterUser, error) {
		return dbbudget.Queries(r.tx).UpsertModelRouterUserByUnidentifiedKey(ctx, sqlc.UpsertModelRouterUserByUnidentifiedKeyParams{
			InstallationID: installationID,
			SharedKeyID:    sharedKeyID,
		})
	})
}

func upsertScopedUser(installationID, scopeID string, upsert func(installationID, scopeID uuid.UUID) (sqlc.RouterModelRouterUser, error)) (*auth.User, error) {
	parsedInstallationID, err := uuid.Parse(installationID)
	if err != nil {
		return nil, err
	}
	parsedScopeID, err := uuid.Parse(scopeID)
	if err != nil {
		return nil, err
	}
	row, err := upsert(parsedInstallationID, parsedScopeID)
	if err != nil {
		return nil, err
	}
	return toAuthUser(row), nil
}

func (r *userRepo) Get(ctx context.Context, id string) (*auth.User, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return nil, err
	}
	q := dbbudget.Queries(r.tx)
	row, err := q.GetModelRouterUser(ctx, parsed)
	if err != nil {
		return nil, err
	}
	return toAuthUser(row), nil
}

func (r *userRepo) ListForInstallation(ctx context.Context, installationID string) ([]*auth.User, error) {
	parsed, err := uuid.Parse(installationID)
	if err != nil {
		return nil, err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.ListModelRouterUsersForInstallation(ctx, parsed)
	if err != nil {
		return nil, err
	}
	out := make([]*auth.User, 0, len(rows))
	for _, row := range rows {
		out = append(out, toAuthUser(row))
	}
	return out, nil
}

func toAuthUser(row sqlc.RouterModelRouterUser) *auth.User {
	user := &auth.User{
		ID:             row.ID.String(),
		InstallationID: row.InstallationID.String(),
		FirstSeenAt:    timestampOrZero(row.FirstSeenAt),
		LastSeenAt:     timestampOrZero(row.LastSeenAt),
		DeletedAt:      timestampPtr(row.DeletedAt),
	}
	if row.Email != nil {
		user.Email = *row.Email
	}
	if row.ClaudeAccountUUID.Valid {
		s := uuid.UUID(row.ClaudeAccountUUID.Bytes).String()
		user.ClaudeAccountUUID = &s
	}
	if row.CredentialSubjectID.Valid {
		s := uuid.UUID(row.CredentialSubjectID.Bytes).String()
		user.CredentialSubjectID = &s
	}
	if row.DisplayName != nil {
		s := *row.DisplayName
		user.DisplayName = &s
	}
	return user
}

func nullableUUIDArg(s *string) pgtype.UUID {
	if s == nil || *s == "" {
		return pgtype.UUID{Valid: false}
	}
	parsed, err := uuid.Parse(*s)
	if err != nil {
		return pgtype.UUID{Valid: false}
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}
}

func nullableTextArg(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}
