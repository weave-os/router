package auth

import (
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
)

type CachedKey struct {
	APIKey            *APIKey
	Installation      *Installation
	ExternalKeys      []*ExternalAPIKey
	ClusterModelLists []ClusterModelList
	Negative          bool
}

type APIKeyCache interface {
	Get(keyHash string) (CachedKey, bool)
	Set(keyHash string, entry CachedKey)
	Generation() uint64
	SetIfFresh(keyHash string, entry CachedKey, preReadSeq uint64)
	InvalidateInstallation(installationID string)
}

type NoOpAPIKeyCache struct{}

func (NoOpAPIKeyCache) Get(string) (CachedKey, bool)         { return CachedKey{}, false }
func (NoOpAPIKeyCache) Set(string, CachedKey)                {}
func (NoOpAPIKeyCache) Generation() uint64                   { return 0 }
func (NoOpAPIKeyCache) SetIfFresh(string, CachedKey, uint64) {}
func (NoOpAPIKeyCache) InvalidateInstallation(string)        {}

type LRUAPIKeyCache struct {
	mu                 sync.Mutex
	positive           *expirable.LRU[string, CachedKey]
	negative           *expirable.LRU[string, CachedKey]
	byInstallation     map[string]map[string]struct{}
	globalSeq          uint64
	lastInvalidatedSeq map[string]uint64
}

func NewLRUAPIKeyCache(positiveSize, negativeSize int, positiveTTL, negativeTTL time.Duration) *LRUAPIKeyCache {
	c := &LRUAPIKeyCache{
		byInstallation:     make(map[string]map[string]struct{}),
		lastInvalidatedSeq: make(map[string]uint64),
	}
	c.positive = expirable.NewLRU(positiveSize, c.onPositiveEvict, positiveTTL)
	c.negative = expirable.NewLRU[string, CachedKey](negativeSize, nil, negativeTTL)
	return c
}

func (c *LRUAPIKeyCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.globalSeq
}

func (c *LRUAPIKeyCache) Get(keyHash string) (CachedKey, bool) {
	if v, ok := c.positive.Get(keyHash); ok {
		return v, true
	}
	if v, ok := c.negative.Get(keyHash); ok {
		return v, true
	}
	return CachedKey{}, false
}

func (c *LRUAPIKeyCache) Set(keyHash string, entry CachedKey) {
	c.SetIfFresh(keyHash, entry, c.Generation())
}

func (c *LRUAPIKeyCache) SetIfFresh(keyHash string, entry CachedKey, preReadSeq uint64) {
	if entry.Negative {
		c.negative.Add(keyHash, entry)
		return
	}
	instID := ""
	if entry.Installation != nil {
		instID = entry.Installation.ID
	}
	c.mu.Lock()
	if instID != "" {
		if c.lastInvalidatedSeq[instID] > preReadSeq {
			c.mu.Unlock()
			return
		}
		c.indexLocked(instID, keyHash)
	}
	c.mu.Unlock()
	c.positive.Add(keyHash, entry)
	if instID == "" {
		return
	}
	c.mu.Lock()
	if c.lastInvalidatedSeq[instID] > preReadSeq {
		if hashes, ok := c.byInstallation[instID]; ok {
			delete(hashes, keyHash)
			if len(hashes) == 0 {
				delete(c.byInstallation, instID)
			}
		}
		c.mu.Unlock()
		c.positive.Remove(keyHash)
		return
	}
	c.indexLocked(instID, keyHash)
	c.mu.Unlock()
}

func (c *LRUAPIKeyCache) indexLocked(installationID, keyHash string) {
	hashes, ok := c.byInstallation[installationID]
	if !ok {
		hashes = make(map[string]struct{}, 1)
		c.byInstallation[installationID] = hashes
	}
	hashes[keyHash] = struct{}{}
}

func (c *LRUAPIKeyCache) InvalidateInstallation(installationID string) {
	if installationID == "" {
		return
	}
	c.mu.Lock()
	hashes := c.byInstallation[installationID]
	delete(c.byInstallation, installationID)
	c.globalSeq++
	c.lastInvalidatedSeq[installationID] = c.globalSeq
	c.mu.Unlock()
	for hash := range hashes {
		c.positive.Remove(hash)
	}
}

func (c *LRUAPIKeyCache) onPositiveEvict(keyHash string, entry CachedKey) {
	if entry.Installation == nil || entry.Installation.ID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	hashes, ok := c.byInstallation[entry.Installation.ID]
	if !ok {
		return
	}
	delete(hashes, keyHash)
	if len(hashes) == 0 {
		delete(c.byInstallation, entry.Installation.ID)
	}
}
