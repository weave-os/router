package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	modelcatalog "weave-os/router/internal/router/catalog"
)

const CodexAutomaticModel = string(router.ModelAutomatic)

const codexRoutingContextWindow = 1_000_000

func (s *Service) CodexModelCatalog(ctx context.Context, headers http.Header, clientVersion string) (providers.CodexModelCatalog, error) {
	client, err := s.provider(providers.ProviderOpenAI)
	if err != nil {
		return providers.CodexModelCatalog{}, err
	}
	fetcher, ok := client.(interface {
		FetchCodexModelCatalog(context.Context, string) (providers.CodexModelCatalog, error)
	})
	if !ok {
		return providers.CodexModelCatalog{}, fmt.Errorf("OpenAI provider does not support Codex model discovery")
	}
	creds := requestcontext.ExtractClientCredentials(providers.ProviderOpenAI, headers)
	ctx = requestcontext.WithCredentials(ctx, creds)
	catalog, err := fetcher.FetchCodexModelCatalog(ctx, clientVersion)
	if err != nil {
		return providers.CodexModelCatalog{}, err
	}
	body, err := codexCatalogForCaller(ctx, catalog.Body)
	if err != nil {
		return providers.CodexModelCatalog{}, err
	}
	return providers.CodexModelCatalog{Body: body, ETag: providers.ReviseCodexCatalogETag(catalog.ETag, codexCatalogRevision(ctx))}, nil
}

const codexRevisionTemplate = `{"models":[{"slug":"template-sol","display_name":"","description":"","visibility":"","priority":1,"context_window":1,"max_context_window":1,"upgrade":{}}]}`

var (
	codexSubscriberCatalogRevision = sync.OnceValue(func() string { return hashCodexRoutingModels(false) })
	codexInternalCatalogRevision   = sync.OnceValue(func() string { return hashCodexRoutingModels(true) })
)

const codexNativeCatalogRevision = "native"

func codexCatalogRevision(ctx context.Context) string {
	if _, subject := auth.BlindExperimentFrom(ctx); subject {
		return codexNativeCatalogRevision
	}
	if internalBetaSession(ctx) {
		return codexInternalCatalogRevision()
	}
	return codexSubscriberCatalogRevision()
}

func hashCodexRoutingModels(includeVariants bool) string {
	catalog, err := addCodexRoutingModels([]byte(codexRevisionTemplate), includeVariants)
	if err != nil {
		panic(fmt.Sprintf("hash Codex routing models: %v", err))
	}
	digest := sha256.Sum256(catalog)
	return hex.EncodeToString(digest[:6])
}

func codexCatalogForCaller(ctx context.Context, catalog []byte) ([]byte, error) {
	if _, subject := auth.BlindExperimentFrom(ctx); subject {
		return catalog, nil
	}
	return addCodexRoutingModels(catalog, internalBetaSession(ctx))
}

func addCodexRoutingModels(catalog []byte, includeVariants bool) ([]byte, error) {
	models := jsonpath.GetBytes(catalog, "models")
	if !models.IsArray() {
		return nil, fmt.Errorf("codex model catalog has no models array")
	}
	var template, solTemplate jsonpath.Result
	seen := make(map[string]bool)
	for _, model := range models.Array() {
		modelSlug := model.Get("slug").String()
		seen[modelSlug] = true
		if !template.Exists() {
			template = model
		}
		if !solTemplate.Exists() && strings.HasSuffix(modelSlug, "-sol") {
			solTemplate = model
		}
	}
	if solTemplate.Exists() {
		template = solTemplate
	}
	if !template.Exists() {
		return nil, fmt.Errorf("codex model catalog has no model to base automatic mode on")
	}
	var injected [][]byte
	for _, choice := range modelcatalog.ModelChoices() {
		if choice.Kind != modelcatalog.ModelChoiceRouter || seen[choice.Model] || (!includeVariants && choice.Model != CodexAutomaticModel) {
			continue
		}
		routingChoice, err := buildCodexRoutingChoice(template.Raw, choice)
		if err != nil {
			return nil, err
		}
		injected = append(injected, routingChoice)
	}
	if len(injected) == 0 {
		return catalog, nil
	}
	var merged bytes.Buffer
	merged.WriteByte('[')
	for i, item := range injected {
		if i > 0 {
			merged.WriteByte(',')
		}
		merged.Write(item)
	}
	for _, model := range models.Array() {
		merged.WriteByte(',')
		merged.WriteString(model.Raw)
	}
	merged.WriteByte(']')
	catalog, err := jsonpath.SetRawBytes(catalog, "models", merged.Bytes())
	if err != nil {
		return nil, fmt.Errorf("prepend routing models: %w", err)
	}
	return catalog, nil
}

func buildCodexRoutingChoice(templateRaw string, choice modelcatalog.ModelChoice) ([]byte, error) {
	displayName, description := choice.Model, choice.Description
	if choice.Model == CodexAutomaticModel {
		displayName, description = "Weave Router", "Automatically chooses the best model"
	}
	routingChoice, err := jsonpath.DeleteBytes([]byte(templateRaw), "upgrade")
	if err != nil {
		return nil, fmt.Errorf("delete routing model upgrade: %w", err)
	}
	for _, field := range []struct {
		path  string
		value any
	}{
		{"slug", choice.Model}, {"display_name", displayName}, {"description", description},
		{"visibility", "list"}, {"priority", 0},
		{"context_window", codexRoutingContextWindow}, {"max_context_window", codexRoutingContextWindow},
	} {
		routingChoice, err = jsonpath.SetBytes(routingChoice, field.path, field.value)
		if err != nil {
			return nil, fmt.Errorf("set routing model %s: %w", field.path, err)
		}
	}
	return routingChoice, nil
}
