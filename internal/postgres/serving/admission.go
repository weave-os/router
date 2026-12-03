package serving

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/router"
	"weave-os/router/internal/sqlc"
	"weave-os/router/internal/subscriptions/entitlement"
)

type ServingAdmissionRepo struct {
	pool          *pgxpool.Pool
	environment   policyregistry.Environment
	worker        policyregistry.ServingTarget
	workerChannel policyregistry.ServingChannel
}

func (r *ServingAdmissionRepo) ForWorker(worker policyregistry.ServingTarget, channel policyregistry.ServingChannel) (*ServingAdmissionRepo, error) {
	if err := policyregistry.ValidateWorkerChannel(worker, channel); err != nil {
		return nil, err
	}
	scoped := *r
	scoped.worker = worker
	scoped.workerChannel = channel
	return &scoped, nil
}

func NewServingAdmissionRepo(pool *pgxpool.Pool, environment policyregistry.Environment) (*ServingAdmissionRepo, error) {
	if pool == nil {
		return nil, errors.New("serving admission requires router primary pool")
	}
	if err := policyregistry.ValidateEnvironment(environment); err != nil {
		return nil, err
	}
	return &ServingAdmissionRepo{pool: pool, environment: environment}, nil
}

func (r *ServingAdmissionRepo) Admit(ctx context.Context, installationID, apiKeyID, clientSessionID string, decide policyregistry.AdmissionDecision) (policyregistry.AdmissionScope, policyregistry.SessionReleaseBinding, error) {
	timing := admissionTiming{started: time.Now(), outcome: admissionFailed}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	defer func() { timing.emit(ctx) }()
	var scope policyregistry.AdmissionScope
	var admitted policyregistry.SessionReleaseBinding
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return scope, admitted, err
	}
	keyUUID, err := uuid.Parse(apiKeyID)
	if err != nil {
		return scope, admitted, err
	}
	if decide == nil {
		return scope, admitted, errors.New("admission decision is required")
	}
	request := admissionRequest{installationUUID: installationUUID, keyUUID: keyUUID, installationID: installationID, keyID: apiKeyID, sessionID: clientSessionID}
	scope, admitted, err = r.admitWithProjection(ctx, request, decide, &timing)
	if err != nil {
		timing.outcome = admissionOutcomeFor(err)
		return policyregistry.AdmissionScope{}, policyregistry.SessionReleaseBinding{}, logAdmissionFailure(ctx, installationID, err)
	}
	timing.outcome = admissionAdmitted
	timing.activationID = admitted.ActivationID
	return scope, admitted, nil
}

type admissionRequest struct {
	installationUUID, keyUUID        uuid.UUID
	installationID, keyID, sessionID string
}

type admissionInput struct {
	scope        policyregistry.AdmissionScope
	projection   policyregistry.AdmissionProjection
	previous     *policyregistry.SessionReleaseBinding
	routingModel router.RoutingModel
	inherited    bool
}

func (a admissionInput) canCommit(current admissionInput, admitted policyregistry.SessionReleaseBinding) bool {
	if a.scope != current.scope || a.projection != current.projection || a.routingModel != current.routingModel || a.inherited != current.inherited {
		return false
	}
	if reflect.DeepEqual(a.previous, current.previous) {
		return true
	}
	if a.previous == nil || current.previous == nil || admitted.BindingGeneration != a.previous.BindingGeneration || current.previous.LastAdmittedAt.Before(a.previous.LastAdmittedAt) {
		return false
	}
	refreshed := *current.previous
	refreshed.LastAdmittedAt = a.previous.LastAdmittedAt
	return reflect.DeepEqual(*a.previous, refreshed)
}

