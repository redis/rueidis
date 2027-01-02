package cmds

import (
	"encoding/binary"
	"strings"
)

const (
	optInTag     = uint16(1 << 15)
	blockTag     = uint16(1 << 14)
	readonly     = uint16(1<<13) | retryableTag
	noRetTag     = uint16(1<<12) | readonly | pipeTag // make noRetTag can also be retried and auto pipelining
	mtGetTag     = uint16(1<<11) | readonly           // make mtGetTag can also be retried
	scrRoTag     = uint16(1<<10) | readonly           // make scrRoTag can also be retried
	unsubTag     = uint16(1<<9) | noRetTag
	pipeTag      = uint16(1 << 8) // make blocking mode request can use auto pipelining
	retryableTag = uint16(1 << 7) // make command retryable
	// staticTTLTag marks a cacheable command whose reply the read
	// goroutine commits directly to the client-side cache (no
	// MULTI/EXEC unwrap). Set via Cacheable.ToStaticTTL().
	staticTTLTag = uint16(1 << 6)
	// make single blocking command attempt unblock and reuse the connection instead of closing it when canceled
	unblockTag = uint16(1 << 5)
	// InitSlot indicates that the command be sent to any redis node in cluster
	InitSlot = uint16(1 << 14)
	// NoSlot indicates that the command has no key slot specified
	NoSlot = uint16(1 << 15)
)

var (
	// OptInCmd is predefined CLIENT CACHING YES
	OptInCmd = Completed{
		cs: newCommandSlice([]string{"CLIENT", "CACHING", "YES"}),
		cf: optInTag,
	}
	// OptInNopCmd is a predefined alternative for CLIENT CACHING YES in BCAST/OPTOUT mode.
	OptInNopCmd = Completed{
		cs: newCommandSlice([]string{"ECHO", ""}),
		cf: optInTag,
	}
	// MultiCmd is predefined MULTI
	MultiCmd = Completed{
		cs: newCommandSlice([]string{"MULTI"}),
	}
	// ExecCmd is predefined EXEC
	ExecCmd = Completed{
		cs: newCommandSlice([]string{"EXEC"}),
	}
	// RoleCmd is predefined ROLE
	RoleCmd = Completed{
		cs: newCommandSlice([]string{"ROLE"}),
		cf: pipeTag,
	}

	// UnsubscribeCmd is predefined UNSUBSCRIBE
	UnsubscribeCmd = Completed{
		cs: newCommandSlice([]string{"UNSUBSCRIBE"}),
		cf: unsubTag,
	}
	// PUnsubscribeCmd is predefined PUNSUBSCRIBE
	PUnsubscribeCmd = Completed{
		cs: newCommandSlice([]string{"PUNSUBSCRIBE"}),
		cf: unsubTag,
	}
	// SUnsubscribeCmd is predefined SUNSUBSCRIBE
	SUnsubscribeCmd = Completed{
		cs: newCommandSlice([]string{"SUNSUBSCRIBE"}),
		cf: unsubTag,
	}
	// PingCmd is predefined PING
	PingCmd = Completed{
		cs: newCommandSlice([]string{"PING"}),
	}
	// SlotCmd is predefined CLUSTER SLOTS
	SlotCmd = Completed{
		cs: newCommandSlice([]string{"CLUSTER", "SLOTS"}),
		cf: pipeTag,
	}
	// ShardsCmd is predefined CLUSTER SHARDS
	ShardsCmd = Completed{
		cs: newCommandSlice([]string{"CLUSTER", "SHARDS"}),
		cf: pipeTag,
	}
	// AskingCmd is predefined CLUSTER ASKING
	AskingCmd = Completed{
		cs: newCommandSlice([]string{"ASKING"}),
	}
	// SentinelSubscribe is predefined SUBSCRIBE ASKING
	SentinelSubscribe = Completed{
		cs: newCommandSlice([]string{"SUBSCRIBE", "+sentinel", "+slave", "-sdown", "+sdown", "+switch-master", "+reboot"}),
		cf: noRetTag,
	}
	// SentinelUnSubscribe is predefined UNSUBSCRIBE ASKING
	SentinelUnSubscribe = Completed{
		cs: newCommandSlice([]string{"UNSUBSCRIBE", "+sentinel", "+slave", "-sdown", "+sdown", "+switch-master", "+reboot"}),
		cf: unsubTag,
	}
	// ClientTrackingOffCmd is predefined CLIENT TRACKING OFF
	ClientTrackingOffCmd = Completed{
		cs: newCommandSlice([]string{"CLIENT", "TRACKING", "OFF"}),
	}

	// DiscardCmd is predefined DISCARD
	DiscardCmd = Completed{
		cs: newCommandSlice([]string{"DISCARD"}),
	}
)

