package translate_test

import (
	"testing"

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
