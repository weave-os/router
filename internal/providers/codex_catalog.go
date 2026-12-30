package providers

import "strings"

const CodexCatalogETagHeader = "X-Models-Etag"

type CodexModelCatalog struct {
	Body []byte
	ETag string
}

func ReviseCodexCatalogETag(etag, revision string) string {
	if revision == "" || etag == "" {
		return etag
	}
	opaque, quoted := strings.CutSuffix(etag, `"`)
	if !quoted || !strings.Contains(opaque, `"`) {
		return ""
	}
	return opaque + "." + revision + `"`
}