// ToBlock marks the command with blockTag
func ToBlock(c *Completed) {
	c.cf |= blockTag
}

// Incomplete represents an incomplete Redis command. It should then be completed by calling Build().
type Incomplete struct {
	cs *CommandSlice
	cf int16 // use int16 instead of uint16 to make a difference with Completed
	ks uint16
}

// Completed represents a completed Redis command, should be created by the Build() of command builder.
type Completed struct {
	cs *CommandSlice
	cf uint16 // cmd flag
	ks uint16 // key slot
}

// Pin prevents a Completed to be recycled
func (c Completed) Pin() Completed {
	c.cs.r = 1
	return c
}

// ToPipe returns a new command with pipeTag
func (c Completed) ToPipe() Completed {
	c.cf |= pipeTag
	return c
}

// ToRetryable return a new command with retryableTag
func (c Completed) ToRetryable() Completed {
	c.cf |= retryableTag
	return c
}

// UnblockOnCancel returns a new command that, if it is a blocking command (ex. BLPOP) aborted by its context,
// makes the client send CLIENT UNBLOCK and reuse the connection if the server confirms it was unblocked, instead
// of closing it. It requires Redis 6+ and permission to run CLIENT UNBLOCK, otherwise the connection is closed as before.
// It only applies to Do, and under ClientOption.DisableAutoPipelining only together with ToPipe().
// It has no effect on DoMulti or on a DedicatedClient.
// Do not use it behind proxies that may route connections to different servers, as CLIENT UNBLOCK may reach
// another server and unblock an unrelated client.
// Ref: https://github.com/redis/rueidis/issues/897
func (c Completed) UnblockOnCancel() Completed {
	c.cf |= unblockTag
	return c
}

// IsEmpty checks if it is an empty command.
func (c *Completed) IsEmpty() bool {
	return c.cs == nil || len(c.cs.s) == 0
}

// IsOptIn checks if it is client side caching opt-int command.
func (c *Completed) IsOptIn() bool {
	return c.cf&optInTag == optInTag
}

// IsStaticTTL reports whether the cacheable command was tagged with
// Cacheable.ToStaticTTL. When set, the connection's read goroutine
// commits the reply directly to the client-side cache and skips the
// MULTI/PTTL/EXEC wrapper.
func IsStaticTTL(c Completed) bool {
	return c.cf&staticTTLTag == staticTTLTag
}

// ClearStaticTTL clears the staticTTLTag from the command. Used
// at wrapped-wire (MULTI/EXEC) build sites so the read goroutine's
// direct-commit gate cannot fire on the cmd's "QUEUED" reply.
func ClearStaticTTL(c *Cacheable) {
	c.cf &^= staticTTLTag
}

// IsBlock checks if it is blocking command which needs to be process by dedicated connection.
func (c *Completed) IsBlock() bool {
	return c.cf&blockTag == blockTag
}

// NoReply checks if it is one of the SUBSCRIBE, PSUBSCRIBE, UNSUBSCRIBE or PUNSUBSCRIBE commands.
func (c *Completed) NoReply() bool {
	return c.cf&noRetTag == noRetTag
}

// IsUnsub checks if it is one of the UNSUBSCRIBE, PUNSUBSCRIBE, or SUNSUBSCRIBE commands.
func (c *Completed) IsUnsub() bool {
	return c.cf&unsubTag == unsubTag
}

// IsReadOnly checks if it is readonly command and can be retried when network error.
func (c *Completed) IsReadOnly() bool {
	return c.cf&readonly == readonly
}

// IsWrite checks if it is not readonly command.
func (c *Completed) IsWrite() bool {
	return !c.IsReadOnly()
}

// IsPipe checks if it is set pipeTag which prefers auto pipelining
func (c *Completed) IsPipe() bool {
	return c.cf&pipeTag == pipeTag
}

// IsRetryable checks if it is set retryableTag
func (c *Completed) IsRetryable() bool {
	return c.cf&retryableTag == retryableTag
}

// IsUnblockOnCancel checks if unblockTag is set
func (c *Completed) IsUnblockOnCancel() bool {
	return c.cf&unblockTag == unblockTag
}

// ClearUnblockOnCancel clears the unblockTag from the command. Used
// by dedicated clients, which never send CLIENT UNBLOCK, so that a
// canceled blocking command closes their connection instead of
// leaving it blocked.
func ClearUnblockOnCancel(c *Completed) {
	c.cf &^= unblockTag
}

// Commands returns the commands as []string.
// Note that the returned []string should not be modified
// and should not be read after passing into the Client interface, because it will be recycled.
func (c *Completed) Commands() []string {
	return c.cs.s
}

// Slot returns the command key slot
func (c *Completed) Slot() uint16 {
	return c.ks
}

