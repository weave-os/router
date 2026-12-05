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

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// Leave port/range validation to Docker Compose. This check concerns the host
// address, which is absent in short syntax unless there are at least two colons.
var shortPortHost = regexp.MustCompile(`^(\[[^\]]+\]|[^:]+):[0-9-]*:[0-9-]+(?:/[a-z]+)?$`)
var shortPortWithoutHost = regexp.MustCompile(`^(?:[0-9-]*:)?[0-9-]+(?:/[a-z]+)?$`)
var pinnedLiteralImage = regexp.MustCompile(`^[^@\s$]+@sha256:[a-f0-9]{64}$`)

// Verified against the Docker Official Image's multi-platform image index.
const bundledPostgresTag = "15.20-alpine"
const bundledPostgresDigest = "sha256:71280c83ff4f237f613c69f706729310e1ab65f70f6c06824bc53ba6b7480875"
const bundledPostgresRef = "postgres:" + bundledPostgresTag + "@" + bundledPostgresDigest

type composeFile struct {
	Include  yaml.Node
	Services map[string]struct {
		Image       string
		Build       yaml.Node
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
	require.NoError(t, checkSelfHostedComposePins(content))
}

func checkSelfHostedComposePins(content []byte) error {
	var compose composeFile
	if err := decodeSingleCompose(content, &compose); err != nil {
		return err
	}
	if compose.Include.Kind != 0 {
		return errors.New("self-hosted Compose must declare all services without include")
	}
	if _, ok := compose.Services["postgres"]; !ok {
		return errors.New("expected a bundled Postgres service")
	}

	var names []string
	for name := range compose.Services {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		service := compose.Services[name]
		if service.Extends.Kind != 0 || service.Build.Kind != 0 {
			return fmt.Errorf("%s: self-hosted Compose must use a declared image without extends or build", name)
		}
		if err := checkSelfHostedImage(name, service.Image); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// These required substitutions are the release interface documented in the
// template. This static check does not try to validate their runtime values.
var selfHostedReleaseImageVars = map[string]string{
	"classifier":      "CLASSIFIER_IMAGE",
	"migrate":         "MIGRATE_IMAGE",
	"policy":          "POLICY_IMAGE",
	"pubsub-emulator": "PUBSUB_EMULATOR_IMAGE",
	"router":          "ROUTER_IMAGE",
}

func checkSelfHostedImage(name, image string) error {
	imageName := image[strings.LastIndexByte(image, '/')+1:]
	reference, _, _ := strings.Cut(imageName, "@")
	repository, _, _ := strings.Cut(reference, ":")
	if name == "postgres" || repository == "postgres" || repository == "postgresql" {
		if imageName != bundledPostgresRef || !pinnedLiteralImage.MatchString(image) {
			return fmt.Errorf("use the verified Postgres tag and digest pair %s", bundledPostgresRef)
		}
		return nil
	}
	if key := selfHostedReleaseImageVars[name]; key != "" && image == "${"+key+":?set "+key+"}" {
		return nil
	}
	if !pinnedLiteralImage.MatchString(image) {
		return errors.New("expected a literal image pinned by SHA-256 digest or the service's designated release variable")
	}
	return nil
}

func TestSelfHostedComposeImagePolicy(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	for _, tt := range []struct {
		name, service, image, wantError string
	}{
		{"bundled", "postgres", bundledPostgresRef, ""},
		{"Docker Hub alias", "postgres", "index.docker.io/library/" + bundledPostgresRef, ""},
		{"explicit Docker Hub TLS port", "postgres", "registry-1.docker.io:443/library/" + bundledPostgresRef, ""},
		{"secondary official mirror", "analytics-db", "mirror.gcr.io/library/" + bundledPostgresRef, ""},
		{"private mirror with port", "analytics-db", "registry.example:5000/team/" + bundledPostgresRef, ""},
		{"tag does not match approved pair", "postgres", "postgres:15-alpine@" + bundledPostgresDigest, "verified Postgres tag and digest pair"},
		{"digest does not match approved pair", "postgres", "postgres:" + bundledPostgresTag + digest, "verified Postgres tag and digest pair"},
		{"mirror digest does not match approved pair", "analytics-db", "mirror.gcr.io/library/postgres:" + bundledPostgresTag + digest, "verified Postgres tag and digest pair"},
		{"secondary digest without version", "analytics-db", "postgres" + digest, "verified Postgres tag and digest pair"},
		{"unapproved postgres variant", "analytics-db", "registry.example:5000/team/postgresql" + digest, "verified Postgres tag and digest pair"},
		{"secondary image without digest", "analytics-db", "postgres:" + bundledPostgresTag, "verified Postgres tag and digest pair"},
		{"custom image without digest", "analytics-db", "registry.example:5000/team/app:1", "literal image pinned"},
		{"unknown variable", "analytics-db", "${ANALYTICS_IMAGE:?set ANALYTICS_IMAGE}", "designated release variable"},
		{"known release variable", "router", "${ROUTER_IMAGE:?set ROUTER_IMAGE}", ""},
		{"wrong service variable", "analytics-db", "${ROUTER_IMAGE:?set ROUTER_IMAGE}", "designated release variable"},
		{"interpolated literal", "analytics-db", "registry.example/team/${IMAGE}" + digest, "literal image pinned"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := checkSelfHostedImage(tt.service, tt.image)
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestSelfHostedComposeBundledDatabaseRequiresApprovedImage(t *testing.T) {
	const service = "services:\n  postgres:\n    image: "
	require.NoError(t, checkSelfHostedComposePins([]byte(service+"mirror.example/library/"+bundledPostgresRef+"\n")))
	otherPinnedImage := "mirror.example/library/worker:1@sha256:" + strings.Repeat("a", 64)
	require.ErrorContains(t, checkSelfHostedComposePins([]byte(service+otherPinnedImage+"\n")),
		"postgres: use the verified Postgres tag and digest pair")
}

func TestSelfHostedComposeRejectsExternalServiceDefinitions(t *testing.T) {
	base := fmt.Sprintf("services:\n  postgres:\n    image: %s\n", bundledPostgresRef)
	require.NoError(t, checkSelfHostedComposePins([]byte(base)))
	require.ErrorContains(t, checkSelfHostedComposePins([]byte("include: [common.yml]\n"+base)), "without include")
	require.ErrorContains(t, checkSelfHostedComposePins([]byte(base+"    extends:\n      service: common\n")), "without extends or build")
	require.ErrorContains(t, checkSelfHostedComposePins([]byte(base+"    build: .\n")), "without extends or build")
}

func TestSelfHostedComposeChecksEveryDeclaredImage(t *testing.T) {
	const fixture = `services:
  postgres:
    image: %s
  worker:
    image: registry.example:5000/team/worker:1%s
`
	digest := "@sha256:" + strings.Repeat("a", 64)
	require.NoError(t, checkSelfHostedComposePins(fmt.Appendf(nil, fixture, bundledPostgresRef, digest)))
	require.ErrorContains(t, checkSelfHostedComposePins(fmt.Appendf(nil, fixture, bundledPostgresRef, "")), "worker: expected a literal image pinned")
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
