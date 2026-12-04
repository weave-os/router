package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"weave-os/router/internal/policyregistry"
	"weave-os/router/smoke/hmmstub"
)

const (
	target        = policyregistry.TargetStaging
	classifierURL = "http://classifier:8093"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 2 && args[0] == "registry" {
		return writeRegistry(args[1])
	}
	if len(args) == 1 {
		switch args[0] {
		case "serve":
			server := &http.Server{Addr: ":8093", Handler: hmmstub.Handler(), ReadHeaderTimeout: 5 * time.Second}
			return server.ListenAndServe()
		case "healthcheck":
			return healthcheck()
		}
	}
	return fmt.Errorf("usage: hmm-stub registry DIRECTORY | serve | healthcheck")
}

func writeRegistry(dir string) error {
	graph, err := hmmstub.NewServingGraphForTarget(classifierURL, target)
	if err != nil {
		return err
	}
	if err := graph.Write(dir); err != nil {
		return err
	}
	config := hmmstub.ServingConfiguration()
	env := fmt.Sprintf(`ROUTER_SERVING_TARGET=%s
ROUTER_SERVING_PROJECT=%s
ROUTER_SERVING_REGION=%s
ROUTER_SERVING_REVISION=%s
ROUTER_SERVING_IMAGE_DIGEST=%s
ROUTER_SERVING_CONFIGURATION_URI=%s
ROUTER_SERVING_CONFIGURATION_SHA256=%s
ROUTER_SERVING_CONFIGURATION_GENERATION=%d
ROUTER_SERVING_SELECTION_SET_URI=%s
ROUTER_SERVING_SELECTION_SET_SHA256=%s
ROUTER_SERVING_SELECTION_SET_GENERATION=%d
`, target, hmmstub.ServingProject, hmmstub.ServingRegion, hmmstub.ServingRevision, hmmstub.ServingImageDigest,
		config.URI, config.SHA256, config.Generation, graph.SelectionSet.URI, graph.SelectionSet.SHA256, graph.SelectionSet.Generation)
	return os.WriteFile(filepath.Join(dir, "router.env"), []byte(env), 0o644)
}

func healthcheck() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8093/readyz", nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("classifier readiness returned %s", response.Status)
	}
	return nil
}
