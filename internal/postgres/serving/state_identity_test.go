package serving

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/auth"
)

// TestConvertedPersonalKeyKeepsItsConversationStateIdentity: converting a
// personal key to a team key clears its subject. Conversation state written
// while it was personal must stay reachable under the same identity.
func TestConvertedPersonalKeyKeepsItsConversationStateIdentity(t *testing.T) {
	t.Parallel()

	apiKeyID := uuid.NewString()
	subjectID := uuid.New()
	personal := servingStateIdentity(apiKeyID, &auth.CredentialSubject{ID: subjectID.String()}, pgtype.UUID{})
	converted := servingStateIdentity(apiKeyID, nil, pgtype.UUID{Bytes: subjectID, Valid: true})

	assert.Equal(t, subjectID.String(), personal)
	assert.Equal(t, personal, converted, "conversion must not orphan the key's conversation state")
}

func TestTeamKeyStateIdentityIsTheKey(t *testing.T) {
	t.Parallel()

	apiKeyID := uuid.NewString()
	assert.Equal(t, apiKeyID, servingStateIdentity(apiKeyID, nil, pgtype.UUID{}))
}