// SetSlot returns a new completed command with its key slot be overridden
func (c Completed) SetSlot(key string) Completed {
	if c.ks&NoSlot == NoSlot {
		c.ks = NoSlot | slot(key)
	} else {
		c.ks = slot(key)
	}
	return c
}

var Slot = slot

// Cacheable represents a completed Redis command which supports server-assisted client side caching,
// and it should be created by the Cache() of command builder.
type Cacheable Completed

// Pin prevents a Cacheable to be recycled
func (c Cacheable) Pin() Cacheable {
	c.cs.r = 1
	return c
}

// ToStaticTTL marks the cacheable command so DoCache / DoMultiCache
// skip the MULTI/PTTL/EXEC wrapper and use the caller-provided ttl
// as authoritative for the client-side cache entry's lifetime.
// Intended for callers whose freshness is enforced by active CLIENT
// TRACKING invalidations on the cluster — writes that explicitly
// invalidate the affected cached keys, making the per-read PTTL
// clamp redundant — or who are willing to accept the client-supplied
// ttl as the sole staleness bound: the client-side cache entry
// expires at populate_time + ttl regardless of the server-side key's
// PTTL. CLIENT TRACKING invalidations and LRU eviction still purge
// entries; nothing extends them.
//
// MGET / JSON.MGET commands fall back to the default client-side
// cache wire shape, which closely follows the Redis-side key TTL
// via the per-read PTTL clamp. DoCache dispatches them to a
// dedicated multi-key path before this tag is consulted; DoMultiCache
// rejects MGET outright.
//
// For DoMultiCache, the direct wire is taken only when every command
// in the batch is tagged with ToStaticTTL. A batch containing any
// untagged command falls back to the standard wire for all of them
// (the all-or-nothing rule). For best results, prefer batches that
// are either fully tagged or fully untagged.
func (c Cacheable) ToStaticTTL() Cacheable {
	c.cf |= staticTTLTag
	return c
}

// Slot returns the command key slot
func (c *Cacheable) Slot() uint16 {
	return c.ks
}

// Commands returns the commands as []string.
// Note that the returned []string should not be modified
// and should not be read after passing into the Client interface, because it will be recycled.
func (c *Cacheable) Commands() []string {
	return c.cs.s
}

// IsMGet returns if the command is MGET
func (c *Cacheable) IsMGet() bool {
	return c.cf&mtGetTag == mtGetTag
}

// cachePartLen returns the length of the cache part made of s and its length
// prefix.
func cachePartLen(s string) int {
	n, l := len(s), 1
	for n >= 0x80 {
		n >>= 7
		l++
	}
	return l + len(s)
}

// appendCachePart appends s to sb prefixed by its uvarint length, so that the
// resulting string is unambiguous no matter what s contains.
func appendCachePart(sb *strings.Builder, s string) {
	if n := len(s); n < 0x80 {
		sb.WriteByte(byte(n))
	} else {
		var buf [binary.MaxVarintLen64]byte
		sb.Write(buf[:binary.PutUvarint(buf[:], uint64(n))])
	}
	sb.WriteString(s)
}

// MGetCacheCmd returns the cache command of the MGET singular command.
// Plain MGET entries use their own command namespace because MGET returns a
// nil element for a wrong-type key, while GET returns a WRONGTYPE error.
func MGetCacheCmd(c Cacheable) string {
	if c.cs.s[0][0] == 'J' {
		path := c.cs.s[len(c.cs.s)-1]
		sb := strings.Builder{}
		sb.Grow(cachePartLen("JSON.GET") + cachePartLen(path))
		appendCachePart(&sb, "JSON.GET")
		appendCachePart(&sb, path)
		return sb.String()
	}
	return "MGET"
}

// MGetCacheKey returns the cache key of the MGET singular command
func MGetCacheKey(c Cacheable, i int) string {
	return c.cs.s[i+1]
}

// CacheKey returns the cache key used by the server-assisted client side caching
func CacheKey(c Cacheable) (key, command string) {
	if len(c.cs.s) == 2 {
		return c.cs.s[1], c.cs.s[0]
	}

	kp := 1

	if c.cf&scrRoTag == scrRoTag {
		if c.cs.s[2] != "1" {
			panic(multiKeyCacheErr)
		}
		kp = 3
	}

	length := 0
	for i, v := range c.cs.s {
		if i == kp {
			continue
		}
		length += cachePartLen(v)
	}
	sb := strings.Builder{}
	sb.Grow(length)
	for i, v := range c.cs.s {
		if i == kp {
			key = v
		} else {
			// Length-prefix every part. Concatenating them as they are makes
			// different commands produce the same cache key, for example
			// HGET k ALL and HGETALL k are both "HGETALL", and
			// GETRANGE k 1 23 and GETRANGE k 12 3 are both "GETRANGE123".
			// Such commands would then share one cache entry and could be
			// served each other's reply.
			appendCachePart(&sb, v)
		}
	}
	return key, sb.String()
}

