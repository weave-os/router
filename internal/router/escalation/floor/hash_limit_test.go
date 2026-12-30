package floor

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/translate"
)

func TestHashJSONWithinLimitMatchesMarshalAndRejectsOversize(t *testing.T) {
	obs := translate.EscalationObservation{
		Messages: []translate.EscalationMessage{
			{Role: translate.EscalationRoleUser, Blocks: []translate.EscalationBlock{{Type: translate.EscalationBlockText, Text: "check <html> & \"quotes\""}}},
		},
	}

	raw, err := json.Marshal(obs)
	require.NoError(t, err)

	got, err := hashJSONWithinLimit(obs, len(raw))
	require.NoError(t, err)
	assert.Equal(t, sha256.Sum256(raw), got)

	_, err = hashJSONWithinLimit(obs, len(raw)-1)
	require.ErrorIs(t, err, errHistoryTooLarge)

	huge := translate.EscalationObservation{
		Messages: []translate.EscalationMessage{
			{Role: translate.EscalationRoleUser, Blocks: []translate.EscalationBlock{{Type: translate.EscalationBlockText, Text: strings.Repeat("a", HistoryMaxBytes+100)}}},
		},
	}
	_, err = hashJSONWithinLimit(huge, HistoryMaxBytes)
	assert.ErrorIs(t, err, errHistoryTooLarge)
}

func TestHashJSONWithinLimitAcceptsExactlyTheHistoryCap(t *testing.T) {
	observationWithText := func(text string) translate.EscalationObservation {
		return translate.EscalationObservation{Messages: []translate.EscalationMessage{
			{Role: translate.EscalationRoleUser, Blocks: []translate.EscalationBlock{{Type: translate.EscalationBlockText, Text: text}}},
		}}
	}
	prefix := "\xff\u2028<&>\n"
	overhead, err := json.Marshal(observationWithText(prefix))
	require.NoError(t, err)
	atCap := prefix + strings.Repeat("a", HistoryMaxBytes-len(overhead))
	raw, err := json.Marshal(observationWithText(atCap))
	require.NoError(t, err)
	require.Len(t, raw, HistoryMaxBytes)

	got, err := hashJSONWithinLimit(observationWithText(atCap), HistoryMaxBytes)
	require.NoError(t, err)
	assert.Equal(t, sha256.Sum256(raw), got)

	_, err = hashJSONWithinLimit(observationWithText(atCap+"a"), HistoryMaxBytes)
	assert.ErrorIs(t, err, errHistoryTooLarge)
}
