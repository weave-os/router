package architecture_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	composePortsKey          = regexp.MustCompile(`^(\s*)ports:\s*(.*)$`)
	composeListItem          = regexp.MustCompile(`^(\s*)-\s*(.+?)\s*$`)
	loopbackPublishedPort    = regexp.MustCompile(`^127\.0\.0\.1:\d*:\d+(/(tcp|udp))?$`)
	composeImageKey          = regexp.MustCompile(`^\s*image:\s*"?([^"\s]+)"?\s*$`)
	pinnedPostgresMinorImage = regexp.MustCompile(`^postgres:\d+\.\d+-alpine$`)
)

func TestDevComposePublishesPortsOnLoopbackOnly(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(repositoryRoot(t), "docker-compose.yml"))
	require.NoError(t, err)
	ports := composePublishedPorts(string(content))
	require.NotEmpty(t, ports)
	assert.Empty(t, nonLoopbackPorts(ports), "publish dev compose ports as \"127.0.0.1:<host>:<container>\" so the local stack stays on the developer's machine")
}

func TestSelfHostedComposePinsBundledPostgresRelease(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(repositoryRoot(t), "deploy", "selfhosted", "docker-compose.yml"))
	require.NoError(t, err)
	images := postgresImages(string(content))
	require.NotEmpty(t, images)
	for _, image := range images {
		assert.Regexp(t, pinnedPostgresMinorImage, image, "pin the bundled Postgres to a minor release tag such as postgres:15.20-alpine so upgrades are deliberate")
	}
}

func TestComposeHardeningChecksRejectNegativeFixtures(t *testing.T) {
	fixture := "services:\n  db:\n    image: postgres:15-alpine\n    ports:\n      - \"5433:5432\"\n      - \"127.0.0.1:8085:8085\"\n  web:\n    image: postgres:15.20-alpine\n    ports: [\"0.0.0.0:80:80\", \"127.0.0.1::9000\"]\n    environment:\n      - \"X=1\"\n"
	assert.Equal(t, []string{"5433:5432", "0.0.0.0:80:80"}, nonLoopbackPorts(composePublishedPorts(fixture)))
	assert.Equal(t, []string{"postgres:15-alpine", "postgres:15.20-alpine"}, postgresImages(fixture))
	assert.NotRegexp(t, pinnedPostgresMinorImage, "postgres:15-alpine")
	assert.NotRegexp(t, pinnedPostgresMinorImage, "postgres:latest")
	assert.Regexp(t, pinnedPostgresMinorImage, "postgres:15.20-alpine")
}

func composePublishedPorts(content string) []string {
	var ports []string
	inPorts := false
	portsIndent := 0
	for line := range strings.SplitSeq(content, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if match := composePortsKey.FindStringSubmatch(line); match != nil {
			inline := strings.TrimSpace(match[2])
			if strings.HasPrefix(inline, "[") {
				for item := range strings.SplitSeq(strings.Trim(inline, "[]"), ",") {
					if port := unquote(item); port != "" {
						ports = append(ports, port)
					}
				}
				inPorts = false
				continue
			}
			inPorts = true
			portsIndent = len(match[1])
			continue
		}
		if !inPorts {
			continue
		}
		match := composeListItem.FindStringSubmatch(line)
		if match == nil || len(match[1]) < portsIndent {
			inPorts = false
			continue
		}
		ports = append(ports, unquote(match[2]))
	}
	return ports
}

func nonLoopbackPorts(ports []string) []string {
	var exposed []string
	for _, port := range ports {
		if !loopbackPublishedPort.MatchString(port) {
			exposed = append(exposed, port)
		}
	}
	return exposed
}

func postgresImages(content string) []string {
	var images []string
	for line := range strings.SplitSeq(content, "\n") {
		if match := composeImageKey.FindStringSubmatch(line); match != nil && strings.HasPrefix(match[1], "postgres:") {
			images = append(images, match[1])
		}
	}
	return images
}

func unquote(value string) string {
	return strings.Trim(strings.TrimSpace(value), `"'`)
}