func (r *ServingAdmissionRepo) admitWithProjection(ctx context.Context, request admissionRequest, decide policyregistry.AdmissionDecision, timing *admissionTiming) (policyregistry.AdmissionScope, policyregistry.SessionReleaseBinding, error) {
	var input admissionInput
	if err := r.admissionTransaction(ctx, timing, func(queries *sqlc.Queries) (err error) {
		input, err = r.loadAdmissionInput(ctx, queries, request, timing)
		return err
	}); err != nil {
		return policyregistry.AdmissionScope{}, policyregistry.SessionReleaseBinding{}, err
	}
	clock := func(ctx context.Context) (time.Time, error) {
		stamp, err := dbbudget.Queries(r.pool).GetServingAdmissionClock(ctx)
		return stamp.Time, err
	}
	for ctx.Err() == nil {
		started := time.Now()
		admitted, err := decide(ctx, policyregistry.SerializedAdmission{Projection: input.projection, Previous: input.previous, Clock: clock, Timings: &timing.registry})
		timing.decide += time.Since(started)
		if err != nil {
			return policyregistry.AdmissionScope{}, policyregistry.SessionReleaseBinding{}, err
		}
		var changed bool
		err = r.admissionTransaction(ctx, timing, func(queries *sqlc.Queries) error {
			current, err := r.loadAdmissionInput(ctx, queries, request, timing)
			if err != nil {
				return err
			}
			if changed = !input.canCommit(current, admitted); changed {
				input = current
				return nil
			}
			if !current.scope.Persistent {
				return nil
			}
			if current.previous != nil && current.previous.LastAdmittedAt.After(admitted.LastAdmittedAt) {
				admitted.LastAdmittedAt = current.previous.LastAdmittedAt
			}
			if current.inherited && current.previous.Target == admitted.Target {
				admitted.RoutingModel = current.routingModel
			}
			return persistSessionBinding(ctx, queries, request.installationUUID, current.scope, current.previous, admitted)
		})
		if err != nil {
			return policyregistry.AdmissionScope{}, policyregistry.SessionReleaseBinding{}, err
		}
		if !changed {
			return input.scope, admitted, nil
		}
	}
	return policyregistry.AdmissionScope{}, policyregistry.SessionReleaseBinding{}, ctx.Err()
}

func (r *ServingAdmissionRepo) admissionTransaction(ctx context.Context, timing *admissionTiming, run func(*sqlc.Queries) error) error {
	started := time.Now()
	defer func() { timing.transaction += time.Since(started) }()
	return pgx.BeginTxFunc(ctx, dbbudget.NewDBTX(r.pool), pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		return run(dbbudget.Queries(tx))
	})
}

func (r *ServingAdmissionRepo) loadAdmissionInput(ctx context.Context, queries *sqlc.Queries, request admissionRequest, timing *admissionTiming) (admissionInput, error) {
	projectionStart := time.Now()
	input, subject, err := r.loadAdmissionScope(ctx, queries, request)
	timing.projection += time.Since(projectionStart)
	if err != nil {
		return admissionInput{}, err
	}
	timing.target, timing.persistent = input.projection.Target, input.scope.Persistent
	input.previous, err = lockSessionBinding(ctx, queries, request.installationUUID, input.scope, timing)
	if err != nil {
		return admissionInput{}, err
	}
	if err := policyregistry.RejectSessionChannelChange(input.previous, input.projection.Target); err != nil {
		return admissionInput{}, err
	}
	profileStart := time.Now()
	input.routingModel, input.inherited = policyregistry.AdmissionRoutingModel(ctx, input.previous)
	err = projectServingProfile(ctx, queries, request.installationUUID, subject, input.routingModel, &input.projection)
	timing.projection += time.Since(profileStart)
	return input, err
}

