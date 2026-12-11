package translate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractRouterHelpCommand_BareFormsInBothSigils(t *testing.T) {
	for _, directive := range []string{"/router-help", "$router-help"} {
		t.Run(directive, func(t *testing.T) {
			env := codexEnvelope(t, codexUserItem(directive))
			require.True(t, env.ExtractRouterHelpCommand(), "expected %q to be recognized", directive)
		})
	}
}

func TestExtractRouterHelpCommand_CodexSkillBlobFollowsDirective(t *testing.T) {
	env := codexEnvelope(t,
		codexUserItem("$router-help"),
		codexUserItem("<skill>\nname: router-help\nShow Weave Router help.\n</skill>"),
	)
	require.True(t, env.ExtractRouterHelpCommand())
}

func TestExtractRouterHelpCommand_TextAfterTheDirectiveIsNotAnswered(t *testing.T) {
	for _, text := range []string{
		"$router-help please",
		"$router-help\nthen refactor main.go",
		"please run /router-help",
	} {
		t.Run(text, func(t *testing.T) {
			env := codexEnvelope(t, codexUserItem(text))
			assert.False(t, env.ExtractRouterHelpCommand(), "%q must reach the model", text)
		})
	}
}

func TestExtractRouterHelpCommand_DoesNotClaimOtherDirectives(t *testing.T) {
	for _, other := range []string{"$router-session", "$list-models", "/router-status"} {
		env := codexEnvelope(t, codexUserItem(other))
		assert.False(t, env.ExtractRouterHelpCommand(), "should not match %q", other)
	}
}
