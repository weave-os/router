package policyregistry

import (
	"context"
	"errors"
	"time"
)

type BenchmarkPin struct {
	Activation   Activation
	SelectionSet *SelectionSetV4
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
	if !ok || activation.benchmarkUnavailable(now) {
		return nil, errors.New("benchmark activation unavailable")
	}
	set, err := readServing[*SelectionSetV4](ctx, store, ServingSelectionSet, activation.SelectionSet)
	if err != nil {
		return nil, err
	}
	if set.Target != TargetInternal {
		return nil, errors.New("invalid benchmark fleet")
	}
	return &BenchmarkPin{Activation: activation, SelectionSet: set}, nil
}

func (activation Activation) benchmarkUnavailable(now time.Time) bool {
	return activation.WithdrawnAt != nil || now.Before(activation.ActivatedAt) ||
		(activation.SupersededAt != nil && !now.Before(activation.SupersededAt.Add(24*time.Hour)))
}

func (pin *BenchmarkPin) Admission(decide AdmissionDecision) AdmissionDecision {
	return func(ctx context.Context, admission SerializedAdmission) (SessionReleaseBinding, error) {
		if admission.Projection.Target != TargetInternal {
			return SessionReleaseBinding{}, errors.New("benchmark requires internal admission")
		}
		admission.benchmark = pin
		return decide(ctx, admission)
	}
}
