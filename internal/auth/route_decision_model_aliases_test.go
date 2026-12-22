package auth_test

import (
	"fmt"
	"strings"
	"testing"

	"weave-os/router/internal/auth"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resolveCatalogName(name string) (string, bool) {
	folded := strings.NewReplacer(".", "-", ":high", "").Replace(strings.ToLower(name))
	switch folded {
	case "claude-opus-5-5", "gpt-6-luna":
		return folded, true
	}
	return "", false
}

func TestNormalizeRouteDecisionModelAliases(t *testing.T) {
	deployed := map[string]struct{}{"claude-opus-5-5": {}, "gpt-6-luna": {}}

	t.Run("trims and keeps identity entries", func(t *testing.T) {
		got, err := auth.NormalizeRouteDecisionModelAliases(map[string]string{" gpt-6-luna ": " openai-gpt-6-luna ", "claude-opus-5-5": "Claude.Opus.5.5:high"}, deployed, resolveCatalogName)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"gpt-6-luna": "openai-gpt-6-luna", "claude-opus-5-5": "Claude.Opus.5.5:high"}, got)
	})

	t.Run("empty map clears", func(t *testing.T) {
		for _, in := range []map[string]string{nil, {}} {
			got, err := auth.NormalizeRouteDecisionModelAliases(in, deployed, resolveCatalogName)
			require.NoError(t, err)
			assert.Nil(t, got)
		}
	})

	oversized := make(map[string]string, 300)
	for i := range 300 {
		oversized[fmt.Sprintf("model-%d", i)] = fmt.Sprintf("gw-%d", i)
	}
	for name, tc := range map[string]struct {
		in      map[string]string
		allowed map[string]struct{}
		want    error
	}{
		"unknown model":                        {map[string]string{"gpt-6-lunar": "gw"}, deployed, auth.ErrUnknownModel},
		"empty alias":                          {map[string]string{"gpt-6-luna": "  "}, deployed, auth.ErrInvalidModelAlias},
		"empty model":                          {map[string]string{" ": "gw"}, deployed, auth.ErrInvalidModelAlias},
		"routing model":                        {map[string]string{"gpt-6-luna": "weave-auto-efficient"}, deployed, auth.ErrInvalidModelAlias},
		"duplicate alias":                      {map[string]string{"gpt-6-luna": "gw", "claude-opus-5-5": "gw"}, deployed, auth.ErrInvalidModelAlias},
		"alias too long":                       {map[string]string{"gpt-6-luna": strings.Repeat("a", 256)}, deployed, auth.ErrInvalidModelAlias},
		"too many entries":                     {oversized, nil, auth.ErrInvalidModelAlias},
		"routing model key":                    {map[string]string{"weave-auto": "gw"}, nil, auth.ErrInvalidModelAlias},
		"comma in alias":                       {map[string]string{"gpt-6-luna": "gw,luna"}, deployed, auth.ErrInvalidModelAlias},
		"alias names another catalog model":    {map[string]string{"gpt-6-luna": "claude-opus-5-5"}, deployed, auth.ErrInvalidModelAlias},
		"alias folds to another catalog model": {map[string]string{"gpt-6-luna": "Claude.Opus.5.5:high"}, deployed, auth.ErrInvalidModelAlias},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := auth.NormalizeRouteDecisionModelAliases(tc.in, tc.allowed, resolveCatalogName)
			require.ErrorIs(t, err, tc.want)
		})
	}
}
