package architecture_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

var workflowActionSHA = regexp.MustCompile(`@[0-9a-f]{40}$`)
var workflowImageDigest = regexp.MustCompile(`^docker://[^@\s$]+@sha256:[0-9a-f]{64}$`)
var workflowExactVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

func TestWorkflowPins(t *testing.T) {
	root := repositoryRoot(t)
	lock, err := os.ReadFile(filepath.Join(root, ".github", "action-pins.json"))
	require.NoError(t, err)
	var pins map[string]string
	require.NoError(t, json.Unmarshal(lock, &pins))
	require.NotEmpty(t, pins)

	var problems []string
	for _, dir := range []string{"workflows", "actions"} {
		files, err := workflowPinFiles(filepath.Join(root, ".github", dir), dir == "actions")
		require.NoError(t, err)
		for _, name := range files {
			data, err := os.ReadFile(name)
			require.NoError(t, err)
			rel, err := filepath.Rel(root, name)
			require.NoError(t, err)
			for _, issue := range workflowPinErrors(data, pins) {
				problems = append(problems, rel+":"+issue)
			}
		}
	}
	require.Empty(t, problems, "workflow/action pins are not reproducible")
}

func workflowPinFiles(root string, localActions bool) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		base := entry.Name()
		if localActions && base != "action.yaml" && base != "action.yml" {
			return nil
		}
		if strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml") {
			files = append(files, name)
		}
		return nil
	})
	if localActions && errors.Is(err, fs.ErrNotExist) && len(files) == 0 {
		return nil, nil
	}
	return files, err
}

func workflowPinErrors(data []byte, pins map[string]string) []string {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil {
		return []string{err.Error()}
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return []string{"expected exactly one workflow YAML document"}
	}
	var parsed map[string]any
	if err := doc.Decode(&parsed); err != nil {
		return []string{err.Error()}
	}
	var issues []string
	walkWorkflowPins(&doc, pins, &issues)
	return issues
}

func walkWorkflowPins(node *yaml.Node, pins map[string]string, issues *[]string) {
	if node.Kind == yaml.MappingNode {
		for i := 0; i < len(node.Content); i += 2 {
			k, v := node.Content[i], node.Content[i+1]
			switch workflowPinnedValue(k).Value {
			case "uses":
				if err := checkWorkflowActionPin(v, pins); err != nil {
					*issues = append(*issues, fmt.Sprintf("%d: %s", k.Line, err))
				}
			case "with":
				checkWorkflowToolPins(v, issues)
			}
		}
	}
	// Anchor definitions appear in Content. Scan them once rather than
	// recursively expanding aliases through the entire document.
	for _, child := range node.Content {
		walkWorkflowPins(child, pins, issues)
	}
}

func workflowPinnedValue(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		return node.Alias
	}
	return node
}

func checkWorkflowActionPin(raw *yaml.Node, pins map[string]string) error {
	node := workflowPinnedValue(raw)
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return errors.New("expected a literal action reference in uses")
	}
	ref := node.Value
	switch {
	case strings.HasPrefix(ref, "./"):
		clean := path.Clean(ref)
		if clean == ".." || strings.HasPrefix(clean, "../") || strings.ContainsAny(ref, "\\$") {
			return errors.New("local action path must stay inside the checkout")
		}
		return nil
	case strings.HasPrefix(ref, "docker://"):
		if !workflowImageDigest.MatchString(ref) {
			return errors.New("pin Docker actions by SHA-256 digest")
		}
		return nil
	}
	if !workflowActionSHA.MatchString(ref) {
		return errors.New("pin remote actions to a full commit SHA")
	}
	comment := raw.LineComment
	if comment == "" {
		comment = node.LineComment
	}
	annotation := strings.Fields(strings.TrimPrefix(comment, "#"))
	want, ok := pins[ref]
	if !ok || len(annotation) == 0 || annotation[0] != want || !workflowExactVersion.MatchString(want) {
		return errors.New("use the verified commit and exact release comment recorded in .github/action-pins.json")
	}
	return nil
}

func checkWorkflowToolPins(raw *yaml.Node, issues *[]string) {
	node := workflowPinnedValue(raw)
	if node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i < len(node.Content); i += 2 {
		k, v := workflowPinnedValue(node.Content[i]), workflowPinnedValue(node.Content[i+1])
		if (k.Value == "version" || strings.HasSuffix(k.Value, "-version")) && !workflowExactVersion.MatchString(v.Value) {
			*issues = append(*issues, fmt.Sprintf("%d: use an exact patch version in %s", k.Line, k.Value))
		}
	}
}

func TestWorkflowPinPolicyFixtures(t *testing.T) {
	ref := "example/setup@" + strings.Repeat("a", 40)
	pins := map[string]string{ref: "v1.2.3"}
	for _, tc := range []struct{ name, yaml, want string }{
		{"pinned action", "steps:\n- uses: " + ref + " # v1.2.3\n  with: {node-version: '24.12.0'}", ""},
		{"quoted key and anchored pin", "steps:\n- 'uses' : &setup " + ref + " # v1.2.3\n- uses: *setup", ""},
		{"local action", "steps: [{uses: ./.github/actions/demo}]", ""},
		{"pinned Docker action", "steps: [{uses: 'docker://registry.example/image@sha256:" + strings.Repeat("a", 64) + "'}]", ""},
		{"version label mismatch", "steps:\n- uses: " + ref + " # v1.2.4", "verified commit"},
		{"missing Docker digest", "steps:\n- uses: docker://registry.example/image:1.2.3", "SHA-256 digest"},
		{"moving tool version", "steps:\n- uses: " + ref + " # v1.2.3\n  with: {python-version: '3.12'}", "exact patch version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issues := workflowPinErrors([]byte(tc.yaml), pins)
			if tc.want == "" {
				require.Empty(t, issues)
				return
			}
			require.Contains(t, strings.Join(issues, "\n"), tc.want)
		})
	}
}
