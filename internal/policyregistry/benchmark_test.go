package policyregistry

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBenchmarkAdmissionKeepsProfileAcrossPromotion(t *testing.T) {
	pin := BenchmarkPin{Activation: Activation{ID: "first", SelectionSet: ObjectRef{SHA256: "original"}}, Set: &SelectionSetV4{
		Code:     CandidateCodeV4{Candidate: ObjectRef{SHA256: "pinned-code"}},
		Profiles: map[string]PolicyObject{"assigned": {}},
	}}
	live := SessionReleaseBinding{Target: TargetInternal, ActivationID: "second", ProfileKey: "assigned", BindingGeneration: 4}
	decide := pin.Admission(func(context.Context, SerializedAdmission) (SessionReleaseBinding, error) { return live, nil })
	got, err := decide(t.Context(), SerializedAdmission{})
	require.NoError(t, err)
	require.Equal(t, "first", got.ActivationID)
	require.Equal(t, "pinned-code", got.Selection.Release.SHA256)
	require.Equal(t, &pin.Activation.SelectionSet, got.Selection.Profile)
	require.Equal(t, live.BindingGeneration, got.BindingGeneration)
	live.ProfileKey = "missing"
	_, err = decide(t.Context(), SerializedAdmission{})
	require.ErrorIs(t, err, ErrAssignedProfileUnserved)
	live.Target = TargetStable
	_, err = decide(t.Context(), SerializedAdmission{})
	require.Error(t, err)
	denied := errors.New("denied")
	_, err = pin.Admission(func(context.Context, SerializedAdmission) (SessionReleaseBinding, error) {
		return SessionReleaseBinding{}, denied
	})(t.Context(), SerializedAdmission{})
	require.ErrorIs(t, err, denied)
}
