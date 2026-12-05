package otterexample

import (
	"github.com/maypok86/otter/v2"
	"github.com/redis/rueidis"
)

type otterCache struct {
	cache *otter.Cache[string, rueidis.RedisMessage]
}

func newOtterStore(options *otter.Options[string, rueidis.RedisMessage]) rueidis.CacheStore {
	return rueidis.NewSimpleCacheAdapter(otterCache{cache: otter.Must(options)})
}

func (c otterCache) Get(key string) rueidis.RedisMessage {
	value, _ := c.cache.GetIfPresent(key)
	return value
}

func (c otterCache) Set(key string, value rueidis.RedisMessage) {
	c.cache.Set(key, value)
}

func (c otterCache) Del(key string) {
	c.cache.Invalidate(key)
}

func (c otterCache) Flush() {
	c.cache.InvalidateAll()
}
