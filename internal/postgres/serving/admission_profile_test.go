package serving

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/router"
	"weave-os/router/internal/sqlc"
	"weave-os/router/internal/subscriptions/entitlement"
)

const (
	activePlanQuery                   = "GetActiveServingSubscriberPlan"
	routingModelAssignmentQuery       = "GetServingRoutingModelProfileAssignment"
	installationAssignmentQuery       = "GetServingProfileAssignment"
	efficientProfileKey               = "6f1c2b0e-3d4a-4f5b-8c6d-7e8f9a0b1c2d"
	installationProfileKey            = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	efficientAssignmentGen      int64 = 11
	installationAssignmentGen         = int64(5)
	planEntitlementVersion            = int64(3)
)

// profileProjectionDB answers the three profile-projection queries from fixtures and
// records which ones admission actually issued.
type profileProjectionDB struct {
	plan                   *sqlc.GetActiveServingSubscriberPlanRow
	efficientAssignment    *sqlc.GetServingRoutingModelProfileAssignmentRow
	installationAssignment *sqlc.GetServingProfileAssignmentRow
	issued                 []string
}

func (*profileProjectionDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec call")
}

func (*profileProjectionDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query call")
}

func (db *profileProjectionDB) QueryRow(_ context.Context, query string, args ...any) pgx.Row {
	switch {
	case strings.Contains(query, "name: "+activePlanQuery+" "):
		db.issued = append(db.issued, activePlanQuery)
		if db.plan == nil {
			return profileProjectionRow{err: sql.ErrNoRows}
		}
		return profileProjectionRow{values: []any{db.plan.Version, db.plan.Plan}}
	case strings.Contains(query, "name: "+routingModelAssignmentQuery+" "):
		db.issued = append(db.issued, routingModelAssignmentQuery)
		if args[1] != string(router.ModelAutoEfficient) || db.efficientAssignment == nil {
			return profileProjectionRow{err: sql.ErrNoRows}
		}
		return profileProjectionRow{values: []any{db.efficientAssignment.ProfileKey, db.efficientAssignment.AssignmentGeneration}}
	case strings.Contains(query, "name: "+installationAssignmentQuery+" "):
		db.issued = append(db.issued, installationAssignmentQuery)
		if db.installationAssignment == nil {
			return profileProjectionRow{err: sql.ErrNoRows}
		}
		return profileProjectionRow{values: []any{db.installationAssignment.ProfileKey, db.installationAssignment.AssignmentGeneration}}
	}
	return profileProjectionRow{err: fmt.Errorf("unexpected query %q", query)}
}

type profileProjectionRow struct {
	values []any
	err    error
}

func (row profileProjectionRow) Scan(dest ...any) error {
	if row.err != nil {
		return row.err
	}
	if len(dest) != len(row.values) {
		return fmt.Errorf("scan into %d targets, have %d values", len(dest), len(row.values))
	}
	for i, value := range row.values {
		switch target := dest[i].(type) {
		case *int64:
			v, ok := value.(int64)
			if !ok {
				return fmt.Errorf("value %T does not match *int64", value)
			}
			*target = v
		case *string:
			v, ok := value.(string)
			if !ok {
				return fmt.Errorf("value %T does not match *string", value)
			}
			*target = v
		case *uuid.UUID:
			v, ok := value.(uuid.UUID)
			if !ok {
				return fmt.Errorf("value %T does not match *uuid.UUID", value)
			}
			*target = v
		case *pgtype.UUID:
			v, ok := value.(pgtype.UUID)
			if !ok {
				return fmt.Errorf("value %T does not match *pgtype.UUID", value)
			}
			*target = v
		default:
			return fmt.Errorf("unsupported scan target %T", target)
		}
	}
	return nil
}

func activeMaxPlan() *sqlc.GetActiveServingSubscriberPlanRow {
	return &sqlc.GetActiveServingSubscriberPlanRow{Version: planEntitlementVersion, Plan: string(entitlement.PlanMax)}
}

func efficientAssignment() *sqlc.GetServingRoutingModelProfileAssignmentRow {
	return &sqlc.GetServingRoutingModelProfileAssignmentRow{ProfileKey: uuid.MustParse(efficientProfileKey), AssignmentGeneration: efficientAssignmentGen}
}

func installationAssignment() *sqlc.GetServingProfileAssignmentRow {
	return &sqlc.GetServingProfileAssignmentRow{ProfileKey: pgtype.UUID{Bytes: uuid.MustParse(installationProfileKey), Valid: true}, AssignmentGeneration: installationAssignmentGen}
}

