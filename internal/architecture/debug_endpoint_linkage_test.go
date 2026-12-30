package architecture_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

var debugEndpointPackages = []string{"net/http/pprof", "expvar"}

func TestRouterBinaryLinksNoDebugEndpoints(t *testing.T) {
	root := repositoryRoot(t)
	require.Equal(t, []string{"net/http/pprof"}, debugEndpointLinks(t, root, "./internal/architecture/testdata/debug_endpoint"), "the linkage check must see a debug endpoint import")
	assert.Empty(t, debugEndpointLinks(t, root, "./cmd/router"), "the router must not link packages that register debug handlers on http.DefaultServeMux; profiles leave the process through internal/profiling and a private store")
}

func debugEndpointLinks(t *testing.T, root, pattern string) []string {
	t.Helper()
	loaded, err := packages.Load(&packages.Config{Dir: root, Mode: packages.NeedName | packages.NeedImports | packages.NeedDeps}, pattern)
	require.NoError(t, err)
	require.Zero(t, packages.PrintErrors(loaded), "load package %s", pattern)
	require.NotEmpty(t, loaded)
	linked := map[string]bool{}
	packages.Visit(loaded, nil, func(pkg *packages.Package) { linked[pkg.PkgPath] = true })
	var findings []string
	for _, name := range debugEndpointPackages {
		if linked[name] {
			findings = append(findings, name)
		}
	}
	return findings
}
