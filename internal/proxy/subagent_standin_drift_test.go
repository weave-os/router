package proxy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router/catalog"
)

func TestStandInDriftInstallShell(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "install", "install.sh"))
	require.NoError(t, err)
	match := regexp.MustCompile(`(?m)^CLAUDE_WEAVE_AUTO_OPTION='([^']+)'`).FindSubmatch(script)
	require.Len(t, match, 2, "CLAUDE_WEAVE_AUTO_OPTION not found")
	var option struct {
		BehavesAs *string `json:"behavesAs"`
	}
	require.NoError(t, json.Unmarshal(match[1], &option))
	require.NotNil(t, option.BehavesAs, "CLAUDE_WEAVE_AUTO_OPTION behavesAs missing")
	require.Equal(t, catalog.WeaveAutoSubagentStandInModel, *option.BehavesAs)
}

func TestStandInDriftWindowsInstaller(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "install", "npm", "windows.js"))
	require.NoError(t, err)
	option := regexp.MustCompile(`(?m)^const claudeWeaveAutoOption\s*=\s*\{[^\n]*label\s*:\s*["']Weave Auto["'][^\n]*\};`).Find(script)
	require.NotNil(t, option, "Weave Auto option not found")
	match := regexp.MustCompile(`behavesAs\s*:\s*["']([^"']+)["']`).FindSubmatch(option)
	require.Len(t, match, 2, "Weave Auto behavesAs missing")
	require.Equal(t, catalog.WeaveAutoSubagentStandInModel, string(match[1]))
}
