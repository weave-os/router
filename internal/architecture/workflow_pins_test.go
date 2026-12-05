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

	workflows, err := workflowPinFiles(filepath.Join(root, ".github", "workflows"), false)
	require.NoError(t, err)
	actions, err := workflowPinFiles(filepath.Join(root, ".github", "actions"), true)
	require.NoError(t, err)

	// A local reference is accepted only if the same check scans its target.
	// Local actions address a directory; reusable workflows address a file.
	localRefs := make(map[string]bool, len(workflows)+len(actions))
	for _, name := range workflows {
		rel, err := filepath.Rel(root, name)
		require.NoError(t, err)
		localRefs[filepath.ToSlash(rel)] = true
	}
	for _, name := range actions {
		rel, err := filepath.Rel(root, filepath.Dir(name))
		require.NoError(t, err)
		localRefs[filepath.ToSlash(rel)] = true
	}

	var problems []string
	for _, name := range append(workflows, actions...) {
		data, err := os.ReadFile(name)
		require.NoError(t, err)
		rel, err := filepath.Rel(root, name)
		require.NoError(t, err)
		for _, issue := range workflowPinErrors(data, pins, localRefs) {
			problems = append(problems, rel+":"+issue)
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
			if !entry.Type().IsRegular() {
				return fmt.Errorf("%s: expected a checked-in regular YAML file", name)
			}
			files = append(files, name)
		}
		return nil
	})
	if localActions && errors.Is(err, fs.ErrNotExist) && len(files) == 0 {
		return nil, nil
	}
	return files, err
}

func workflowPinErrors(data []byte, pins map[string]string, localRefs map[string]bool) []string {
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
	walkWorkflowPins(&doc, pins, localRefs, &issues)
	return issues
}

func walkWorkflowPins(node *yaml.Node, pins map[string]string, localRefs map[string]bool, issues *[]string) {
	if node.Kind == yaml.MappingNode {
		for i := 0; i < len(node.Content); i += 2 {
			k, v := node.Content[i], node.Content[i+1]
			switch workflowPinnedValue(k).Value {
			case "uses":
				if err := checkWorkflowActionPin(v, pins, localRefs); err != nil {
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
		walkWorkflowPins(child, pins, localRefs, issues)
	}
}

func workflowPinnedValue(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		return node.Alias
	}
	return node
}

func checkWorkflowActionPin(raw *yaml.Node, pins map[string]string, localRefs map[string]bool) error {
	node := workflowPinnedValue(raw)
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return errors.New("expected a literal action reference in uses")
	}
	ref := node.Value
	switch {
	case strings.HasPrefix(ref, "./"):
		clean := path.Clean(ref)
		if clean != strings.TrimSuffix(strings.TrimPrefix(ref, "./"), "/") || !localRefs[clean] {
			return errors.New("local reference must name a scanned .github/actions action or .github/workflows workflow")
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
	localRefs := map[string]bool{".github/actions/demo": true, ".github/workflows/demo.yml": true}
	for _, tc := range []struct{ name, yaml, want string }{
		{"pinned action", "steps:\n- uses: " + ref + " # v1.2.3\n  with: {node-version: '24.12.0'}", ""},
		{"quoted key and anchored pin", "steps:\n- 'uses' : &setup " + ref + " # v1.2.3\n- uses: *setup", ""},
		{"local action", "steps: [{uses: ./.github/actions/demo}]", ""},
		{"local reusable workflow", "jobs: {demo: {uses: ./.github/workflows/demo.yml}}", ""},
		{"unknown local action", "steps: [{uses: ./.github/actions/missing}]", "must name a scanned"},
		{"local action outside policy directories", "steps: [{uses: ./tools/demo}]", "must name a scanned"},
		{"pinned Docker action", "steps: [{uses: 'docker://registry.example/image@sha256:" + strings.Repeat("a", 64) + "'}]", ""},
		{"version label mismatch", "steps:\n- uses: " + ref + " # v1.2.4", "verified commit"},
		{"missing Docker digest", "steps:\n- uses: docker://registry.example/image:1.2.3", "SHA-256 digest"},
		{"moving tool version", "steps:\n- uses: " + ref + " # v1.2.3\n  with: {python-version: '3.12'}", "exact patch version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issues := workflowPinErrors([]byte(tc.yaml), pins, localRefs)
			if tc.want == "" {
				require.Empty(t, issues)
				return
			}
			require.Contains(t, strings.Join(issues, "\n"), tc.want)
		})
	}
}
