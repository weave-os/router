package routingpolicy

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/timing"
	"weave-os/router/internal/translate"
)

const reasonWeaveSubagents = "weave_subagents"

const ForceModelSessionRole = "force_model"

type ForceModelPins struct {
	store sessionpin.Store
	now   func() time.Time
}

func NewForceModelPins(store sessionpin.Store, now func() time.Time) ForceModelPins {
	return ForceModelPins{store: store, now: now}
}

func (fp ForceModelPins) preserveControlHistory(
	ctx context.Context,
	sessionKey [sessionpin.SessionKeyLen]byte,
	nextModel string,
) error {
	existing, found, err := fp.store.Get(ctx, sessionKey, ForceModelSessionRole)
	if err != nil {
		return err
	}
	if !found || !IsUserForcedReason(existing.Reason) || existing.Model == "" || existing.Model == nextModel {
		return nil
	}
	return fp.store.UpdateUsage(context.WithoutCancel(ctx), sessionKey, ForceModelSessionRole, sessionpin.Usage{
		Strategy:            existing.Strategy,
		EndedAt:             fp.now(),
		ServedModel:         existing.Model,
		ServedProvider:      existing.Provider,
		PriorServedModel:    existing.LastServedModel,
		SessionEverSwitched: existing.HasEverSwitched,
	})
}

func (fp ForceModelPins) Set(
	ctx context.Context,
	sessionKey [sessionpin.SessionKeyLen]byte,
	installationID uuid.UUID,
	canonicalModel, provider, effort, forcedThreadKey string,
) error {
	if fp.store == nil || installationID == uuid.Nil {
		return nil
	}
	stage := timing.PathFrom(ctx).Start(timing.Bookkeeping)
	defer stage.End()
	if err := fp.preserveControlHistory(ctx, sessionKey, canonicalModel); err != nil {
		return fmt.Errorf("preserve force-model control history: %w", err)
	}
	forced := sessionpin.Pin{
		SessionKey:      sessionKey,
		Role:            ForceModelSessionRole,
		InstallationID:  installationID,
		Provider:        provider,
		Model:           canonicalModel,
		Effort:          effort,
		ForcedThreadKey: forcedThreadKey,
		Reason:          translate.ReasonUserForceModel,
		TurnCount:       1,
		PinnedUntil:     PinNeverExpires,
	}
	return fp.store.Upsert(context.WithoutCancel(ctx), forced)
}

func (fp ForceModelPins) Load(
	ctx context.Context,
	sessionKey [sessionpin.SessionKeyLen]byte,
	threadKeyHex string,
	isSubagent bool,
) (sessionpin.Pin, bool, bool) {
	if fp.store == nil {
		return sessionpin.Pin{}, false, false
	}
	stage := timing.PathFrom(ctx).Start(timing.Bookkeeping)
	defer stage.End()
	pin, found, err := fp.store.Get(ctx, sessionKey, ForceModelSessionRole)
	if err != nil {
		observability.FromContext(ctx).Error("force-model session pin lookup failed", "err", err)
		return sessionpin.Pin{}, false, false
	}
	if found && (IsUserUnforcedPin(pin) || pin.Reason == reasonWeaveSubagents) {
		return pin, false, true
	}
	if !found || !pin.PinnedUntil.After(fp.now()) || !IsUserForcedReason(pin.Reason) || pin.Model == "" || pin.Provider == "" {
		return sessionpin.Pin{}, false, false
	}
	if pin.ForcedThreadKey != "" && (isSubagent || pin.ForcedThreadKey != threadKeyHex) {
		return pin, false, true
	}
	pin.Model = catalog.CurrentModelID(pin.Model)
	return pin, true, false
}

func (fp ForceModelPins) Clear(
	ctx context.Context,
	installationID uuid.UUID,
	sessionKey [sessionpin.SessionKeyLen]byte,
) error {
	return fp.setControl(ctx, installationID, sessionKey, ReasonUserUnforced)
}

func (fp ForceModelPins) WeaveSubagents(ctx context.Context, key [sessionpin.SessionKeyLen]byte) (bool, error) {
	if fp.store == nil {
		return false, nil
	}
	stage := timing.PathFrom(ctx).Start(timing.Bookkeeping)
	defer stage.End()
	pin, found, err := fp.store.Get(ctx, key, ForceModelSessionRole)
	return found && pin.Reason == reasonWeaveSubagents && pin.PinnedUntil.After(fp.now()), err
}

func (fp ForceModelPins) EnableWeaveSubagents(ctx context.Context, installationID uuid.UUID, key [sessionpin.SessionKeyLen]byte) error {
	return fp.setControl(ctx, installationID, key, reasonWeaveSubagents)
}

func (fp ForceModelPins) setControl(ctx context.Context, installationID uuid.UUID, sessionKey [sessionpin.SessionKeyLen]byte, reason string) error {
	if fp.store == nil || installationID == uuid.Nil {
		return nil
	}
	stage := timing.PathFrom(ctx).Start(timing.Bookkeeping)
	defer stage.End()
	if err := fp.preserveControlHistory(ctx, sessionKey, ""); err != nil {
		return fmt.Errorf("preserve force-model control history before clear: %w", err)
	}
	cleared := sessionpin.Pin{
		SessionKey:     sessionKey,
		Role:           ForceModelSessionRole,
		InstallationID: installationID,
		Reason:         reason,
		TurnCount:      1,
		PinnedUntil:    PinNeverExpires,
	}
	return fp.store.Upsert(context.WithoutCancel(ctx), cleared)
}

func (fp ForceModelPins) LoadHistory(ctx context.Context, sessionKey [sessionpin.SessionKeyLen]byte, role string) sessionpin.Pin {
	if fp.store == nil {
		return sessionpin.Pin{}
	}
	stage := timing.PathFrom(ctx).Start(timing.Bookkeeping)
	defer stage.End()
	pin, found, err := fp.store.Get(ctx, sessionKey, ForceModelHistoryRole(role))
	if err != nil {
		observability.FromContext(ctx).Error("force-model history lookup failed", "err", err)
		return sessionpin.Pin{}
	}
	if !found || !pin.PinnedUntil.After(fp.now()) {
		return sessionpin.Pin{}
	}
	return pin
}