func (r *ServingAdmissionRepo) loadAdmissionScope(ctx context.Context, queries *sqlc.Queries, request admissionRequest) (admissionInput, *auth.CredentialSubject, error) {
	installation, err := queries.GetServingInstallationForAdmission(ctx, request.installationUUID)
	if err != nil {
		return admissionInput{}, nil, err
	}
	subject, err := admitServingCredential(ctx, queries, request.installationUUID, request.keyUUID, request.keyID, request.installationID)
	if err != nil {
		return admissionInput{}, nil, err
	}
	projection, err := r.projectServingTarget(ctx, queries, request.installationUUID, subject)
	if err != nil {
		return admissionInput{}, nil, err
	}
	projection.RoutingControlsDigest = policyregistry.RoutingControlsDigest(installation.AllowedModels, installation.ExcludedModels, installation.ExcludedProviders, installation.RoutingStrategy)
	identity := request.keyID
	if subject != nil {
		identity = subject.ID
	}
	digest, persistent := policyregistry.ServingConversationDigest(identity, request.sessionID)
	scope := policyregistry.AdmissionScope{InstallationID: request.installationID, CredentialIdentity: identity, ConversationDigest: digest, Persistent: persistent}
	return admissionInput{scope: scope, projection: projection}, subject, nil
}

var _ policyregistry.ServingAdmissionStore = (*ServingAdmissionRepo)(nil)

func subscriberPlanProjection(planValue string, version int64) (policyregistry.AdmissionProjection, error) {
	plan := entitlement.Plan(planValue)
	profile, ok := entitlement.ServingProfileFor(plan)
	if !ok || version <= 0 {
		return policyregistry.AdmissionProjection{}, errors.New("active subscriber plan has no valid routing policy")
	}
	return policyregistry.AdmissionProjection{
		ProfileKey:           profile.Key,
		ProfileName:          profile.Name,
		Plan:                 plan,
		EntitlementVersion:   version,
		AssignmentGeneration: version,
	}, nil
}

func enrollmentProjection(lane sqlc.GetServingInstallationLaneEnrollmentRow, subject *auth.CredentialSubject) policyregistry.AdmissionProjection {
	projection := policyregistry.AdmissionProjection{Target: policyregistry.TargetStable, EnrollmentGeneration: lane.EnrollmentGeneration}
	if lane.InternalEnrolled {
		projection.Target = policyregistry.TargetInternal
	}
	if subject != nil {
		projection.EnrollmentGeneration += subject.EnrollmentGeneration
		if subject.InternalEnrolled {
			projection.Target = policyregistry.TargetInternal
		}
	}
	return projection
}

func projectServingProfile(ctx context.Context, queries *sqlc.Queries, installationUUID uuid.UUID, subject *auth.CredentialSubject, routingModel router.RoutingModel, projection *policyregistry.AdmissionProjection) error {
	if subject != nil && routingModel == router.ModelAutomatic {
		activePlan, err := queries.GetActiveServingSubscriberPlan(ctx, uuid.MustParse(subject.ID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			planProjection, err := subscriberPlanProjection(activePlan.Plan, activePlan.Version)
			if err != nil {
				return err
			}
			projection.ProfileKey = planProjection.ProfileKey
			projection.ProfileName = planProjection.ProfileName
			projection.Plan = planProjection.Plan
			projection.EntitlementVersion = planProjection.EntitlementVersion
			projection.AssignmentGeneration = planProjection.AssignmentGeneration
			return nil
		}
	}
	if routingModel != router.ModelAutomatic {
		assignment, err := queries.GetServingRoutingModelProfileAssignment(ctx, sqlc.GetServingRoutingModelProfileAssignmentParams{InstallationID: installationUUID, RoutingModel: string(routingModel)})
		if errors.Is(err, sql.ErrNoRows) {
			return policyregistry.ErrRoutingModelNotAssigned
		}
		if err != nil {
			return err
		}
		projection.ProfileKey = assignment.ProfileKey.String()
		projection.AssignmentGeneration = assignment.AssignmentGeneration
		return nil
	}
	assignment, err := queries.GetServingProfileAssignment(ctx, installationUUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	projection.ProfileKey = uuidString(assignment.ProfileKey)
	if projection.ProfileKey == entitlement.LegacyBoostProfileKey {
		projection.ProfileKey = ""
	}
	projection.AssignmentGeneration = assignment.AssignmentGeneration
	return nil
}
