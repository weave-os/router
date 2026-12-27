package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"
)

type CredentialSubjectRepo struct{ pool *pgxpool.Pool }

func NewCredentialSubjectRepo(pool *pgxpool.Pool) *CredentialSubjectRepo {
	return &CredentialSubjectRepo{pool: pool}
}

func (r *CredentialSubjectRepo) GetCredentialSubject(ctx context.Context, subjectID, installationID string) (*auth.CredentialSubject, error) {
	subjectUUID, err := uuid.Parse(subjectID)
	if err != nil {
		return nil, err
	}
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return nil, err
	}
	projection, err := dbbudget.Queries(r.pool).GetServingSubjectForAdmission(ctx, sqlc.GetServingSubjectForAdmissionParams{
		SubjectID:      subjectUUID,
		InstallationID: installationUUID,
	})
	if err != nil {
		return nil, err
	}
	return &auth.CredentialSubject{
		ID:                   projection.RouterCredentialSubject.ID.String(),
		ProjectionComplete:   projection.RouterCredentialSubject.ProjectionComplete,
		InternalEnrolled:     projection.RouterCredentialSubject.InternalEnrolled,
		EnrollmentGeneration: projection.RouterCredentialSubject.EnrollmentGeneration,
		AccessEnabled:        projection.AccessEnabled,
		RevokedAt:            timestamptzPtr(projection.RouterCredentialSubject.RevokedAt),
	}, nil
}

func (r *CredentialSubjectRepo) GetSubscriberForEmail(ctx context.Context, installationID, email string) (string, error) {
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return "", err
	}
	subjectID, err := dbbudget.Queries(r.pool).GetCredentialSubjectForRequestEmail(ctx, sqlc.GetCredentialSubjectForRequestEmailParams{
		InstallationID: installationUUID, Email: email,
	})
	if err != nil {
		return "", err
	}
	return subjectID.String(), nil
}

func (r *CredentialSubjectRepo) GetEmailForSubject(ctx context.Context, installationID, subjectID string) (string, error) {
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return "", err
	}
	subjectUUID, err := uuid.Parse(subjectID)
	if err != nil {
		return "", err
	}
	return dbbudget.Queries(r.pool).GetRequestEmailForCredentialSubject(ctx, sqlc.GetRequestEmailForCredentialSubjectParams{
		InstallationID: installationUUID,
		SubjectID:      subjectUUID,
	})
}

