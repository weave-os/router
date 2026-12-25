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
