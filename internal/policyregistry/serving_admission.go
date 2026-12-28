package policyregistry

import (
	"context"
	"errors"
	"time"

	"weave-os/router/internal/requestcontext"
)

const ConversationDigestLen = 16

func ServingConversationDigest(credentialIdentity, clientSessionID string) ([ConversationDigestLen]byte, bool) {
	var digest [ConversationDigestLen]byte
	if credentialIdentity == "" || clientSessionID == "" {
		return digest, false
	}
	return requestcontext.ConversationKey(credentialIdentity, clientSessionID, requestcontext.LegacyBetaConversationKey, digest), true
}

type AdmissionScope struct {
	InstallationID     string                      `json:"installation_id"`
	CredentialIdentity string                      `json:"credential_identity"`
	ConversationDigest [ConversationDigestLen]byte `json:"conversation_digest"`
	Persistent         bool                        `json:"persistent"`
}

type AdmissionTimings struct {
	StateRead         time.Duration
	SelectionSetRead  time.Duration
	SelectionSetReads int
}

func (t *AdmissionTimings) recordStateRead(elapsed time.Duration) {
	if t == nil {
		return
	}
	t.StateRead += elapsed
}

func (t *AdmissionTimings) recordSelectionSetRead(elapsed time.Duration) {
	if t == nil {
		return
	}
	t.SelectionSetRead += elapsed
	t.SelectionSetReads++
}

type SerializedAdmission struct {
	benchmark  *BenchmarkPin
	Projection AdmissionProjection
	Previous   *SessionReleaseBinding
	Clock      func(context.Context) (time.Time, error)
	Timings    *AdmissionTimings
}

type AdmissionDecision func(context.Context, SerializedAdmission) (SessionReleaseBinding, error)

type ServingAdmissionStore interface {
	Admit(context.Context, string, string, string, AdmissionDecision) (AdmissionScope, SessionReleaseBinding, error)
}

type RequestAttributionStore interface {
	RecordServingRequest(context.Context, string, ServingAssertion) error
}

type ServingAdmission struct {
	Store   ServingStore
	Release *RequestRelease
}

func (a ServingAdmission) Decide(ctx context.Context, admission SerializedAdmission) (SessionReleaseBinding, error) {
	if a.Store == nil || admission.Clock == nil {
		return SessionReleaseBinding{}, errors.New("serving admission registry and database clock are required")
	}
	stateStart := time.Now()
	snapshot, err := a.Store.ReadServingState(ctx, admission.Projection.Target)
	admission.Timings.recordStateRead(time.Since(stateStart))
	if err != nil {
		return SessionReleaseBinding{}, err
	}
	if err := snapshot.State.Validate(a.Store.RootURI(), admission.Projection.Target); err != nil {
		return SessionReleaseBinding{}, err
	}
	activationID := snapshot.State.CurrentActivationID
	if admission.benchmark != nil {
		activationID = admission.benchmark.Activation.ID
	}
	activationIDs := []string{activationID}
	if admission.Previous != nil && admission.Previous.Target == admission.Projection.Target && admission.Previous.ActivationID != activationID {
		activationIDs = append(activationIDs, admission.Previous.ActivationID)
	}
	sets := make(map[string]SelectionSetView, len(activationIDs))
	var held []ObjectRef
	for _, id := range activationIDs {
		activation, exists := snapshot.State.Activations[id]
		if !exists {
			return SessionReleaseBinding{}, errors.New("session activation is unknown to authoritative target state")
		}
		if _, exists := sets[activation.SelectionSet.SHA256]; exists {
			continue
		}
		set, reused := a.Release.heldSelectionSet(activation.SelectionSet)
		if reused {
			held = append(held, activation.SelectionSet)
		} else if set, err = a.readSelectionSet(ctx, admission.Timings, activation.SelectionSet); err != nil {
			return SessionReleaseBinding{}, err
		}
		sets[activation.SelectionSet.SHA256] = set
	}
	admitted, err := a.selectRelease(ctx, admission, snapshot, sets, activationID)
	if len(held) == 0 || (err == nil && a.Release.Prepared(admitted)) {
		return admitted, err
	}
	for _, ref := range held {
		if sets[ref.SHA256], err = a.readSelectionSet(ctx, admission.Timings, ref); err != nil {
			return SessionReleaseBinding{}, err
		}
	}
	return a.selectRelease(ctx, admission, snapshot, sets, activationID)
}

func (a ServingAdmission) readSelectionSet(ctx context.Context, timings *AdmissionTimings, ref ObjectRef) (SelectionSetView, error) {
	started := time.Now()
	set, err := readSelectionSetView(ctx, a.Store, ref)
	timings.recordSelectionSetRead(time.Since(started))
	if err != nil {
		return SelectionSetView{}, err
	}
	a.Release.holdSelectionSet(ref, set)
	return set, nil
}

func (a ServingAdmission) selectRelease(ctx context.Context, admission SerializedAdmission, snapshot ServingStateSnapshot, sets map[string]SelectionSetView, activationID string) (SessionReleaseBinding, error) {
	now, err := admission.Clock(ctx)
	if err != nil {
		return SessionReleaseBinding{}, err
	}
	activation := snapshot.State.Activations[activationID]
	if admission.benchmark != nil && (activation.benchmarkUnavailable(now) || activation.SelectionSet != admission.benchmark.Activation.SelectionSet) {
		return SessionReleaseBinding{}, errors.New("benchmark activation unavailable")
	}
	return selectSessionRelease(admission.Previous, admission.Projection, snapshot, sets, a.Store.RootURI(), now, activation)
}
