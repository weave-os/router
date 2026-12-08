package proxy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	installShWeaveAutoOptionPattern = regexp.MustCompile(`(?m)^CLAUDE_WEAVE_AUTO_OPTION='([^']*)'`)
	jsBehavesAsPattern              = regexp.MustCompile(`"?behavesAs"?\s*:\s*["']([^"']*)["']`)
)

func installShBehavesAs(t *testing.T, script string) []string {
	t.Helper()
	var out []string
	for _, m := range installShWeaveAutoOptionPattern.FindAllStringSubmatch(script, -1) {
		var option struct {
			BehavesAs *string `json:"behavesAs"`
		}
		require.NoError(t, json.Unmarshal([]byte(m[1]), &option), "CLAUDE_WEAVE_AUTO_OPTION must be valid JSON")
		require.NotNil(t, option.BehavesAs, "CLAUDE_WEAVE_AUTO_OPTION must set behavesAs")
		out = append(out, *option.BehavesAs)
	}
	return out
}

func jsBehavesAs(source string) []string {
	var out []string
	for _, m := range jsBehavesAsPattern.FindAllStringSubmatch(source, -1) {
		out = append(out, m[1])
	}
	return out
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(rel)))
	require.NoError(t, err, "read %s", rel)
	return string(data)
}

// The router reroutes subagent turns that request the installer's behavesAs
// model, so every installer copy of that value must match the router's.
func TestWeaveAutoBehavesAsModelMatchesInstallerCopies(t *testing.T) {
	want := weaveAutoBehavesAsModel()

	shCopies := installShBehavesAs(t, readRepoFile(t, "install/install.sh"))
	require.NotEmpty(t, shCopies, "install/install.sh must define CLAUDE_WEAVE_AUTO_OPTION with a behavesAs model")
	for _, got := range shCopies {
		require.Equal(t, want, got, "install/install.sh CLAUDE_WEAVE_AUTO_OPTION behavesAs drifted from weaveAutoBehavesAsModel()")
	}

	for _, got := range jsBehavesAs(readRepoFile(t, "install/npm/windows.js")) {
		require.Equal(t, want, got, "install/npm/windows.js behavesAs drifted from weaveAutoBehavesAsModel()")
	}
}

func TestBehavesAsDriftExtractorsSeeEditedValues(t *testing.T) {
	sh := strings.Join([]string{
		`#!/usr/bin/env bash`,
		`CLAUDE_WEAVE_AUTO_OPTION='{"model":"weave-auto[1m]","behavesAs":"claude-sonnet-x"}'`,
	}, "\n")
	require.Equal(t, []string{"claude-sonnet-x"}, installShBehavesAs(t, sh))
	require.Empty(t, installShBehavesAs(t, `CLAUDE_OTHER_OPTION='{"behavesAs":"x"}'`))

	js := `const claudeWeaveAutoOption = { model: "weave-auto[1m]", behavesAs: "claude-sonnet-x" };
const other = {"behavesAs":"claude-haiku-y"};`
	require.Equal(t, []string{"claude-sonnet-x", "claude-haiku-y"}, jsBehavesAs(js))
}
