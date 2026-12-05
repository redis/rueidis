package rueidis

import "sync"

// CacheStats tracks live built-in caches for clients configured with it.
// The zero value is ready to use.
type CacheStats struct {
	mu     sync.RWMutex
	caches map[*pipe]*lru
}

// Snapshot returns the sum of the estimated usage and capacity in bytes and the
// largest usage-to-capacity ratio across live caches. It does not clean up expired entries.
func (s *CacheStats) Snapshot() (usage, capacity int64, maxUtilization float64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, cache := range s.caches {
		cache.mu.RLock()
		size, limit := cache.size, cache.max
		cache.mu.RUnlock()
		usage += int64(size)
		capacity += int64(limit)
		if limit > 0 {
			maxUtilization = max(maxUtilization, float64(size)/float64(limit))
		}
	}
	return
}

func (s *CacheStats) add(p *pipe) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Error() != nil {
		return
	}
	if s.caches == nil {
		s.caches = make(map[*pipe]*lru)
	}
	s.caches[p] = p.cache.(*lru)
}

func (s *CacheStats) remove(p *pipe) {
	s.mu.Lock()
	delete(s.caches, p)
	s.mu.Unlock()
}