func TestProjectServingProfileHonoursPlansAndRoutingModelAssignments(t *testing.T) {
	t.Parallel()

	maxProfile, ok := entitlement.ServingProfileFor(entitlement.PlanMax)
	require.True(t, ok)
	planSubject := &auth.CredentialSubject{ID: uuid.NewString()}

	runProfileProjectionCases(t, []profileProjectionCase{
		{
			name:         "plan holder on weave-auto-efficient is served by the installation's efficient assignment",
			subject:      planSubject,
			routingModel: router.ModelAutoEfficient,
			db:           &profileProjectionDB{plan: activeMaxPlan(), efficientAssignment: efficientAssignment(), installationAssignment: installationAssignment()},
			want:         policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: efficientProfileKey, AssignmentGeneration: efficientAssignmentGen},
			wantIssued:   []string{routingModelAssignmentQuery},
		},
		{
			name:         "plan holder on weave-auto-efficient without an efficient assignment is still refused",
			subject:      planSubject,
			routingModel: router.ModelAutoEfficient,
			db:           &profileProjectionDB{plan: activeMaxPlan(), installationAssignment: installationAssignment()},
			wantErr:      policyregistry.ErrRoutingModelNotAssigned,
			wantIssued:   []string{routingModelAssignmentQuery, activePlanQuery},
		},
		{
			name:         "plan holder on weave-auto keeps the plan's profile and entitlement",
			subject:      planSubject,
			routingModel: router.ModelAutomatic,
			db:           &profileProjectionDB{plan: activeMaxPlan(), efficientAssignment: efficientAssignment(), installationAssignment: installationAssignment()},
			want: policyregistry.AdmissionProjection{
				Target: policyregistry.TargetStable, ProfileKey: maxProfile.Key, ProfileName: maxProfile.Name,
				Plan: entitlement.PlanMax, EntitlementVersion: planEntitlementVersion, AssignmentGeneration: planEntitlementVersion,
			},
			wantIssued: []string{activePlanQuery},
		},
		{
			name:         "key without a plan on weave-auto-efficient uses the efficient assignment",
			subject:      planSubject,
			routingModel: router.ModelAutoEfficient,
			db:           &profileProjectionDB{efficientAssignment: efficientAssignment(), installationAssignment: installationAssignment()},
			want:         policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: efficientProfileKey, AssignmentGeneration: efficientAssignmentGen},
			wantIssued:   []string{routingModelAssignmentQuery},
		},
		{
			name:         "key without a plan on weave-auto uses the installation assignment",
			subject:      planSubject,
			routingModel: router.ModelAutomatic,
			db:           &profileProjectionDB{efficientAssignment: efficientAssignment(), installationAssignment: installationAssignment()},
			want:         policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: installationProfileKey, AssignmentGeneration: installationAssignmentGen},
			wantIssued:   []string{activePlanQuery, installationAssignmentQuery},
		},
		{
			name:         "installation key without a subject on weave-auto uses the installation assignment",
			routingModel: router.ModelAutomatic,
			db:           &profileProjectionDB{installationAssignment: installationAssignment()},
			want:         policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: installationProfileKey, AssignmentGeneration: installationAssignmentGen},
			wantIssued:   []string{installationAssignmentQuery},
		},
	})
}

func TestProjectServingProfileDefaultsWeaveAutoEfficientWithoutAnAssignment(t *testing.T) {
	t.Parallel()

	planSubject := &auth.CredentialSubject{ID: uuid.NewString()}
	runProfileProjectionCases(t, []profileProjectionCase{
		{
			name:         "key without a plan on weave-auto-efficient and no efficient assignment serves the default efficient profile",
			subject:      planSubject,
			routingModel: router.ModelAutoEfficient,
			db:           &profileProjectionDB{installationAssignment: installationAssignment()},
			want:         policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: entitlement.DefaultEfficientProfileKey},
			wantIssued:   []string{routingModelAssignmentQuery, activePlanQuery},
		},
		{
			name:         "installation key without a subject on weave-auto-efficient serves the default efficient profile",
			routingModel: router.ModelAutoEfficient,
			db:           &profileProjectionDB{installationAssignment: installationAssignment()},
			want:         policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: entitlement.DefaultEfficientProfileKey},
			wantIssued:   []string{routingModelAssignmentQuery},
		},
		{
			name:         "installation key without a subject on weave-auto-efficient keeps its explicit assignment",
			routingModel: router.ModelAutoEfficient,
			db:           &profileProjectionDB{efficientAssignment: efficientAssignment()},
			want:         policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: efficientProfileKey, AssignmentGeneration: efficientAssignmentGen},
			wantIssued:   []string{routingModelAssignmentQuery},
		},
	})
}

type profileProjectionCase struct {
	name         string
	subject      *auth.CredentialSubject
	routingModel router.RoutingModel
	db           *profileProjectionDB
	want         policyregistry.AdmissionProjection
	wantErr      error
	wantIssued   []string
}

func runProfileProjectionCases(t *testing.T, cases []profileProjectionCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable}
			err := projectServingProfile(context.Background(), sqlc.New(tc.db), uuid.New(), tc.subject, tc.routingModel, &projection)
			assert.Equal(t, tc.wantIssued, tc.db.issued)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, projection)
		})
	}
}
