package policyregistry

import (
	"context"
	"errors"
	"time"
)

type BenchmarkPin struct {
	Activation Activation
	Set        *SelectionSetV4
}

func ReadBenchmarkPin(ctx context.Context, store ServingStore, id string, now time.Time) (*BenchmarkPin, error) {
	snapshot, err := store.ReadServingState(ctx, TargetInternal)
	if err != nil {
		return nil, err
	}
	if err := snapshot.State.Validate(store.RootURI(), TargetInternal); err != nil {
		return nil, err
	}
	if id == "current" {
		id = snapshot.State.CurrentActivationID
	}
	activation, ok := snapshot.State.Activations[id]
	if !ok || activation.WithdrawnAt != nil || now.Before(activation.ActivatedAt) ||
		(activation.SupersededAt != nil && !now.Before(activation.SupersededAt.Add(24*time.Hour))) {
		return nil, errors.New("benchmark activation unavailable")
	}
	set, err := readServing[*SelectionSetV4](ctx, store, ServingSelectionSet, activation.SelectionSet)
	if err != nil {
		return nil, err
	}
	if set.Target != TargetInternal {
		return nil, errors.New("invalid benchmark fleet")
	}
	return &BenchmarkPin{Activation: activation, Set: set}, nil
}

func (pin *BenchmarkPin) Admission(decide AdmissionDecision) AdmissionDecision {
	return func(ctx context.Context, admission SerializedAdmission) (SessionReleaseBinding, error) {
		binding, err := decide(ctx, admission)
		if err != nil {
			return SessionReleaseBinding{}, err
		}
		if binding.Target != TargetInternal {
			return SessionReleaseBinding{}, errors.New("benchmark requires internal admission")
		}
		selection, ok := pin.Set.View(pin.Activation.SelectionSet).selection(binding.ProfileKey)
		if !ok {
			return SessionReleaseBinding{}, ErrAssignedProfileUnserved
		}
		binding.ActivationID = pin.Activation.ID
		binding.Selection = selection
		return binding, nil
	}
}
