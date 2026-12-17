package policyshadow

import (
	"context"
	"errors"
	"time"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/observability/logsafe"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry"
)

type RoutingModelProfiles interface {
	ProfileKey(ctx context.Context, installationID string, model router.RoutingModel) (profileKey string, assigned bool, err error)
}

type RecipeRecorder struct {
	Store       telemetry.PolicyShadowStore
	Profiles    RoutingModelProfiles
	Replayer    router.RecipeShadowReplayer
	ShadowModel router.RoutingModel
	Now         func() time.Time
}

type RecipeTurn struct {
	InstallationID    string
	ServingStrategy   router.Strategy
	ServingProfileKey string
	Served            router.Decision
	Request           router.Request
}

func (r RecipeRecorder) Fire(ctx context.Context, turn RecipeTurn) {
	if r.Store == nil || turn.InstallationID == "" {
		return
	}
	servedFacts, scored := r.Replayer.ServedFacts(turn.Served)
	if !scored {
		return
	}
	log := observability.FromContext(ctx).With("installation_id", logsafe.String(turn.InstallationID), "shadow_routing_model", r.ShadowModel)
	observability.SafeGoContext(requestcontext.WithoutValues(ctx), log, decisionTimeout, "recipeShadowDecision", func(shadowCtx context.Context) {
		profileKey, assigned, err := r.Profiles.ProfileKey(shadowCtx, turn.InstallationID, r.ShadowModel)
		if err != nil {
			log.Warn("Recipe shadow profile lookup failed", "reason", recipeShadowProfileLookupFailed)
			log.Debug("Recipe shadow profile lookup error detail", "err", err)
			return
		}
		if !assigned || profileKey == turn.ServingProfileKey {
			return
		}
		started := r.Now()
		pick, replayErr := r.Replayer.Replay(shadowCtx, profileKey, turn.Served, turn.Request)
		if errors.Is(replayErr, router.ErrRecipeShadowProfileInactive) {
			return
		}
		event := telemetry.PolicyShadowDecision{
			InstallationID:           turn.InstallationID,
			OrganizationID:           turn.Request.OrganizationID,
			RolloutID:                turn.Request.RolloutID,
			ClientApp:                turn.Request.ClientApp,
			TrainingAllowed:          turn.Request.TrainingAllowed,
			ServingStrategy:          string(turn.ServingStrategy),
			ServingModel:             turn.Served.Model,
			ServingProvider:          turn.Served.Provider,
			ShadowStrategy:           string(turn.ServingStrategy),
			ShadowRoutingModel:       string(r.ShadowModel),
			ServingProfileKey:        turn.ServingProfileKey,
			ShadowProfileKey:         profileKey,
			ClassifierPredictedLabel: servedFacts.PredictedLabel,
			ServingPolicyGroup:       servedFacts.PolicyGroup,
			ServingRosterArmID:       servedFacts.RosterArmID,
			ShadowLatencyMs:          r.Now().Sub(started).Milliseconds(),
		}
		applyServingMetadata(&event, turn.Served.Metadata)
		if replayErr != nil {
			event.ShadowError = string(recipeShadowFailureFor(replayErr))
			log.Warn("Recipe shadow replay failed", "reason", event.ShadowError)
			log.Debug("Recipe shadow replay error detail", "err", replayErr)
		} else {
			event.ShadowModel = pick.Model
			event.ShadowProvider = pick.Provider
			event.ShadowPolicyArtifactSHA256 = pick.PolicySHA256
			event.ShadowPolicyGroup = pick.PolicyGroup
			event.ShadowRosterArmID = pick.RosterArmID
			event.ModelsAgree = pick.Model == event.ServingModel
		}
		if insertErr := r.Store.InsertPolicyShadowDecision(shadowCtx, event); insertErr != nil {
			log.Warn("Recipe shadow decision insert failed", "reason", recipeShadowInsertFailed)
			log.Debug("Recipe shadow decision insert error detail", "err", insertErr)
		}
	})
}

type recipeShadowFailure string

const (
	recipeShadowNoEligibleArm       recipeShadowFailure = "no_eligible_arm"
	recipeShadowReplayFailed        recipeShadowFailure = "replay_failed"
	recipeShadowProfileLookupFailed recipeShadowFailure = "profile_lookup_failed"
	recipeShadowInsertFailed        recipeShadowFailure = "insert_failed"
)

func recipeShadowFailureFor(err error) recipeShadowFailure {
	switch {
	case errors.Is(err, router.ErrRecipeShadowNoEligibleArm):
		return recipeShadowNoEligibleArm
	default:
		return recipeShadowReplayFailed
	}
}
