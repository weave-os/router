package translate

import (
	"crypto/sha256"
	"encoding/hex"

	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/sync/singleflight"

	"weave-os/router/internal/jsonpath"
)

const translatedToolsCacheSize = 128

const maxCachedToolsFragmentBytes = 1 << 20

var translatedToolsCache, _ = lru.New[string, []byte](translatedToolsCacheSize)

var translatedToolsBuilds singleflight.Group

func cachedToolsFragment(target, toolsRaw string, build func(tools jsonpath.Result) ([]byte, error)) ([]byte, error) {
	sum := sha256.Sum256([]byte(toolsRaw))
	key := target + ":" + hex.EncodeToString(sum[:])
	if fragment, ok := translatedToolsCache.Get(key); ok {
		return fragment, nil
	}
	v, err, _ := translatedToolsBuilds.Do(key, func() (any, error) {
		if fragment, ok := translatedToolsCache.Get(key); ok {
			return fragment, nil
		}
		fragment, err := build(jsonpath.Parse(toolsRaw))
		if err != nil {
			return nil, err
		}
		if cap(fragment) <= maxCachedToolsFragmentBytes {
			translatedToolsCache.Add(key, fragment)
		}
		return fragment, nil
	})
	if err != nil {
		return nil, err
	}
	fragment, _ := v.([]byte)
	return fragment, nil
}
