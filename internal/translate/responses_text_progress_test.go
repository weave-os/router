package translate

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"weave-os/router/internal/jsonpath"
)

func TestResponsesTextProgress_ReconcilesEmittedPrefix(t *testing.T) {
	first := responsesTextPosition{item: 1}
	second := responsesTextPosition{item: 1, part: 1}
	for _, tt := range []struct {
		name     string
		snapshot string
		later    bool
		want     string
		wantErr  error
	}{
		{name: "UTF-8 suffix", snapshot: `"café 🌿 complete."`, want: "café 🌿 complete."},
		{name: "already emitted", snapshot: `"café "`, want: "café "},
		{name: "shorter snapshot", snapshot: `"caf"`, want: "café ", wantErr: errResponsesTextConflict},
		{name: "different prefix", snapshot: `"cafe 🌿 complete."`, want: "café ", wantErr: errResponsesTextConflict},
		{name: "missing text", snapshot: `null`, want: "café ", wantErr: errResponsesTextConflict},
		{name: "non-string text", snapshot: `12`, want: "café ", wantErr: errResponsesTextConflict},
		{name: "suffix arrives after later part", snapshot: `"café 🌿 complete."`, later: true, want: "café later", wantErr: errResponsesTextOrder},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var progress responsesTextProgress
			var emitted strings.Builder
			write := func(_ responsesTextPosition, text string) error {
				emitted.WriteString(text)
				return nil
			}
			require.NoError(t, progress.emit(first, "caf", write))
			require.NoError(t, progress.emit(first, "é ", write))
			if tt.later {
				require.NoError(t, progress.emit(second, "later", write))
			}
			snapshot := jsonpath.Parse(tt.snapshot)
			require.ErrorIs(t, progress.reconcile(first, snapshot, write), tt.wantErr)
			require.Equal(t, tt.want, emitted.String())
			if tt.wantErr == nil {
				require.NoError(t, progress.reconcile(first, snapshot, write))
				require.Equal(t, tt.want, emitted.String())
			}
		})
	}
}

func TestResponsesTextProgress_RejectsMissingEmittedPart(t *testing.T) {
	for _, tt := range []struct {
		name string
		item string
	}{
		{name: "removed", item: `{"content":[]}`},
		{name: "retyped", item: `{"content":[{"type":"refusal","refusal":"unavailable"}]}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var progress responsesTextProgress
			var emitted strings.Builder
			write := func(_ responsesTextPosition, text string) error {
				emitted.WriteString(text)
				return nil
			}
			require.NoError(t, progress.emit(responsesTextPosition{}, "original", write))
			require.ErrorIs(t, progress.reconcileItem(0, jsonpath.Parse(tt.item), write), errResponsesTextConflict)
			require.Equal(t, "original", emitted.String())
		})
	}
}
