package architecture_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// Leave port/range validation to Docker Compose. This check concerns the host
// address, which is absent in short syntax unless there are at least two colons.
var shortPortHost = regexp.MustCompile(`^(\[[^\]]+\]|[^:]+):[0-9-]*:[0-9-]+(?:/[a-z]+)?$`)
var shortPortWithoutHost = regexp.MustCompile(`^(?:[0-9-]*:)?[0-9-]+(?:/[a-z]+)?$`)
var pinnedPostgresImage = regexp.MustCompile(`^postgres:15\.[0-9]+-alpine@sha256:[a-f0-9]{64}$`)

type composeFile struct {
	Include  yaml.Node
	Services map[string]struct {
		Image       string
		NetworkMode string `yaml:"network_mode"`
		Extends     yaml.Node
		Ports       yaml.Node
	}
}

func TestDevComposePublishesPortsOnLoopbackOnly(t *testing.T) {
	// Check the checked-in base stack, not developer-local override files.
	content, err := os.ReadFile(filepath.Join(repositoryRoot(t), "docker-compose.yml"))
	require.NoError(t, err)
	require.NoError(t, checkDevComposeLoopback(content))
}

func TestSelfHostedComposePinsBundledPostgresRelease(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(repositoryRoot(t), "deploy", "selfhosted", "docker-compose.yml"))
	require.NoError(t, err)
	var compose composeFile
	require.NoError(t, decodeSingleCompose(content, &compose))
	require.Contains(t, compose.Services, "postgres", "expected a bundled Postgres service")
	assert.Empty(t, unpinnedPostgresServices(compose), "pin each bundled Postgres image to a Postgres 15 Alpine patch tag and multi-platform SHA-256 digest")
}

func unpinnedPostgresServices(compose composeFile) []string {
	var unpinned []string
	for name, service := range compose.Services {
		image := normalizeDockerHubImage(service.Image)
		repository, _, _ := strings.Cut(image, "@")
		repository, _, _ = strings.Cut(repository, ":")
		if (name == "postgres" || repository == "postgres") && !pinnedPostgresImage.MatchString(image) {
			unpinned = append(unpinned, name)
		}
	}
	slices.Sort(unpinned)
	return unpinned
}

func normalizeDockerHubImage(image string) string {
	registry, path, _ := strings.Cut(image, "/")
	switch strings.ToLower(registry) {
	case "docker.io", "index.docker.io", "registry-1.docker.io":
		image = path
	}
	return strings.TrimPrefix(image, "library/")
}

func TestSelfHostedComposeChecksEveryPostgresImage(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	fixture := `services:
  postgres:
    image: postgres:15.20-alpine%s
  analytics-db:
    image: %spostgres:15.20-alpine%s
  redis:
    image: redis:alpine
  custom:
    image: example.invalid/team/postgres:15-alpine
`
	for _, prefix := range []string{"", "library/", "docker.io/library/", "index.docker.io/library/", "registry-1.docker.io/library/"} {
		t.Run(prefix+"postgres", func(t *testing.T) {
			var pinned, unpinned composeFile
			require.NoError(t, yaml.Unmarshal(fmt.Appendf(nil, fixture, digest, prefix, digest), &pinned))
			assert.Empty(t, unpinnedPostgresServices(pinned))

			require.NoError(t, yaml.Unmarshal(fmt.Appendf(nil, fixture, digest, prefix, ""), &unpinned))
			assert.Equal(t, []string{"analytics-db"}, unpinnedPostgresServices(unpinned))
		})
	}
}