// AppendCompleted appends an arg to a Completed
func AppendCompleted(c Completed, s string) {
	c.cs.s = append(c.cs.s, s)
	c.cs.l += 1
}

// CompletedCS get the underlying *CommandSlice
func CompletedCS(c Completed) *CommandSlice {
	return c.cs
}

// CacheableCS get the underlying *CommandSlice
func CacheableCS(c Cacheable) *CommandSlice {
	return c.cs
}

// NewCompleted creates an arbitrary Completed command.
func NewCompleted(ss []string) Completed {
	return Completed{cs: newCommandSlice(ss)}
}

// NewBlockingCompleted creates an arbitrary blocking Completed command.
func NewBlockingCompleted(ss []string) Completed {
	return Completed{cs: newCommandSlice(ss), cf: blockTag}
}

// NewReadOnlyCompleted creates an arbitrary readonly Completed command.
func NewReadOnlyCompleted(ss []string) Completed {
	return Completed{cs: newCommandSlice(ss), cf: readonly}
}

// NewMGetCompleted creates an arbitrary readonly Completed command.
func NewMGetCompleted(ss []string) Completed {
	return Completed{cs: newCommandSlice(ss), cf: mtGetTag}
}

// MGets groups keys by their slot and returns multi MGET commands
func MGets(keys []string) map[uint16]Completed {
	return slotMCMDs("MGET", keys, mtGetTag)
}

// MDels groups keys by their slot and returns multi DEL commands
func MDels(keys []string) map[uint16]Completed {
	return slotMCMDs("DEL", keys, 0)
}

// MSets groups keys by their slot and returns multi MSET commands
func MSets(kvs map[string]string) map[uint16]Completed {
	return slotMSets("MSET", kvs)
}

// MSetNXs groups keys by their slot and returns multi MSETNX commands
func MSetNXs(kvs map[string]string) map[uint16]Completed {
	return slotMSets("MSETNX", kvs)
}

// JsonMGets groups keys by their slot and returns multi JSON.MGET commands
func JsonMGets(keys []string, path string) map[uint16]Completed {
	ret := slotMCMDs("JSON.MGET", keys, mtGetTag)
	for _, jsonmget := range ret {
		jsonmget.cs.s = append(jsonmget.cs.s, path)
		jsonmget.cs.l++
	}
	return ret
}

// JsonMSets groups keys by their slot and returns multi JSON.MSET commands
func JsonMSets(kvs map[string]string, path string) map[uint16]Completed {
	ret := make(map[uint16]Completed, 8)
	for key, value := range kvs {
		var cs *CommandSlice
		ks := slot(key)
		if cp, ok := ret[ks]; ok {
			cs = cp.cs
		} else {
			cs = get()
			cs.s = append(cs.s, "JSON.MSET")
			cs.l = 1
			ret[ks] = Completed{cs: cs, ks: ks}
		}
		cs.s = append(cs.s, key, path, value)
		cs.l += 3
	}
	return ret
}

func slotMCMDs(cmd string, keys []string, cf uint16) map[uint16]Completed {
	ret := make(map[uint16]Completed, 8)
	for _, key := range keys {
		var cs *CommandSlice
		ks := slot(key)
		if cp, ok := ret[ks]; ok {
			cs = cp.cs
		} else {
			cs = get()
			cs.s = append(cs.s, cmd)
			cs.l = 1
			ret[ks] = Completed{cs: cs, cf: cf, ks: ks}
		}
		cs.s = append(cs.s, key)
		cs.l++
	}
	return ret
}

func slotMSets(cmd string, kvs map[string]string) map[uint16]Completed {
	ret := make(map[uint16]Completed, 8)
	for key, value := range kvs {
		var cs *CommandSlice
		ks := slot(key)
		if cp, ok := ret[ks]; ok {
			cs = cp.cs
		} else {
			cs = get()
			cs.s = append(cs.s, cmd)
			cs.l = 1
			ret[ks] = Completed{cs: cs, ks: ks}
		}
		cs.s = append(cs.s, key, value)
		cs.l += 2
	}
	return ret
}

// NewMultiCompleted creates multiple arbitrary Completed commands.
func NewMultiCompleted(cs [][]string) []Completed {
	ret := make([]Completed, len(cs))
	for i, c := range cs {
		ret[i] = NewCompleted(c)
	}
	return ret
}

func check(prev, new uint16) uint16 {
	if prev == InitSlot || prev == new {
		return new
	}
	panic(multiKeySlotErr)
}

const multiKeySlotErr = "multi key command with different key slots are not allowed"
const multiKeyCacheErr = "client side caching for scripting only supports numkeys=1"