func (r *CredentialSubjectRepo) CreatePending(ctx context.Context, externalID string, key auth.CreateAPIKeyParams) (*auth.APIKey, error) {
	installationID, err := uuid.Parse(key.InstallationID)
	if err != nil {
		return nil, err
	}
	if key.Scope.Normalized() != auth.ScopeRouting {
		return nil, auth.ErrInvalidKeyScope
	}
	var created *auth.APIKey
	err = pgx.BeginFunc(ctx, dbbudget.NewDBTX(r.pool), func(tx pgx.Tx) error {
		queries := dbbudget.Queries(tx)
		installations, err := queries.GetServingInstallationsForProjection(ctx, sqlc.GetServingInstallationsForProjectionParams{InstallationIds: []uuid.UUID{installationID}, ExternalID: externalID})
		if err != nil {
			return err
		}
		if len(installations) != 1 {
			return auth.ErrInstallationNotFound
		}
		subject, err := queries.InsertCredentialSubject(ctx)
		if err != nil {
			return err
		}
		if err := queries.InsertCredentialSubjectInstallation(ctx, sqlc.InsertCredentialSubjectInstallationParams{SubjectID: subject.ID, InstallationID: installationID}); err != nil {
			return err
		}
		row, err := queries.InsertPersonalRoutingKey(ctx, sqlc.InsertPersonalRoutingKeyParams{InstallationID: installationID, SubjectID: subject.ID, ExternalID: key.ExternalID, Name: key.Name, KeyPrefix: key.KeyPrefix, KeyHash: key.KeyHash, KeySuffix: key.KeySuffix})
		if err != nil {
			return err
		}
		created = toAuthAPIKey(row)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("create pending personal credential: %w", err)
	}
	return created, nil
}

func (r *CredentialSubjectRepo) Rotate(ctx context.Context, externalID, subjectID, previousKeyID string, replacement auth.CreateAPIKeyParams) (*auth.APIKey, error) {
	installationID, err := uuid.Parse(replacement.InstallationID)
	if err != nil {
		return nil, err
	}
	subjectUUID, err := uuid.Parse(subjectID)
	if err != nil {
		return nil, err
	}
	keyUUID, err := uuid.Parse(previousKeyID)
	if err != nil {
		return nil, err
	}
	if replacement.Scope.Normalized() != auth.ScopeRouting {
		return nil, auth.ErrInvalidKeyScope
	}
	var created *auth.APIKey
	err = pgx.BeginFunc(ctx, dbbudget.NewDBTX(r.pool), func(tx pgx.Tx) error {
		queries := dbbudget.Queries(tx)
		installations, err := queries.GetServingInstallationsForProjection(ctx, sqlc.GetServingInstallationsForProjectionParams{InstallationIds: []uuid.UUID{installationID}, ExternalID: externalID})
		if err != nil {
			return err
		}
		if len(installations) != 1 {
			return auth.ErrInstallationNotFound
		}
		key, err := queries.GetServingCredentialForAdmission(ctx, sqlc.GetServingCredentialForAdmissionParams{APIKeyID: keyUUID, InstallationID: installationID})
		if err != nil {
			return err
		}
		if !key.CredentialSubjectID.Valid || uuid.UUID(key.CredentialSubjectID.Bytes) != subjectUUID {
			return auth.ErrPersonalCredentialRequired
		}
		projection, err := queries.GetServingSubjectForAdmission(ctx, sqlc.GetServingSubjectForAdmissionParams{SubjectID: subjectUUID, InstallationID: installationID})
		if err != nil {
			return err
		}
		if !projection.RouterCredentialSubject.ProjectionComplete || projection.RouterCredentialSubject.RevokedAt.Valid || !projection.AccessEnabled {
			return auth.ErrPersonalCredentialRequired
		}
		changed, err := queries.SoftDeleteModelRouterAPIKey(ctx, sqlc.SoftDeleteModelRouterAPIKeyParams{ID: keyUUID, InstallationID: installationID})
		if err != nil {
			return err
		}
		if changed != 1 {
			return auth.ErrAPIKeyNotFound
		}
		row, err := queries.InsertPersonalRoutingKey(ctx, sqlc.InsertPersonalRoutingKeyParams{InstallationID: installationID, SubjectID: subjectUUID, ExternalID: replacement.ExternalID, Name: replacement.Name, KeyPrefix: replacement.KeyPrefix, KeyHash: replacement.KeyHash, KeySuffix: replacement.KeySuffix})
		if err != nil {
			return err
		}
		created = toAuthAPIKey(row)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("rotate personal credential: %w", err)
	}
	return created, nil
}

func (r *CredentialSubjectRepo) ProjectProfile(ctx context.Context, externalID string, installationIDs []string, profileKey string) error {
	if len(installationIDs) == 0 {
		return errors.New("profile projection requires installations")
	}
	parsedIDs := make([]uuid.UUID, 0, len(installationIDs))
	seen := make(map[uuid.UUID]struct{}, len(installationIDs))
	for _, id := range installationIDs {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return err
		}
		if _, duplicate := seen[parsed]; duplicate {
			return errors.New("duplicate profile projection installation")
		}
		seen[parsed] = struct{}{}
		parsedIDs = append(parsedIDs, parsed)
	}
	profile := uuidOrNil("")
	if profileKey != "" {
		parsed, err := uuid.Parse(profileKey)
		if err != nil || parsed == uuid.Nil {
			return errors.New("invalid profile assignment key")
		}
		profile = uuidOrNil(parsed.String())
	}
	err := pgx.BeginFunc(ctx, dbbudget.NewDBTX(r.pool), func(tx pgx.Tx) error {
		queries := dbbudget.Queries(tx)
		locked, err := queries.GetServingInstallationsForProjection(ctx, sqlc.GetServingInstallationsForProjectionParams{InstallationIds: parsedIDs, ExternalID: externalID})
		if err != nil {
			return err
		}
		if len(locked) != len(parsedIDs) {
			return auth.ErrInstallationNotFound
		}
		for _, id := range locked {
			if _, err := queries.UpsertServingProfileAssignment(ctx, sqlc.UpsertServingProfileAssignmentParams{InstallationID: id, ProfileKey: profile}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("project organization profile assignment: %w", err)
	}
	return nil
}