func TestDevComposeLoopbackPortSyntax(t *testing.T) {
	for _, tt := range []struct {
		name  string
		ports string
	}{
		{"short IPv4", `["127.0.0.1:5433:5432"] # developer DB`},
		{"short IPv6", `["[::1]:8085:8085/udp"]`},
		{"long form", `
      - target: 5432
        published: "5433"
        host_ip: 127.0.0.1`},
		{"multiline flow", `[
      "127.0.0.1::8085",
      "[::1]:5433:5432"
    ]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, checkDevComposeLoopback([]byte("services:\n  demo:\n    ports: "+tt.ports+"\n")))
		})
	}

	t.Run("anchored loopback ports", func(t *testing.T) {
		require.NoError(t, checkDevComposeLoopback([]byte(`
x-local-ports: &local ["127.0.0.1:5433:5432"]
services:
  db:
    ports: *local
`)))
	})
}

func TestDevComposeRejectsNonLoopbackPort(t *testing.T) {
	require.ErrorContains(t, checkDevComposeLoopback([]byte(`
services:
  demo:
    ports: ["5433:5432"]
`)), "demo: port 1 must bind")
}

func TestDevComposeReportsUnsupportedShortPortSyntax(t *testing.T) {
	require.ErrorContains(t, checkDevComposeLoopback([]byte(`
services:
  demo:
    ports: ["127.0.0.1:input:8080"]
`)), "demo: port 1: unsupported Compose short port syntax")
}

func TestComposeChecksRequireSingleYAMLDocument(t *testing.T) {
	const doc = "---\nservices: {}\n"
	var compose composeFile
	require.NoError(t, decodeSingleCompose([]byte(doc), &compose))
	require.ErrorContains(t, decodeSingleCompose([]byte(doc+"---\nx-note: extra document\n"), &compose), "expected exactly one YAML document")
	require.ErrorContains(t, decodeSingleCompose([]byte(doc+"---\n"), &compose), "expected exactly one YAML document")
}

func decodeSingleCompose(content []byte, compose *composeFile) error {
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	if err := decoder.Decode(compose); err != nil {
		return err
	}
	var extra yaml.Node
	switch err := decoder.Decode(&extra); {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return fmt.Errorf("invalid trailing Compose YAML: %w", err)
	default:
		return fmt.Errorf("expected exactly one YAML document in the tracked Compose file")
	}
}

func checkDevComposeLoopback(content []byte) error {
	var compose composeFile
	if err := decodeSingleCompose(content, &compose); err != nil {
		return err
	}
	if compose.Include.Kind != 0 {
		return fmt.Errorf("dev Compose loopback check does not load included files")
	}
	var names []string
	for name := range compose.Services {
		names = append(names, name)
	}
	slices.Sort(names)
	count := 0
	for _, name := range names {
		service := compose.Services[name]
		if service.Extends.Kind != 0 {
			return fmt.Errorf("%s: dev Compose loopback check does not load extended services", name)
		}
		if service.NetworkMode == "host" || strings.Contains(service.NetworkMode, "$") {
			return fmt.Errorf("%s: dev Compose services must not use host networking", name)
		}
		ports := service.Ports
		if ports.Kind == 0 {
			continue
		}
		n, err := checkLoopbackPorts(&ports)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		count += n
	}
	if count == 0 {
		return fmt.Errorf("dev Compose expected at least one published port")
	}
	return nil
}

func checkLoopbackPorts(ports *yaml.Node) (int, error) {
	if ports.Kind == yaml.AliasNode {
		ports = ports.Alias
	}
	if ports.Kind != yaml.SequenceNode || ports.Tag != "!!seq" {
		return 0, fmt.Errorf("expected an ordinary Compose ports sequence")
	}
	for i, port := range ports.Content {
		if port.Kind == yaml.AliasNode {
			port = port.Alias
		}
		host, err := publishedPortHost(port)
		if err != nil {
			return 0, fmt.Errorf("port %d: %w", i+1, err)
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || ip.Zone() != "" || !ip.IsLoopback() {
			return 0, fmt.Errorf("port %d must bind to an explicit loopback address", i+1)
		}
	}
	return len(ports.Content), nil
}

func publishedPortHost(port *yaml.Node) (string, error) {
	switch {
	case port.Kind == yaml.ScalarNode && port.Tag == "!!str":
		match := shortPortHost.FindStringSubmatch(port.Value)
		if match == nil {
			if shortPortWithoutHost.MatchString(port.Value) {
				return "", nil
			}
			return "", fmt.Errorf("unsupported Compose short port syntax")
		}
		host := match[1]
		if host[0] == '[' {
			host = host[1 : len(host)-1]
		}
		return host, nil
	case port.Kind == yaml.MappingNode && port.Tag == "!!map":
		var binding struct {
			HostIP string `yaml:"host_ip"`
		}
		if err := port.Decode(&binding); err != nil {
			return "", err
		}
		return binding.HostIP, nil
	default:
		return "", fmt.Errorf("expected a Compose port string or mapping")
	}
}
