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
	"weave-os/router/internal/requestcontext"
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

	for _, tc := range []struct {
		name         string
		subject      *auth.CredentialSubject
		routingModel router.RoutingModel
		db           *profileProjectionDB
		want         policyregistry.AdmissionProjection
		wantErr      error
		wantIssued   []string
	}{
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
			wantIssued:   []string{routingModelAssignmentQuery},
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
			name:         "key without a plan on weave-auto-efficient and no efficient assignment is refused",
			subject:      planSubject,
			routingModel: router.ModelAutoEfficient,
			db:           &profileProjectionDB{installationAssignment: installationAssignment()},
			wantErr:      policyregistry.ErrRoutingModelNotAssigned,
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable}
			planSubscriber := servingPlanSubscriber(context.Background(), uuid.NewString(), tc.subject, pgtype.UUID{})
			err := projectServingProfile(context.Background(), sqlc.New(tc.db), uuid.New(), planSubscriber, tc.routingModel, &projection)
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

// subscriberPlanDB answers the plan lookup per subscriber, so a test can place
// the Max entitlement on one subject and prove which subjects admission read.
type subscriberPlanDB struct {
	profileProjectionDB
	plans       map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow
	planLookups []uuid.UUID
}

func (db *subscriberPlanDB) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if !strings.Contains(query, "name: "+activePlanQuery+" ") {
		return db.profileProjectionDB.QueryRow(ctx, query, args...)
	}
	db.issued = append(db.issued, activePlanQuery)
	subscriber, ok := args[0].(uuid.UUID)
	if !ok {
		return profileProjectionRow{err: fmt.Errorf("plan lookup argument %T is not a uuid", args[0])}
	}
	db.planLookups = append(db.planLookups, subscriber)
	plan := db.plans[subscriber]
	if plan == nil {
		return profileProjectionRow{err: sql.ErrNoRows}
	}
	return profileProjectionRow{values: []any{plan.Version, plan.Plan}}
}

// convertedKeyFixture describes the key admission sees after a personal key is
// converted to an ownerless team key: the credential subject is gone, the
// installation's pool subject may hold the plan, and the retired subject is
// kept only for serving-state identity.
type convertedKeyFixture struct {
	credentialSubject *uuid.UUID
	poolSubject       *uuid.UUID
	retiredSubject    *uuid.UUID
}

// projectConvertedKeyProfile is the one place these regressions call the
// production projection, so a signature change touches only this helper.
func projectConvertedKeyProfile(db *subscriberPlanDB, key convertedKeyFixture) (policyregistry.AdmissionProjection, error) {
	var subject *auth.CredentialSubject
	if key.credentialSubject != nil {
		subject = &auth.CredentialSubject{ID: key.credentialSubject.String()}
	}
	var pool pgtype.UUID
	if key.poolSubject != nil {
		pool = pgtype.UUID{Bytes: *key.poolSubject, Valid: true}
	}
	projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable}
	planSubscriber := servingPlanSubscriber(context.Background(), uuid.NewString(), subject, pool)
	err := projectServingProfile(context.Background(), sqlc.New(db), uuid.New(), planSubscriber, router.ModelAutomatic, &projection)
	return projection, err
}

