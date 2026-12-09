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
			installation := sqlc.GetServingInstallationForAdmissionRow{ID: uuid.New()}
			err := projectAdmissionServingProfile(t.Context(), sqlc.New(tc.db), installation, tc.subject, tc.routingModel, &projection)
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

type servingProfileKey struct {
	credentialSubject *uuid.UUID
	poolSubject       *uuid.UUID
}

func projectServingProfileForKey(ctx context.Context, installationID string, db *subscriberPlanDB, key servingProfileKey) (policyregistry.AdmissionProjection, error) {
	var subject *auth.CredentialSubject
	if key.credentialSubject != nil {
		subject = &auth.CredentialSubject{ID: key.credentialSubject.String()}
	}
	var pool pgtype.UUID
	if key.poolSubject != nil {
		pool = pgtype.UUID{Bytes: *key.poolSubject, Valid: true}
	}
	projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable}
	installation := sqlc.GetServingInstallationForAdmissionRow{ID: uuid.MustParse(installationID), PoolSubjectID: pool}
	err := projectAdmissionServingProfile(ctx, sqlc.New(db), installation, subject, router.ModelAutomatic, &projection)
	return projection, err
}

func TestServingProfileSubscriberPrecedence(t *testing.T) {
	t.Parallel()

	installationID := "10000000-0000-4000-8000-000000000001"
	caller := uuid.MustParse("10000000-0000-4000-8000-000000000003")
	pool := uuid.MustParse("10000000-0000-4000-8000-000000000004")
	owner := uuid.MustParse("10000000-0000-4000-8000-000000000005")
	for _, tc := range []struct {
		name               string
		callerInstallation string
		credentialSubject  *uuid.UUID
		callerHasPlan      bool
		wantLookups        []uuid.UUID
	}{
		{name: "credential subject wins", callerInstallation: installationID, credentialSubject: &owner, callerHasPlan: true, wantLookups: []uuid.UUID{owner}},
		{name: "resolved caller wins over pool", callerInstallation: installationID, callerHasPlan: true, wantLookups: []uuid.UUID{caller}},
		{name: "seatless caller falls back to pool", callerInstallation: installationID, wantLookups: []uuid.UUID{caller, pool}},
		{name: "other installation caller is ignored", callerInstallation: uuid.NewString(), callerHasPlan: true, wantLookups: []uuid.UUID{pool}},
		{name: "pool wins without a resolved caller", wantLookups: []uuid.UUID{pool}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := requestcontext.WithClientIdentity(t.Context(), requestcontext.ClientIdentity{Email: "caller@example.test"})
			ctx = requestcontext.WithAllowanceSubscriber(ctx, tc.callerInstallation, caller.String())
			plans := map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{pool: activeMaxPlan(), owner: activeMaxPlan()}
			if tc.callerHasPlan {
				plans[caller] = activeMaxPlan()
			}
			db := &subscriberPlanDB{plans: plans}
			projection, err := projectServingProfileForKey(ctx, installationID, db, servingProfileKey{credentialSubject: tc.credentialSubject, poolSubject: &pool})
			require.NoError(t, err)
			assert.Equal(t, tc.wantLookups, db.planLookups)
			assert.Equal(t, "75018458-5306-5d29-9911-ec06c5376a9f", projection.ProfileKey)
			assert.Equal(t, "max-default", projection.ProfileName)
			assert.Equal(t, entitlement.PlanMax, projection.Plan)
		})
	}
}

func TestServingProfileResolvesConvertedKeyPlanFromPool(t *testing.T) {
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
		key         servingProfileKey
		plans       map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow
		want        policyregistry.AdmissionProjection
		wantLookups []uuid.UUID
	}{
		{
			name:        "seat subject Max plan",
			key:         servingProfileKey{credentialSubject: &seat, poolSubject: &pool},
			plans:       map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{seat: activeMaxPlan()},
			want:        maxProjection,
			wantLookups: []uuid.UUID{seat},
		},
		{
			name:        "converted ownerless key uses pool subject Max plan",
			key:         servingProfileKey{poolSubject: &pool},
			plans:       map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{pool: activeMaxPlan()},
			want:        maxProjection,
			wantLookups: []uuid.UUID{pool},
		},
		{
			name:        "retired subject Max plan grants no profile",
			key:         servingProfileKey{poolSubject: &pool},
			plans:       map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{retired: activeMaxPlan()},
			want:        installationProjection,
			wantLookups: []uuid.UUID{pool},
		},
		{
			name:  "null pool subject keeps installation assignment",
			plans: map[uuid.UUID]*sqlc.GetActiveServingSubscriberPlanRow{retired: activeMaxPlan()},
			want:  installationProjection,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db := &subscriberPlanDB{profileProjectionDB: profileProjectionDB{installationAssignment: installationAssignment()}, plans: tc.plans}
			projection, err := projectServingProfileForKey(context.Background(), uuid.NewString(), db, tc.key)
			require.NoError(t, err)
			assert.Equal(t, tc.want, projection)
			assert.Equal(t, tc.wantLookups, db.planLookups)
		})
	}
}

func TestServingPlanSubscriberOrder(t *testing.T) {
	t.Parallel()

	seat := uuid.MustParse("5ea70000-0000-4000-8000-000000000001")
	pool := uuid.MustParse("90010000-0000-4000-8000-000000000002")
	poolUUID := pgtype.UUID{Bytes: pool, Valid: true}

	for _, tc := range []struct {
		name    string
		subject *auth.CredentialSubject
		want    []uuid.UUID
	}{
		{name: "credential subject", subject: &auth.CredentialSubject{ID: seat.String()}, want: []uuid.UUID{seat}},
		{name: "pool subject", want: []uuid.UUID{pool}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := servingPlanSubscribers(context.Background(), sqlc.GetServingInstallationForAdmissionRow{ID: uuid.New(), PoolSubjectID: poolUUID}, tc.subject)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	got, err := servingPlanSubscribers(context.Background(), sqlc.GetServingInstallationForAdmissionRow{ID: uuid.New()}, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}