func TestServingProfileResolvesPlanFromTheAllowanceSubscriber(t *testing.T) {
	t.Parallel()

	maxProfile, ok := entitlement.ServingProfileFor(entitlement.PlanMax)
	require.True(t, ok)
	require.Equal(t, "75018458-5306-5d29-9911-ec06c5376a9f", maxProfile.Key)
	require.Equal(t, "max-default", maxProfile.Name)
	maxProjection := policyregistry.AdmissionProjection{
		Target: policyregistry.TargetStable, ProfileKey: maxProfile.Key, ProfileName: maxProfile.Name,
		Plan: entitlement.PlanMax, EntitlementVersion: planEntitlementVersion, AssignmentGeneration: planEntitlementVersion,
	}
	installationProjection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, ProfileKey: installationProfileKey, AssignmentGeneration: installationAssignmentGen}

	seat := uuid.MustParse("5ea70000-0000-4000-8000-000000000001")
	pool := uuid.MustParse("90010000-0000-4000-8000-000000000002")
	retired := uuid.MustParse("4e710000-0000-4000-8000-000000000003")

	for _, tc := range []struct {
		name        string
		key         convertedKeyFixture
		plans       map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow
		want        policyregistry.AdmissionProjection
		wantLookups []uuid.UUID
		anyLookups  bool
	}{
		{
			name:        "Max plan on the caller's seat subject serves max-default",
			key:         convertedKeyFixture{credentialSubject: &seat, poolSubject: &pool},
			plans:       map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{seat: activeMaxPlan()},
			want:        maxProjection,
			wantLookups: []uuid.UUID{seat},
		},
		{
			name:        "seat subject's plan wins over the pool subject's",
			key:         convertedKeyFixture{credentialSubject: &seat, poolSubject: &pool},
			plans:       map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{seat: activeMaxPlan(), pool: activeMaxPlan()},
			want:        maxProjection,
			wantLookups: []uuid.UUID{seat},
		},
		{
			name:        "converted ownerless key with Max only on the pool subject serves max-default",
			key:         convertedKeyFixture{poolSubject: &pool, retiredSubject: &retired},
			plans:       map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{pool: activeMaxPlan()},
			want:        maxProjection,
			wantLookups: []uuid.UUID{pool},
		},
		{
			name:       "Max plan on the retired subject alone grants no plan profile",
			key:        convertedKeyFixture{poolSubject: &pool, retiredSubject: &retired},
			plans:      map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{retired: activeMaxPlan()},
			want:       installationProjection,
			anyLookups: true,
		},
		{
			name:  "ownerless key on an installation without a pool subject keeps the installation assignment",
			key:   convertedKeyFixture{retiredSubject: &retired},
			plans: map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{retired: activeMaxPlan()},
			want:  installationProjection,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db := &subscriberPlanDB{
				profileProjectionDB: profileProjectionDB{installationAssignment: installationAssignment()},
				plans:               tc.plans,
			}
			projection, err := projectConvertedKeyProfile(db, tc.key)
			require.NoError(t, err)
			assert.Equal(t, tc.want, projection)
			assert.NotContains(t, db.planLookups, retired, "the retired subject keeps serving state only; it never selects a plan")
			if !tc.anyLookups {
				assert.Equal(t, tc.wantLookups, db.planLookups)
			}
		})
	}
}

func TestServingPlanSubscriberPrefersTheCallerSubscriberOnTheSameInstallation(t *testing.T) {
	t.Parallel()

	installation := uuid.NewString()
	caller := uuid.MustParse("ca110000-0000-4000-8000-000000000004")
	seat := uuid.MustParse("5ea70000-0000-4000-8000-000000000001")
	pool := uuid.MustParse("90010000-0000-4000-8000-000000000002")
	poolUUID := pgtype.UUID{Bytes: pool, Valid: true}
	callerCtx := requestcontext.WithAllowanceSubscriber(context.Background(), installation, caller.String())

	for _, tc := range []struct {
		name    string
		ctx     context.Context
		subject *auth.CredentialSubject
		pool    pgtype.UUID
		want    *uuid.UUID
	}{
		{name: "credential subject wins over the caller subscriber", ctx: callerCtx, subject: &auth.CredentialSubject{ID: seat.String()}, pool: poolUUID, want: &seat},
		{name: "caller subscriber wins over the pool subject", ctx: callerCtx, pool: poolUUID, want: &caller},
		{name: "caller subscriber from another installation is ignored", ctx: requestcontext.WithAllowanceSubscriber(context.Background(), uuid.NewString(), caller.String()), pool: poolUUID, want: &pool},
		{name: "no caller subscriber falls back to the pool subject", ctx: context.Background(), pool: poolUUID, want: &pool},
		{name: "no subscriber at all", ctx: context.Background()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, servingPlanSubscriber(tc.ctx, installation, tc.subject, tc.pool))
		})
	}
}
