package rueidis

import (
	"context"
	"errors"
	"io"
	"maps"
	"math/rand"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/rueidis/internal/cmds"
	"github.com/redis/rueidis/internal/util"
)

// ErrNoSlot indicates that there is no redis node owning the key slot.
var ErrNoSlot = errors.New("the slot has no redis node")
var ErrReplicaOnlyConflict = errors.New("ReplicaOnly conflicts with SendToReplicas option")
var ErrInvalidShardsRefreshInterval = errors.New("ShardsRefreshInterval must be greater than or equal to 0")
var ErrReplicaOnlyConflictWithReplicaSelector = errors.New("ReplicaOnly conflicts with ReplicaSelector option")
var ErrReplicaOnlyConflictWithReadNodeSelector = errors.New("ReplicaOnly conflicts with ReadNodeSelector option")
var ErrReplicaSelectorConflictWithReadNodeSelector = errors.New("either set ReplicaSelector or ReadNodeSelector, not both")
var ErrSendToReplicasNotSet = errors.New("SendToReplicas must be set when ReplicaSelector is set")

type clusterClient struct {
	wslots       [16384]conn
	retryHandler retryHandler
	opt          *ClientOption
	conns        map[string]connrole
	connFn       connFn
	stopCh       chan struct{}
	sc           call
	rslots       [][]NodeInfo
	unresolved   [][2]int64 // advertised slot ranges without an online primary
	mu           sync.RWMutex
	stop         uint32
	cmd          Builder
	retry        bool
	hasLftm      bool
}

// NOTE: connrole and conn must be initialized at the same time
type connrole struct {
	conn   conn
	hidden bool
	//replica bool <- this field is removed because a server may have mixed roles at the same time in the future. https://github.com/valkey-io/valkey/issues/1372
}

var replicaOnlySelector = func(_ uint16, replicas []NodeInfo) int {
	return util.FastRand(len(replicas))
}

func newClusterClient(opt *ClientOption, connFn connFn, retryer retryHandler) (*clusterClient, error) {
	client := &clusterClient{
		cmd:          cmds.NewBuilder(cmds.InitSlot),
		connFn:       connFn,
		opt:          opt,
		conns:        make(map[string]connrole),
		retry:        !opt.DisableRetry,
		retryHandler: retryer,
		stopCh:       make(chan struct{}),
		hasLftm:      opt.ConnLifetime > 0,
	}

	if opt.ReplicaOnly && opt.SendToReplicas != nil {
		return nil, ErrReplicaOnlyConflict
	}
	if opt.ReplicaOnly && opt.ReplicaSelector != nil {
		return nil, ErrReplicaOnlyConflictWithReplicaSelector
	}
	if opt.ReplicaOnly && opt.ReadNodeSelector != nil {
		return nil, ErrReplicaOnlyConflictWithReadNodeSelector
	}
	if opt.ReplicaSelector != nil && opt.ReadNodeSelector != nil {
		return nil, ErrReplicaSelectorConflictWithReadNodeSelector
	}
	if opt.ReplicaSelector != nil && opt.SendToReplicas == nil {
		return nil, ErrSendToReplicasNotSet
	}
	if opt.SendToReplicas != nil && opt.ReplicaSelector == nil && opt.ReadNodeSelector == nil {
		opt.ReplicaSelector = replicaOnlySelector
	}

	if opt.SendToReplicas != nil {
		// With SendToReplicas, every conn issues READONLY on connect, not only those to current replicas. Roles change
		// on failover while conns are reused across refreshes, so a demoted primary's conn must already accept reads
		// routed to it as a replica. A primary ignores READONLY. Copy so the caller's option is not mutated.
		rOpt := *opt
		rOpt.ReplicaOnly = true
		client.opt = &rOpt
	}

	client.connFn = func(dst string, opt *ClientOption) conn {
		cc := connFn(dst, opt)
		cc.SetOnCloseHook(func(err error) {
			client.lazyRefresh()
		})
		return cc
	}

	if err := client.init(); err != nil {
		return nil, err
	}

	if err := client.refresh(context.Background()); err != nil {
		return client, err
	}

	if opt.ClusterOption.ShardsRefreshInterval > 0 {
		go client.runClusterTopologyRefreshment()
	} else if opt.ClusterOption.ShardsRefreshInterval < 0 {
		return nil, ErrInvalidShardsRefreshInterval
	}

	return client, nil
}

func (c *clusterClient) init() error {
	if len(c.opt.InitAddress) == 0 {
		return ErrNoAddr
	}
	results := make(chan error, len(c.opt.InitAddress))
	for _, addr := range c.opt.InitAddress {
		cc := c.connFn(addr, c.opt)
		go func(addr string, cc conn) {
			if err := cc.Dial(); err == nil {
				c.mu.Lock()
				if _, ok := c.conns[addr]; ok {
					go cc.Close() // abort the new connection instead of closing the old one, which may already been used
				} else {
					c.conns[addr] = connrole{
						conn: cc,
					}
				}
				c.mu.Unlock()
				results <- nil
			} else {
				results <- err
			}
		}(addr, cc)
	}
	es := make([]error, cap(results))
	for i := 0; i < cap(results); i++ {
		if err := <-results; err == nil {
			return nil
		} else {
			es[i] = err
		}
	}
	return es[0]
}

func (c *clusterClient) refresh(ctx context.Context) (err error) {
	return c.sc.Do(ctx, c._refresh)
}

func (c *clusterClient) lazyRefresh() {
	c.sc.DelayDo(c.clusterRefreshStartDelay(), c._refresh)
}

// clusterRefreshStartDelay returns the random delay before a lazy refresh: below clusterRefreshMaxDelay, which grows
// with the size of the cluster, and below ShardsRefreshInterval when that is set. A client that already refreshes
// every ShardsRefreshInterval gains nothing from spreading a lazy refresh over a longer delay.
func (c *clusterClient) clusterRefreshStartDelay() time.Duration {
	maxDelay := c.clusterRefreshMaxDelay()
	if iv := c.opt.ClusterOption.ShardsRefreshInterval; iv > 0 && iv < maxDelay {
		maxDelay = iv
	}
	return time.Duration(util.FastRand64(int64(maxDelay)))
}

func (c *clusterClient) clusterRefreshMaxDelay() time.Duration {
	c.mu.RLock()
	n := len(c.conns)
	c.mu.RUnlock()
	return clusterRefreshAutoMaxDelay(n)
}

func (c *clusterClient) clusterRefreshBatchDelay() time.Duration {
	return clusterRefreshBatchDelayFromMaxDelay(c.clusterRefreshMaxDelay())
}

func clusterRefreshBatchDelayFromMaxDelay(maxDelay time.Duration) time.Duration {
	switch {
	case maxDelay <= time.Second:
		return 0
	case maxDelay >= 30*time.Second:
		return 100 * time.Millisecond
	default:
		// Linearly scale 1s..30s max delay from 0ms to 100ms batch delay.
		return (maxDelay - time.Second) * 100 * time.Millisecond / (29 * time.Second)
	}
}

func clusterRefreshAutoMaxDelay(n int) time.Duration {
	switch {
	case n < 100:
		return time.Second
	case n >= 1000:
		return 30 * time.Second
	default:
		// Linearly scale 100..1000 nodes from 1s to 30s.
		return time.Second + time.Duration(n-100)*(29*time.Second)/900
	}
}

type clusterslots struct {
	addr      string
	reply     RedisResult
	useShards bool
	source    conn
	fallback  *RedisMessage // SLOTS supplements ambiguous ranges in the original SHARDS reply
}

func (s clusterslots) parse(tls bool) (map[string]group, []group) {
	if !s.useShards {
		return parseSlots(s.reply.val, s.addr), nil
	}
	groups, replicas := parseShards(s.reply.val, s.addr, tls)
	if s.fallback != nil {
		return s.mergeFallback(groups, replicas, tls)
	}
	return groups, replicas
}

func getClusterSlots(c conn, timeout time.Duration, preferShards bool) clusterslots {
	var ctx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), timeout)
		defer cancel()
	} else {
		ctx = context.Background()
	}
	v := c.Version()
	// CLUSTER SHARDS on >= 8 always; below that only when opted in, and never
	// below 7 where the command does not exist. See ClusterOption.PreferClusterShards.
	useShards := v >= 8 || (preferShards && v >= 7)
	if !useShards {
		return clusterslots{reply: c.Do(ctx, cmds.SlotCmd), addr: c.Addr()}
	}
	return clusterslots{reply: c.Do(ctx, cmds.ShardsCmd), addr: c.Addr(), useShards: true, source: c}
}

// Only the selected SHARDS reply needs a fallback, so a batch adds at most one request.
func (s clusterslots) resolveAmbiguous(timeout time.Duration) clusterslots {
	if !s.useShards || s.reply.Error() != nil || !ambiguousShards(s.reply.val) {
		return s
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	reply := s.source.Do(ctx, cmds.SlotCmd)
	if reply.Error() != nil {
		return s
	}
	s.fallback = &reply.val
	return s
}

func (c *clusterClient) _refresh() (err error) {
	batchDelay := c.clusterRefreshBatchDelay()
	result, err := c.refreshConns(c.clusterRefreshConns(), batchDelay)
	if err != nil {
		return err
	}
	result = result.resolveAmbiguous(c.opt.ConnWriteTimeout)
	if err := result.reply.Error(); err != nil {
		return err
	}
	groups, replicaGroups := result.parse(c.opt.TLSConfig != nil)
	conns := make(map[string]connrole, len(groups))
	for master, g := range groups {
		conns[master] = connrole{conn: c.connFn(master, c.opt)}
		for _, nodeInfo := range g.nodes[1:] {
			conns[nodeInfo.Addr] = connrole{conn: c.connFn(nodeInfo.Addr, c.opt)}
		}
	}
	var unresolved [][2]int64
	for _, g := range replicaGroups {
		unresolved = append(unresolved, g.slots...)
		for _, nodeInfo := range g.nodes {
			conns[nodeInfo.Addr] = connrole{conn: c.connFn(nodeInfo.Addr, c.opt)}
		}
	}
	// make sure InitAddress always be present
	for _, addr := range c.opt.InitAddress {
		if _, ok := conns[addr]; !ok {
			conns[addr] = connrole{
				conn:   c.connFn(addr, c.opt),
				hidden: true,
			}
		}
	}

	c.mu.RLock()
	for addr, cc := range c.conns {
		if fresh, ok := conns[addr]; ok {
			fresh.conn = cc.conn
			conns[addr] = fresh
		}
	}
	c.mu.RUnlock()

	wslots := [16384]conn{}
	var rslots [][]NodeInfo
	prepareNodes := func(nodes nodes) {
		for i, nodeInfo := range nodes {
			nodes[i].conn = conns[nodeInfo.Addr].conn
		}
		if c.opt.SendToReplicas != nil && c.opt.EnableReplicaAZInfo && (c.opt.ReadNodeSelector != nil || len(nodes) > 1) {
			var wg sync.WaitGroup
			for i := 0; i < len(nodes); i += 4 { // batch AZ() for every 4 connections
				for j := i + 1; j < i+4 && j < len(nodes); j++ {
					wg.Add(1)
					go func(wg *sync.WaitGroup, info *NodeInfo) {
						info.AZ = info.conn.AZ()
						wg.Done()
					}(&wg, &nodes[j])
				}
				nodes[i].AZ = nodes[i].conn.AZ()
				wg.Wait()
			}
		}
	}
	for _, g := range groups {
		prepareNodes(g.nodes)

		switch {
		case c.opt.ReplicaOnly && c.opt.SendToReplicas == nil && len(g.nodes) > 1:
			nodesCount := len(g.nodes)
			for _, slot := range g.slots {
				for i := slot[0]; i <= slot[1] && i >= 0 && i < 16384; i++ {
					wslots[i] = g.nodes[1+util.FastRand(nodesCount-1)].conn
				}
			}
		case c.opt.SendToReplicas != nil:
			if len(rslots) == 0 { // lazy init
				rslots = make([][]NodeInfo, 16384)
			}
			if len(g.nodes) > 1 {
				for _, slot := range g.slots {
					for i := slot[0]; i <= slot[1] && i >= 0 && i < 16384; i++ {
						wslots[i] = g.nodes[0].conn
						if c.opt.ReadNodeSelector != nil {
							rslots[i] = g.nodes
						} else {
							rIndex := c.opt.ReplicaSelector(uint16(i), g.nodes[1:]) // exclude master node
							if rIndex >= 0 && rIndex < len(g.nodes)-1 {
								node := g.nodes[1+rIndex]
								rslots[i] = nodes{node}
							} else {
								node := g.nodes[0] // fallback to master
								rslots[i] = nodes{node}
							}
						}
					}
				}
			} else {
				for _, slot := range g.slots {
					for i := slot[0]; i <= slot[1] && i >= 0 && i < 16384; i++ {
						node := g.nodes[0]
						wslots[i] = node.conn
						rslots[i] = nodes{node}
					}
				}
			}
		default:
			for _, slot := range g.slots {
				for i := slot[0]; i <= slot[1] && i >= 0 && i < 16384; i++ {
					wslots[i] = g.nodes[0].conn
				}
			}
		}
	}
	// Shards without an online primary serve reads from their online replicas.
	// Writes are never routed to them; their slots stay empty in wslots.
	if c.opt.SendToReplicas != nil && len(replicaGroups) > 0 {
		if len(rslots) == 0 {
			rslots = make([][]NodeInfo, 16384)
		}
		for _, g := range replicaGroups {
			prepareNodes(g.nodes)
			selectorNodes := g.nodes
			if c.opt.ReadNodeSelector != nil {
				// keep index 0 as the primary position; it has no conn while the primary is missing
				selectorNodes = make(nodes, len(g.nodes)+1)
				copy(selectorNodes[1:], g.nodes)
			}
			for _, slot := range g.slots {
				for i := slot[0]; i <= slot[1] && i >= 0 && i < 16384; i++ {
					if wslots[i] != nil {
						continue
					}
					if c.opt.ReadNodeSelector != nil {
						rslots[i] = selectorNodes
						continue
					}
					rIndex := c.opt.ReplicaSelector(uint16(i), g.nodes)
					if rIndex < 0 || rIndex >= len(g.nodes) {
						rIndex = 0
					}
					rslots[i] = nodes{g.nodes[rIndex]}
				}
			}
		}
	}

	var removes []conn
	var replaced map[conn]conn

	c.mu.Lock()
	// Only retain routes whose advertised owner has an unknown endpoint.
	// Other shards, including ones with no online primary, update immediately.
	retained := make(map[conn]struct{})
	for _, slots := range unknownOwnerSlots(result) {
		for i := max(slots[0], 0); i <= slots[1] && i < 16384; i++ {
			if wslots[i] == nil && c.wslots[i] != nil {
				wslots[i] = c.wslots[i]
				retained[wslots[i]] = struct{}{}
			}
			if c.rslots != nil && (rslots == nil || len(rslots[i]) == 0) {
				if rslots == nil {
					rslots = make([][]NodeInfo, 16384)
				}
				rslots[i] = c.rslots[i]
				for _, node := range rslots[i] {
					retained[node.conn] = struct{}{}
				}
			}
		}
	}
	for addr, cc := range c.conns {
		if _, ok := retained[cc.conn]; ok {
			if _, replaced := conns[addr]; !replaced {
				conns[addr] = cc
			}
		}
	}
	// redirectOrNew may have changed c.conns while the lock was released above.
	// Reconcile here, otherwise the conns it added are dropped without being closed.
	for addr, cc := range c.conns {
		fresh, ok := conns[addr]
		if !ok {
			removes = append(removes, cc.conn)
			continue
		}
		if fresh.conn != cc.conn {
			// Keep the conn redirectOrNew installed here, and close fresh.conn since
			// the AZ() calls above may have already connected it.
			if replaced == nil {
				replaced = make(map[conn]conn, 1)
			}
			replaced[fresh.conn] = cc.conn
			removes = append(removes, fresh.conn)
			fresh.conn = cc.conn
			conns[addr] = fresh
		}
	}
	if replaced != nil {
		for _, g := range append(slices.Collect(maps.Values(groups)), replicaGroups...) {
			hit := false
			for i := range g.nodes {
				if _, ok := replaced[g.nodes[i].conn]; ok {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
			for _, slot := range g.slots {
				for i := slot[0]; i <= slot[1] && i >= 0 && i < 16384; i++ {
					if cc, ok := replaced[wslots[i]]; ok {
						wslots[i] = cc
					}
					if rslots != nil {
						for j := range rslots[i] {
							if cc, ok := replaced[rslots[i][j].conn]; ok {
								rslots[i][j].conn = cc
							}
						}
					}
				}
			}
		}
	}
	c.wslots = wslots
	c.rslots = rslots
	c.unresolved = unresolved
	c.conns = conns
	c.mu.Unlock()

	if len(removes) > 0 {
		go func(removes []conn) {
			time.Sleep(time.Second * 5)
			for _, cc := range removes {
				cc.Close()
			}
		}(removes)
	}

	return nil
}

func (c *clusterClient) clusterRefreshConns() []conn {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.opt.ClusterOption.PreferInitAddressRefresh {
		pending := make([]conn, 0, len(c.conns))
		for _, cc := range c.conns {
			pending = append(pending, cc.conn)
		}
		rand.Shuffle(len(pending), func(i, j int) { pending[i], pending[j] = pending[j], pending[i] })
		return pending
	}

	pending := make([]conn, 0, len(c.opt.InitAddress))
	for _, addr := range c.opt.InitAddress {
		if cc, ok := c.conns[addr]; ok {
			pending = append(pending, cc.conn)
		}
	}
	rand.Shuffle(len(pending), func(i, j int) { pending[i], pending[j] = pending[j], pending[i] })
	return pending
}

func (c *clusterClient) refreshConns(pending []conn, batchDelay time.Duration) (result clusterslots, err error) {
	results := make(chan clusterslots, len(pending))
	preferShards := c.opt.ClusterOption.PreferClusterShards
	for i := 0; i < len(pending); i++ {
		if i&3 == 0 { // batch CLUSTER SLOTS/CLUSTER SHARDS for every 4 connections
			if i > 0 && batchDelay > 0 {
				time.Sleep(batchDelay)
			}
			for j := i; j < i+4 && j < len(pending); j++ {
				go func(c conn, timeout time.Duration, preferShards bool) {
					results <- getClusterSlots(c, timeout, preferShards)
				}(pending[j], c.opt.ConnWriteTimeout, preferShards)
			}
		}
		result = <-results
		err = result.reply.Error()
		if len(result.reply.val.values()) != 0 {
			break
		}
	}
	return result, err
}

func (c *clusterClient) single() (conn conn) {
	return c._pick(cmds.InitSlot, false)
}

func (c *clusterClient) nodes() []string {
	c.mu.RLock()
	nodes := make([]string, 0, len(c.conns))
	for addr := range c.conns {
		nodes = append(nodes, addr)
	}
	c.mu.RUnlock()
	return nodes
}

type nodes []NodeInfo

type group struct {
	nodes nodes
	slots [][2]int64
}

func parseEndpoint(fallback, endpoint string, port int64) string {
	switch endpoint {
	case "":
		endpoint, _, _ = net.SplitHostPort(fallback)
	case "?":
		return ""
	}
	return net.JoinHostPort(endpoint, strconv.FormatInt(port, 10))
}

// topologyField reads the alternating key/value representation without allocating a map.
func topologyField(v RedisMessage, key string) RedisMessage {
	fields := v.values()
	for i := 0; i+1 < len(fields); i += 2 {
		if fields[i].string() == key {
			return fields[i+1]
		}
	}
	return RedisMessage{}
}

func ambiguousShards(reply RedisMessage) bool {
	for _, shard := range reply.values() {
		if ambiguousShard(shard) {
			return true
		}
	}
	return false
}

func ambiguousShard(shard RedisMessage) bool {
	primary, online := 0, 0
	shardNodes, slots := topologyField(shard, "nodes"), topologyField(shard, "slots")
	for _, node := range shardNodes.values() {
		role, health := topologyField(node, "role"), topologyField(node, "health")
		if role.string() == "master" {
			primary++
			if health.string() == "online" {
				online++
			}
		}
	}
	return online > 1 || (primary > 1 && len(slots.values()) == 0)
}

// mergeFallback uses SLOTS only where SHARDS has ambiguous ownership. In
// particular, SLOTS must not restore routes to failed primaries of other shards.
func (s clusterslots) mergeFallback(groups map[string]group, replicas []group, tls bool) (map[string]group, []group) {
	var ambiguous, protected, replaced [16384]bool
	missingMembers := make(map[string]bool)
	missingIDs := make(map[string]bool)
	health := make(map[string]bool)
	healthByID := make(map[string]bool)
	for _, shard := range s.reply.val.values() {
		nodes := topologyField(shard, "nodes")
		slots := topologyField(shard, "slots")
		isAmbiguous := ambiguousShard(shard)
		for _, node := range nodes.values() {
			addr := shardNodeAddr(node, s.addr, tls)
			state, id := topologyField(node, "health"), topologyField(node, "id")
			if addr != "" {
				health[addr] = state.string() == "online"
			}
			if id.string() != "" {
				healthByID[id.string()] = state.string() == "online"
			}
			// A shard with no slot ranges must be identified by its nodes instead.
			if isAmbiguous && len(slots.values()) == 0 {
				if addr != "" {
					missingMembers[addr] = true
				}
				if id.string() != "" {
					missingIDs[id.string()] = true
				}
			}
		}
		ranges := slots.values()
		for i := 0; i+1 < len(ranges); i += 2 {
			for slot := max(ranges[i].intlen, 0); slot <= ranges[i+1].intlen && slot < 16384; slot++ {
				if isAmbiguous {
					ambiguous[slot] = true
				} else {
					protected[slot] = true
				}
			}
		}
	}
	// Node IDs still identify the shard if its hostname changed between replies.
	for _, entry := range s.fallback.values() {
		values := entry.values()
		if len(values) < 3 {
			continue
		}
		for i, node := range values[2:] {
			fields := node.values()
			if len(fields) < 3 {
				continue
			}
			addr := parseEndpoint(s.addr, fields[0].string(), fields[1].intlen)
			id := fields[2].string()
			if online, known := healthByID[id]; known {
				health[addr] = online
			}
			if i == 0 && missingIDs[id] {
				missingMembers[addr] = true
			}
		}
	}
	patches := make(map[string]group)
	for owner, g := range parseSlots(*s.fallback, s.addr) {
		if online, known := health[owner]; known && !online {
			continue
		}
		if !missingMembers[owner] {
			g.slots = filterSlotRanges(g.slots, &ambiguous, true)
		}
		g.slots = filterSlotRanges(g.slots, &protected, false)
		if len(g.slots) == 0 {
			continue
		}
		// Preserve SHARDS health information for replicas in the resolved shard too.
		live := g.nodes[:0]
		for _, node := range g.nodes {
			if online, known := health[node.Addr]; !known || online {
				live = append(live, node)
			}
		}
		g.nodes = live
		patches[owner] = g
		for _, r := range g.slots {
			for slot := max(r[0], 0); slot <= r[1] && slot < 16384; slot++ {
				replaced[slot] = true
			}
		}
	}
	if len(patches) == 0 {
		return groups, replicas
	}
	for owner, g := range groups {
		g.slots = filterSlotRanges(g.slots, &replaced, false)
		if len(g.slots) == 0 {
			delete(groups, owner)
		} else {
			groups[owner] = g
		}
	}
	kept := replicas[:0]
	for _, g := range replicas {
		g.slots = filterSlotRanges(g.slots, &replaced, false)
		if len(g.slots) != 0 {
			kept = append(kept, g)
		}
	}
	for owner, g := range patches {
		if current, ok := groups[owner]; ok {
			current.slots = append(current.slots, g.slots...)
			groups[owner] = current
		} else {
			groups[owner] = g
		}
	}
	return groups, kept
}

func shardNodeAddr(node RedisMessage, fallback string, tls bool) string {
	port, endpoint := topologyField(node, "port"), topologyField(node, "endpoint")
	if tls {
		if tlsPort := topologyField(node, "tls-port"); tlsPort.intlen > 0 {
			port = tlsPort
		}
	}
	return parseEndpoint(fallback, endpoint.string(), port.intlen)
}

// filterSlotRanges keeps the selected (or unselected) portions without changing
// the input ranges. Unaffected groups reuse their existing slice.
func filterSlotRanges(ranges [][2]int64, selected *[16384]bool, keep bool) [][2]int64 {
	unchanged := true
	for _, r := range ranges {
		for slot := max(r[0], 0); slot <= r[1] && slot < 16384; slot++ {
			if selected[slot] != keep {
				unchanged = false
				break
			}
		}
		if !unchanged {
			break
		}
	}
	if unchanged {
		return ranges
	}
	var result [][2]int64
	for _, r := range ranges {
		start := int64(-1)
		end := min(r[1], 16383)
		for slot := max(r[0], 0); slot <= end; slot++ {
			if selected[slot] == keep {
				if start < 0 {
					start = slot
				}
			} else if start >= 0 {
				result = append(result, [2]int64{start, slot - 1})
				start = -1
			}
		}
		if start >= 0 {
			result = append(result, [2]int64{start, end})
		}
	}
	return result
}

func unknownOwnerSlots(reply clusterslots) (ranges [][2]int64) {
	for _, entry := range reply.reply.val.values() {
		if !reply.useShards {
			v := entry.values()
			if len(v) >= 3 {
				owner := v[2].values()
				if len(owner) >= 2 && owner[0].string() == "?" {
					ranges = append(ranges, [2]int64{v[0].intlen, v[1].intlen})
				}
			}
			continue
		}
		shardNodes := topologyField(entry, "nodes")
		for _, node := range shardNodes.values() {
			role, endpoint := topologyField(node, "role"), topologyField(node, "endpoint")
			if role.string() == "master" && endpoint.string() == "?" {
				shardSlots := topologyField(entry, "slots")
				slots := shardSlots.values()
				for i := 0; i+1 < len(slots); i += 2 {
					ranges = append(ranges, [2]int64{slots[i].intlen, slots[i+1].intlen})
				}
				break
			}
		}
	}
	return ranges
}

// parseSlots - map redis slots for each redis nodes/addresses
// defaultAddr is needed in case the node does not know its own IP
func parseSlots(slots RedisMessage, defaultAddr string) map[string]group {
	groups := make(map[string]group, len(slots.values()))
	for _, v := range slots.values() {
		values := v.values()
		if len(values) < 3 {
			continue
		}
		masterValues := values[2].values()
		if len(masterValues) < 2 {
			continue
		}
		master := parseEndpoint(defaultAddr, masterValues[0].string(), masterValues[1].intlen)
		if master == "" {
			continue
		}
		g, ok := groups[master]
		if !ok {
			g.slots = make([][2]int64, 0)
			g.nodes = make(nodes, 0, len(values)-2)
			for i := 2; i < len(values); i++ {
				nodeValues := values[i].values()
				if len(nodeValues) < 2 {
					continue
				}
				if dst := parseEndpoint(defaultAddr, nodeValues[0].string(), nodeValues[1].intlen); dst != "" {
					g.nodes = append(g.nodes, NodeInfo{Addr: dst})
				}
			}
		}
		g.slots = append(g.slots, [2]int64{values[0].intlen, values[1].intlen})
		groups[master] = g
	}
	return groups
}

// parseShards - map redis shards for each redis nodes/addresses
// defaultAddr is needed in case the node does not know its own IP
// Shards with advertised slots, online replicas, and no online primary are
// reported in replicaGroups.
func parseShards(shards RedisMessage, defaultAddr string, tls bool) (map[string]group, []group) {
	groups := make(map[string]group, len(shards.values()))
	var replicaGroups []group
	for _, v := range shards.values() {
		m := -1
		shard, _ := v.AsMap()
		shardSlots := shard["slots"]
		shardNodes := shard["nodes"]
		slots := shardSlots.values()
		_nodes := shardNodes.values()
		g := group{
			nodes: make(nodes, 0, len(_nodes)),
			slots: make([][2]int64, len(slots)/2),
		}
		for i := range g.slots {
			g.slots[i][0], _ = slots[i*2].AsInt64()
			g.slots[i][1], _ = slots[i*2+1].AsInt64()
		}
		for _, n := range _nodes {
			dict, _ := n.AsMap()
			if dictHealth := dict["health"]; dictHealth.string() != "online" {
				continue
			}
			port := dict["port"].intlen
			if tls && dict["tls-port"].intlen > 0 {
				port = dict["tls-port"].intlen
			}
			dictEndpoint := dict["endpoint"]
			if dst := parseEndpoint(defaultAddr, dictEndpoint.string(), port); dst != "" {
				if dictRole := dict["role"]; dictRole.string() == "master" {
					m = len(g.nodes)
				}
				g.nodes = append(g.nodes, NodeInfo{Addr: dst})
			}
		}
		if m >= 0 {
			g.nodes[0], g.nodes[m] = g.nodes[m], g.nodes[0]
			groups[g.nodes[0].Addr] = g
		} else if len(g.slots) > 0 && len(g.nodes) > 0 {
			replicaGroups = append(replicaGroups, g)
		}
	}
	return groups, replicaGroups
}

func (c *clusterClient) runClusterTopologyRefreshment() {
	ticker := time.NewTicker(c.opt.ClusterOption.ShardsRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			c.lazyRefresh()
		}
	}
}

func (c *clusterClient) _pick(slot uint16, toReplica bool) (p conn) {
	c.mu.RLock()
	if slot == cmds.InitSlot {
		for _, cc := range c.conns {
			p = cc.conn
			break
		}
	} else if toReplica && c.rslots != nil {
		if nodes := c.rslots[slot]; len(nodes) > 0 {
			p = nodes[selectReadNode(slot, nodes, c.opt.ReadNodeSelector)].conn
		}
	} else {
		p = c.wslots[slot]
	}
	c.mu.RUnlock()
	return p
}

// selectReadNode returns the selected index, falling back to the first node with a conn.
// nodes[0] has no conn when its shard has no online primary.
func selectReadNode(slot uint16, nodes nodes, selector ReadNodeSelectorFunc) int {
	rIndex := 0
	if selector != nil {
		rIndex = selector(slot, nodes)
	}
	if rIndex >= 0 && rIndex < len(nodes) && nodes[rIndex].conn != nil {
		return rIndex
	}
	for i := range nodes {
		if nodes[i].conn != nil {
			return i
		}
	}
	return 0
}

func (c *clusterClient) pick(ctx context.Context, slot uint16, toReplica bool) (p conn, err error) {
	if p = c._pick(slot, toReplica); p != nil {
		return p, nil
	}
	for {
		if err = c.refresh(ctx); err != nil {
			return nil, err
		}
		if p = c._pick(slot, toReplica); p != nil {
			return p, nil
		}
		if err = c.waitForPrimary(ctx, func() bool {
			p = c._pick(slot, toReplica)
			return p != nil
		}, slot); err != nil {
			return nil, err
		}
		if p != nil {
			return p, nil
		}
	}
}

// noSlotRetryInterval is the pause between topology refreshes while waiting for a primary.
const noSlotRetryInterval = 100 * time.Millisecond

// waitForPrimary pauses before the next refresh when every slot without a route belongs to a
// shard that has no online primary yet. Nothing has been sent at this point.
func (c *clusterClient) waitForPrimary(ctx context.Context, repick func() bool, slots ...uint16) error {
	if !c.retry || !c.unresolvedOnly(slots) {
		// A refresh or MOVED may have supplied a route since the failed pick.
		if repick() {
			return nil
		}
		return ErrNoSlot
	}
	timer := time.NewTimer(noSlotRetryInterval)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stopCh:
		return ErrClosing
	}
	// The timer can fire at the same time as cancellation or client shutdown.
	// Recheck both before allowing another topology refresh.
	if err := ctx.Err(); err != nil {
		return err
	}
	if atomic.LoadUint32(&c.stop) != 0 {
		return ErrClosing
	}
	return nil
}

// unresolvedOnly reports whether every slot without a primary is advertised by a shard that has no online primary.
func (c *clusterClient) unresolvedOnly(slots []uint16) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.unresolved == nil {
		return false
	}
	found := false
	for _, slot := range slots {
		if slot == cmds.InitSlot || c.wslots[slot] != nil {
			continue
		}
		advertised := false
		for _, r := range c.unresolved {
			if int64(slot) >= r[0] && int64(slot) <= r[1] {
				advertised = true
				break
			}
		}
		if !advertised {
			return false
		}
		found = true
	}
	return found
}

func (c *clusterClient) redirectOrNew(addr string, prev conn, slot uint16, mode RedirectMode) conn {
	c.mu.RLock()
	cc := c.conns[addr]
	stale := cc.conn != nil && c.learnsFrom(prev, slot, mode) && !c.routesTo(slot, cc.conn)
	c.mu.RUnlock()
	if cc.conn != nil && prev != cc.conn {
		if stale {
			// MOVED is authoritative for the slot. Remember the new owner, as the branches below do,
			// so the following commands for the slot go there directly instead of being redirected
			// again until the next topology refresh. Check again under the write lock, since another
			// redirect or a refresh may have changed the route meanwhile.
			c.mu.Lock()
			if c.conns[addr].conn == cc.conn && c.learnsFrom(prev, slot, mode) {
				c.routeMoved(slot, addr, cc.conn)
			}
			c.mu.Unlock()
		}
		return cc.conn
	}
	c.mu.Lock()
	if atomic.LoadUint32(&c.stop) != 0 {
		// Close may have closed the conns already, so install none, as nothing would close it: the command goes
		// back to prev and fails with ErrClosing.
		c.mu.Unlock()
		return prev
	}
	if cc = c.conns[addr]; cc.conn == nil {
		p := c.connFn(addr, c.opt)
		cc = connrole{conn: p}
		c.conns[addr] = cc
		if mode == RedirectMove && slot != cmds.InitSlot {
			c.routeMoved(slot, addr, p)
		}
	} else if prev == cc.conn {
		// try reconnection if the MOVED redirects to the same host,
		// because the same hostname may actually be resolved into another destination
		// depending on the fail-over implementation. ex: AWS MemoryDB's resize process.
		go func(prev conn) {
			time.Sleep(time.Second * 5)
			prev.Close()
		}(prev)
		p := c.connFn(addr, c.opt)
		cc = connrole{conn: p}
		c.conns[addr] = cc
		if mode == RedirectMove && slot != cmds.InitSlot { // MOVED should always point to the primary.
			c.routeMoved(slot, addr, p)
		}
	} else if c.learnsFrom(prev, slot, mode) && !c.routesTo(slot, cc.conn) {
		// another redirect connected to addr after the check above
		c.routeMoved(slot, addr, cc.conn)
	}
	c.mu.Unlock()
	return cc.conn
}

// learnsFrom reports whether a MOVED reply that prev sent for slot should route the slot to a node the client is
// already connected to. Not with ReplicaOnly, where the slot map points to replicas, which get the writes too, so such
// a MOVED is usually a replica naming its primary. And only while the slot is still routed through prev, for its
// writes or its reads, so that a late reply doesn't replace a route that another redirect or a refresh has updated
// since. c.mu must be held, at least for reading.
func (c *clusterClient) learnsFrom(prev conn, slot uint16, mode RedirectMode) bool {
	if mode != RedirectMove || slot == cmds.InitSlot || c.replicaOnly() {
		return false
	}
	if c.wslots[slot] == prev {
		return true
	}
	if c.rslots != nil && c.opt.SendToReplicas != nil {
		for _, n := range c.rslots[slot] {
			if n.conn == prev {
				return true
			}
		}
	}
	return false
}

// routeMoved routes slot to cc, the primary at addr named by a MOVED reply, until the next topology refresh. When
// reads are sent to replicas, they follow it too: the replicas known for the slot may no longer serve it, and those
// of the node named by MOVED are only known after the refresh. c.mu must be held.
func (c *clusterClient) routeMoved(slot uint16, addr string, cc conn) {
	c.wslots[slot] = cc
	if c.rslots != nil && c.opt.SendToReplicas != nil {
		c.rslots[slot] = nodes{{Addr: addr, conn: cc}}
	}
}

// routesTo reports whether slot is already routed to cc as routeMoved routes it: its writes, and its reads when they
// are sent to replicas. c.mu must be held, at least for reading.
func (c *clusterClient) routesTo(slot uint16, cc conn) bool {
	if c.wslots[slot] != cc {
		return false
	}
	if c.rslots != nil && c.opt.SendToReplicas != nil {
		return len(c.rslots[slot]) == 1 && c.rslots[slot][0].conn == cc
	}
	return true
}

// replicaOnly reports whether the client was configured with ReplicaOnly, so that wslots points to replicas. A client
// with SendToReplicas has ReplicaOnly set in its copy of the options too, to dial every connection with READONLY, but
// its wslots points to primaries.
func (c *clusterClient) replicaOnly() bool {
	return c.opt.ReplicaOnly && c.opt.SendToReplicas == nil
}

func (c *clusterClient) B() Builder {
	return c.cmd
}

func (c *clusterClient) Do(ctx context.Context, cmd Completed) (resp RedisResult) {
	if resp = c.do(ctx, cmd); resp.NonRedisError() == nil { // not recycle cmds if error, since cmds may be used later in the pipe.
		cmds.PutCompleted(cmd)
	}
	return resp
}

func (c *clusterClient) do(ctx context.Context, cmd Completed) (resp RedisResult) {
	attempts := 1
	redirects := 0
retry:
	cc, err := c.pick(ctx, cmd.Slot(), c.toReplica(cmd))
	if err != nil {
		return NewErrorResult(err)
	}
	resp = cc.Do(ctx, cmd)
	if resp.NonRedisError() == errConnExpired {
		goto retry
	}
process:
	switch addr, mode := c.shouldRefreshRetry(resp.Error(), ctx); mode {
	case RedirectMove:
		redirects++
		if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
			return resp
		}
		ncc := c.redirectOrNew(addr, cc, cmd.Slot(), mode)
	recover1:
		resp = ncc.Do(ctx, cmd)
		if resp.NonRedisError() == errConnExpired {
			goto recover1
		}
		goto process
	case RedirectAsk:
		redirects++
		if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
			return resp
		}
		ncc := c.redirectOrNew(addr, cc, cmd.Slot(), mode)
	recover2:
		results := ncc.DoMulti(ctx, cmds.AskingCmd, cmd)
		resp = results.s[1]
		if resp.NonRedisError() == errConnExpired {
			goto recover2
		}
		resultsp.Put(results)
		goto process
	case RedirectRetry:
		if c.retry && cmd.IsRetryable() {
			shouldRetry := c.retryHandler.WaitOrSkipRetry(ctx, attempts, cmd, resp.Error())
			if shouldRetry {
				attempts++
				goto retry
			}
		}
	}
	if c.isClosingRedirect(resp) {
		return NewErrorResult(ErrClosing)
	}
	return resp
}

func (c *clusterClient) toReplica(cmd Completed) bool {
	if c.opt.SendToReplicas != nil {
		return c.opt.SendToReplicas(cmd)
	}
	return false
}

func (c *clusterClient) _pickMulti(multi []Completed) (retries *connretry, init bool) {
	last := cmds.InitSlot

	for _, cmd := range multi {
		if cmd.Slot() == cmds.InitSlot {
			init = true
			break
		}
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	count := conncountp.Get(len(c.conns), len(c.conns))

	if !init && c.rslots != nil && c.opt.SendToReplicas != nil {
		var bm bitmap
		itor := make(map[int]int)
		bm.Init(len(multi))
		for i, cmd := range multi {
			var cc conn
			slot := cmd.Slot()
			if c.opt.SendToReplicas(cmd) {
				if nodes := c.rslots[slot]; len(nodes) > 0 {
					bm.Set(i)
					rIndex := selectReadNode(slot, nodes, c.opt.ReadNodeSelector)
					if rIndex != 0 { // the default itor[i] is 0
						itor[i] = rIndex
					}
					cc = nodes[rIndex].conn
				}
			} else {
				cc = c.wslots[slot]
			}
			if cc == nil {
				return nil, false
			}
			count.m[cc]++
		}

		retries = connretryp.Get(len(count.m), len(count.m))
		for cc, n := range count.m {
			retries.m[cc] = retryp.Get(0, n)
		}
		conncountp.Put(count)

		for i, cmd := range multi {
			var cc conn
			if bm.Get(i) {
				cc = c.rslots[cmd.Slot()][itor[i]].conn
			} else {
				cc = c.wslots[cmd.Slot()]
			}
			re := retries.m[cc]
			re.commands = append(re.commands, cmd)
			re.cIndexes = append(re.cIndexes, i)
		}
		return retries, init
	}

	inits := 0
	for _, cmd := range multi {
		if cmd.Slot() == cmds.InitSlot {
			inits++
			continue
		}
		if last == cmds.InitSlot {
			last = cmd.Slot()
		} else if init && last != cmd.Slot() {
			panic(panicMixCxSlot)
		}
		cc := c.wslots[cmd.Slot()]
		if cc == nil {
			return nil, false
		}
		count.m[cc]++
	}

	if last == cmds.InitSlot {
		// if all commands have no slots, such as INFO, we pick a non-nil slot.
		for i, cc := range &c.wslots {
			if cc != nil {
				last = uint16(i)
				count.m[cc] = inits
				break
			}
		}
		if last == cmds.InitSlot {
			return nil, false
		}
	} else if init {
		cc := c.wslots[last]
		count.m[cc] += inits
	}

	retries = connretryp.Get(len(count.m), len(count.m))
	for cc, n := range count.m {
		retries.m[cc] = retryp.Get(0, n)
	}
	conncountp.Put(count)

	for i, cmd := range multi {
		var cc conn
		if cmd.Slot() != cmds.InitSlot {
			cc = c.wslots[cmd.Slot()]
		} else {
			cc = c.wslots[last]
		}
		re := retries.m[cc]
		re.commands = append(re.commands, cmd)
		re.cIndexes = append(re.cIndexes, i)
	}
	return retries, init
}

func (c *clusterClient) pickMulti(ctx context.Context, multi []Completed) (*connretry, bool, error) {
	conns, hasInit := c._pickMulti(multi)
	if conns != nil {
		return conns, hasInit, nil
	}
	for {
		if err := c.refresh(ctx); err != nil {
			return nil, false, err
		}
		if conns, hasInit = c._pickMulti(multi); conns != nil {
			return conns, hasInit, nil
		}
		slots := make([]uint16, len(multi))
		for i, cmd := range multi {
			slots[i] = cmd.Slot()
		}
		if err := c.waitForPrimary(ctx, func() bool {
			conns, hasInit = c._pickMulti(multi)
			return conns != nil
		}, slots...); err != nil {
			return nil, false, err
		}
		if conns != nil {
			return conns, hasInit, nil
		}
	}
}

func isMulti(cmd Completed) bool {
	return len(cmd.Commands()) == 1 && cmd.Commands()[0] == "MULTI"
}
func isExec(cmd Completed) bool {
	return len(cmd.Commands()) == 1 && cmd.Commands()[0] == "EXEC"
}

// endsTransaction identifies replies that close an open transaction during lifetime recovery.
func endsTransaction(cmd Completed, resp RedisResult) bool {
	if args := cmd.Commands(); len(args) > 0 {
		switch strings.ToUpper(args[0]) {
		case "EXEC":
			// Valkey also aborts the transaction when EXEC has the wrong arity.
			return true
		case "DISCARD", "RESET":
			return len(args) == 1 && resp.Error() == nil
		}
	}
	return false
}

func (c *clusterClient) doresultfn(
	ctx context.Context, results *redisresults, retries *connretry, mu *sync.Mutex, cc conn, cIndexes []int, commands []Completed, resps []RedisResult, attempts int, hasInit bool,
) (clean bool) {
	mi := -1
	ei := -1
	clean = true
	for i, resp := range resps {
		clean = clean && resp.NonRedisError() == nil
		ii := cIndexes[i]
		cm := commands[i]
		results.s[ii] = resp
		addr, mode := c.shouldRefreshRetry(resp.Error(), ctx)
		if c.isClosingRedirect(resp) {
			results.s[ii] = NewErrorResult(ErrClosing)
		}
		if mode != RedirectNone {
			nc := cc
			retryDelay := time.Duration(-1)
			if mode == RedirectRetry {
				if !c.retry || !cm.IsRetryable() {
					continue
				}
				retryDelay = c.retryHandler.RetryDelay(attempts, cm, resp.Error())
			} else {
				nc = c.redirectOrNew(addr, cc, cm.Slot(), mode)
			}
			if hasInit && ei < i { // find out if there is a transaction block or not.
				for mi = i; mi >= 0 && !isMulti(commands[mi]) && !isExec(commands[mi]); mi-- {
				}
				for ei = i; ei < len(commands) && !isMulti(commands[ei]) && !isExec(commands[ei]); ei++ {
				}
				if mi >= 0 && ei < len(commands) && isMulti(commands[mi]) && isExec(commands[ei]) && resps[mi].val.string() == ok { // a transaction is found.
					mu.Lock()
					retries.Redirects++
					nr := retries.m[nc]
					if nr == nil {
						nr = retryp.Get(0, len(commands))
						retries.m[nc] = nr
					}
					for i := mi; i <= ei; i++ {
						ii := cIndexes[i]
						cm := commands[i]
						if mode == RedirectAsk {
							nr.aIndexes = append(nr.aIndexes, ii)
							nr.cAskings = append(nr.cAskings, cm)
						} else {
							nr.cIndexes = append(nr.cIndexes, ii)
							nr.commands = append(nr.commands, cm)
						}
					}
					mu.Unlock()
					continue // the transaction has been added to the retries, go to the next cmd.
				}
			}
			if hasInit && mi < i && i < ei && mi >= 0 && isMulti(commands[mi]) {
				continue // the current cmd is in the processed transaction and has been added to the retries.
			}
			mu.Lock()
			if mode != RedirectRetry {
				retries.Redirects++
			}
			if mode == RedirectRetry && retryDelay >= 0 {
				retries.RetryDelay = max(retries.RetryDelay, retryDelay)
			}
			nr := retries.m[nc]
			if nr == nil {
				nr = retryp.Get(0, len(commands))
				retries.m[nc] = nr
			}
			if mode == RedirectAsk {
				nr.aIndexes = append(nr.aIndexes, ii)
				nr.cAskings = append(nr.cAskings, cm)
			} else {
				nr.cIndexes = append(nr.cIndexes, ii)
				nr.commands = append(nr.commands, cm)
			}
			mu.Unlock()
		}
	}
	return clean
}

// rebucketRetries re-picks the non-ASK portion of retries.m against the
// current slot map. Called after WaitForRetry so lazyRefresh has had time to
// converge on a live replica or the primary. ASK sub-buckets (cAskings /
// aIndexes) stay pinned to the conn that redirectOrNew already selected.
// A MULTI..EXEC transaction span is moved as a unit to _pick(slot, false)
// (the primary) so a transaction never splits across two conns.
func (c *clusterClient) rebucketRetries(retries *connretry) {
	type moved struct {
		nc     conn
		cIndex int
		cmd    Completed
	}
	var moves []moved
	// prev is the last conn we re-picked. Keyless commands (InitSlot) have no
	// slot to route by, so instead of letting _pick return an arbitrary conn
	// per command we consolidate them onto prev, keeping the retry round on
	// fewer conns.
	var prev conn
	for oldConn, nr := range retries.m {
		if len(nr.commands) == 0 {
			continue
		}
		n := len(nr.commands)
		keepIdx := nr.cIndexes[:0]
		keepCmd := nr.commands[:0]
		for i := 0; i < n; {
			if !isMulti(nr.commands[i]) {
				cmd := nr.commands[i]
				var nc conn
				if cmd.Slot() == cmds.InitSlot {
					nc = prev
				}
				if nc == nil {
					nc = c._pick(cmd.Slot(), c.toReplica(cmd))
				}
				if nc == nil || nc == oldConn {
					keepIdx = append(keepIdx, nr.cIndexes[i])
					keepCmd = append(keepCmd, cmd)
				} else {
					moves = append(moves, moved{nc: nc, cIndex: nr.cIndexes[i], cmd: cmd})
				}
				if nc != nil {
					prev = nc
				}
				i++
				continue
			}
			// Find the matching EXEC. If the bucket only holds a partial
			// span (which can happen if the original MULTI reply was not
			// OK), no EXEC is found and the span runs to the end of the
			// bucket instead; either way, keep the span intact.
			j := i + 1
			for j < n && !isExec(nr.commands[j]) {
				j++
			}
			if j == n {
				j = n - 1
			}
			// Pick a slot for the whole span. MULTI/EXEC carry InitSlot, so
			// prefer the slot of a real key inside the span.
			spanSlot := nr.commands[i].Slot()
			for k := i; k <= j; k++ {
				if s := nr.commands[k].Slot(); s != cmds.InitSlot {
					spanSlot = s
					break
				}
			}
			nc := c._pick(spanSlot, false)
			if nc == nil {
				nc = oldConn
			}
			if nc == oldConn {
				for k := i; k <= j; k++ {
					keepIdx = append(keepIdx, nr.cIndexes[k])
					keepCmd = append(keepCmd, nr.commands[k])
				}
			} else {
				for k := i; k <= j; k++ {
					moves = append(moves, moved{nc: nc, cIndex: nr.cIndexes[k], cmd: nr.commands[k]})
				}
			}
			prev = nc // always a primary (or live oldConn), safe to reuse
			i = j + 1
		}
		nr.cIndexes = keepIdx
		nr.commands = keepCmd
		if len(nr.cIndexes) == 0 && len(nr.cAskings) == 0 {
			retryp.Put(nr)
			delete(retries.m, oldConn)
		}
	}
	for _, mv := range moves {
		nr := retries.m[mv.nc]
		if nr == nil {
			nr = retryp.Get(0, 1)
			retries.m[mv.nc] = nr
		}
		nr.cIndexes = append(nr.cIndexes, mv.cIndex)
		nr.commands = append(nr.commands, mv.cmd)
	}
}

func (c *clusterClient) doretry(
	ctx context.Context, cc conn, results *redisresults, retries *connretry, re *retry, mu *sync.Mutex, wg *sync.WaitGroup, attempts int, hasInit bool,
) {
	clean := true
	if len(re.commands) != 0 {
		resps := cc.DoMulti(ctx, re.commands...)
		if c.hasLftm {
			var ml []Completed
		recover:
			ml = ml[:0]
			txIdx := -1 // -1 means no open transaction.
			for i, resp := range resps.s {
				if resp.NonRedisError() == errConnExpired {
					if txIdx >= 0 {
						ml = re.commands[txIdx:]
					} else {
						ml = re.commands[i:]
					}
					break
				}
				if isMulti(re.commands[i]) && resp.Error() == nil {
					txIdx = i
				} else if txIdx >= 0 && endsTransaction(re.commands[i], resp) {
					txIdx = -1
				}
			}
			if len(ml) > 0 {
				rs := cc.DoMulti(ctx, ml...).s
				resps.s = append(resps.s[:len(resps.s)-len(rs)], rs...)
				goto recover
			}
		}
		clean = c.doresultfn(ctx, results, retries, mu, cc, re.cIndexes, re.commands, resps.s, attempts, hasInit)
		resultsp.Put(resps)
	}
	if len(re.cAskings) != 0 {
		resps := c.askingMulti(cc, ctx, re.cAskings)
		clean = c.doresultfn(ctx, results, retries, mu, cc, re.aIndexes, re.cAskings, resps.s, attempts, hasInit) && clean
		resultsp.Put(resps)
	}
	if clean {
		retryp.Put(re)
	}
	wg.Done()
}

func (c *clusterClient) DoMulti(ctx context.Context, multi ...Completed) []RedisResult {
	if len(multi) == 0 {
		return nil
	}

	retries, hasInit, err := c.pickMulti(ctx, multi)
	if err != nil {
		return fillErrs(len(multi), err)
	}
	defer connretryp.Put(retries)

	var wg sync.WaitGroup
	var mu sync.Mutex

	results := resultsp.Get(len(multi), len(multi))

	attempts := 1
	redirects := 0

retry:
	retries.RetryDelay = -1 // Assume no retry. Because a client retry flag can be set to false.

	var cc1 conn
	var re1 *retry
	wg.Add(len(retries.m))
	mu.Lock()
	for cc, re := range retries.m {
		delete(retries.m, cc)
		cc1 = cc
		re1 = re
		break
	}
	for cc, re := range retries.m {
		delete(retries.m, cc)
		go c.doretry(ctx, cc, results, retries, re, &mu, &wg, attempts, hasInit)
	}
	mu.Unlock()
	c.doretry(ctx, cc1, results, retries, re1, &mu, &wg, attempts, hasInit)
	wg.Wait()

	if len(retries.m) != 0 {
		if retries.Redirects > 0 {
			redirects++
			if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
				return results.s
			}
			retries.Redirects = 0
			goto retry
		}
		if retries.RetryDelay >= 0 {
			c.retryHandler.WaitForRetry(ctx, retries.RetryDelay)
			c.rebucketRetries(retries)
			attempts++
			goto retry
		}
	}

	for i, cmd := range multi {
		if results.s[i].NonRedisError() == nil {
			cmds.PutCompleted(cmd)
		}
	}
	return results.s
}

func fillErrs(n int, err error) (results []RedisResult) {
	results = resultsp.Get(n, n).s
	for i := range results {
		results[i] = NewErrorResult(err)
	}
	return results
}

func (c *clusterClient) doCache(ctx context.Context, cmd Cacheable, ttl time.Duration) (resp RedisResult) {
	attempts := 1
	redirects := 0

retry:
	cc, err := c.pick(ctx, cmd.Slot(), c.toReplica(Completed(cmd)))
	if err != nil {
		return NewErrorResult(err)
	}
	resp = cc.DoCache(ctx, cmd, ttl)
	if resp.NonRedisError() == errConnExpired {
		goto retry
	}
process:
	switch addr, mode := c.shouldRefreshRetry(resp.Error(), ctx); mode {
	case RedirectMove:
		redirects++
		if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
			return resp
		}
		ncc := c.redirectOrNew(addr, cc, cmd.Slot(), mode)
	recover:
		resp = ncc.DoCache(ctx, cmd, ttl)
		if resp.NonRedisError() == errConnExpired {
			goto recover
		}
		goto process
	case RedirectAsk:
		redirects++
		if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
			return resp
		}
		results := c.askingMultiCache(c.redirectOrNew(addr, cc, cmd.Slot(), mode), ctx, []CacheableTTL{CT(cmd, ttl)})
		resp = results.s[0]
		resultsp.Put(results)
		goto process
	case RedirectRetry:
		if c.retry {
			shouldRetry := c.retryHandler.WaitOrSkipRetry(ctx, attempts, Completed(cmd), resp.Error())
			if shouldRetry {
				attempts++
				goto retry
			}
		}
	}
	if c.isClosingRedirect(resp) {
		return NewErrorResult(ErrClosing)
	}
	return resp
}

func (c *clusterClient) DoCache(ctx context.Context, cmd Cacheable, ttl time.Duration) (resp RedisResult) {
	resp = c.doCache(ctx, cmd, ttl)
	if err := resp.NonRedisError(); err == nil || err == ErrDoCacheAborted {
		cmds.PutCacheable(cmd)
	}
	return resp
}

func (c *clusterClient) askingMulti(cc conn, ctx context.Context, multi []Completed) *redisresults {
	var inTx bool
	commands := make([]Completed, 0, len(multi)*2)
	for _, cmd := range multi {
		if inTx {
			commands = append(commands, cmd)
			inTx = !isExec(cmd)
		} else {
			commands = append(commands, cmds.AskingCmd, cmd)
			inTx = isMulti(cmd)
		}
	}
	results := resultsp.Get(0, len(multi))
	resps := cc.DoMulti(ctx, commands...)
	if c.hasLftm {
		var ml []Completed
	recover:
		ml = ml[:0]
		var askingIdx int
		for i, resp := range resps.s {
			if commands[i] == cmds.AskingCmd {
				askingIdx = i
			}
			if resp.NonRedisError() == errConnExpired {
				ml = commands[askingIdx:]
				break
			}
		}
		if len(ml) > 0 {
			rs := cc.DoMulti(ctx, ml...).s
			resps.s = append(resps.s[:len(resps.s)-len(rs)], rs...)
			goto recover
		}
	}
	for i, resp := range resps.s {
		if commands[i] != cmds.AskingCmd {
			results.s = append(results.s, resp)
		}
	}
	resultsp.Put(resps)
	return results
}

func (c *clusterClient) askingMultiCache(cc conn, ctx context.Context, multi []CacheableTTL) *redisresults {
	// Runs on the ASK-target (cc); origin's Flight slot was cancelled
	// on -ASK. ASK-target's read loop populates its own cache as a
	// pre-warm. All-or-nothing: stride-3 only when every cmd is tagged.
	skipMultiExec := true
	for _, ct := range multi {
		if !cmds.IsStaticTTL(Completed(ct.Cmd)) {
			skipMultiExec = false
			break
		}
	}
	var (
		commands []Completed
		stride   int
		offset   int
	)
	if skipMultiExec {
		// [OPT_IN, ASKING, cmd]
		stride = 3
		offset = 2
		commands = make([]Completed, 0, len(multi)*stride)
		for _, cmd := range multi {
			commands = append(commands, cc.OptInCmd(), cmds.AskingCmd, Completed(cmd.Cmd))
		}
	} else {
		// [OPT_IN, ASKING, MULTI, PTTL, cmd, EXEC]; tag stripped so the
		// static-TTL gate cannot fire on "QUEUED" inside MULTI/EXEC.
		stride = 6
		offset = 5
		commands = make([]Completed, 0, len(multi)*stride)
		for _, cmd := range multi {
			ck, _ := cmds.CacheKey(cmd.Cmd)
			cmds.ClearStaticTTL(&cmd.Cmd)
			commands = append(commands, cc.OptInCmd(), cmds.AskingCmd, cmds.MultiCmd, cmds.NewCompleted([]string{"PTTL", ck}), Completed(cmd.Cmd), cmds.ExecCmd)
		}
	}
	results := resultsp.Get(0, len(multi))
	resps := cc.DoMulti(ctx, commands...)
	if c.hasLftm {
		var ml []Completed
	recover:
		ml = ml[:0]
		for i := offset; i < len(resps.s); i += stride {
			if resps.s[i].NonRedisError() == errConnExpired {
				ml = commands[i-offset:]
				break
			}
		}
		if len(ml) > 0 {
			rs := cc.DoMulti(ctx, ml...).s
			resps.s = append(resps.s[:len(resps.s)-len(rs)], rs...)
			goto recover
		}
	}
	if skipMultiExec {
		// Cmd reply is the user-visible result directly (no EXEC unwrap).
		for i := offset; i < len(resps.s); i += stride {
			results.s = append(results.s, resps.s[i])
		}
	} else {
		for i := offset; i < len(resps.s); i += stride {
			if arr, err := resps.s[i].ToArray(); err != nil {
				if preErr := resps.s[i-1].Error(); preErr != nil { // if {Cmd} get a RedisError
					err = preErr
				}
				results.s = append(results.s, NewErrorResult(err))
			} else {
				results.s = append(results.s, NewResult(arr[len(arr)-1], nil))
			}
		}
	}
	resultsp.Put(resps)
	return results
}

func (c *clusterClient) _pickMultiCache(multi []CacheableTTL) *connretrycache {
	c.mu.RLock()
	defer c.mu.RUnlock()

	count := conncountp.Get(len(c.conns), len(c.conns))
	if c.opt.SendToReplicas == nil || c.rslots == nil {
		for _, cmd := range multi {
			p := c.wslots[cmd.Cmd.Slot()]
			if p == nil {
				return nil
			}
			count.m[p]++
		}

		retries := connretrycachep.Get(len(count.m), len(count.m))
		for cc, n := range count.m {
			retries.m[cc] = retrycachep.Get(0, n)
		}
		conncountp.Put(count)

		for i, cmd := range multi {
			cc := c.wslots[cmd.Cmd.Slot()]
			re := retries.m[cc]
			re.commands = append(re.commands, cmd)
			re.cIndexes = append(re.cIndexes, i)
		}

		return retries
	} else {
		var destination []conn
		var stackDestination [32]conn
		if len(multi) <= len(stackDestination) {
			destination = stackDestination[:len(multi)]
		} else {
			destination = make([]conn, len(multi))
		}
		for i, cmd := range multi {
			var p conn
			slot := cmd.Cmd.Slot()
			if c.opt.SendToReplicas(Completed(cmd.Cmd)) {
				if nodes := c.rslots[slot]; len(nodes) > 0 {
					p = nodes[selectReadNode(slot, nodes, c.opt.ReadNodeSelector)].conn
				}
			} else {
				p = c.wslots[slot]
			}
			if p == nil {
				return nil
			}
			destination[i] = p
			count.m[p]++
		}

		retries := connretrycachep.Get(len(count.m), len(count.m))
		for cc, n := range count.m {
			retries.m[cc] = retrycachep.Get(0, n)
		}
		conncountp.Put(count)

		for i, cmd := range multi {
			cc := destination[i]
			re := retries.m[cc]
			re.commands = append(re.commands, cmd)
			re.cIndexes = append(re.cIndexes, i)
		}

		return retries
	}
}

func (c *clusterClient) pickMultiCache(ctx context.Context, multi []CacheableTTL) (*connretrycache, error) {
	conns := c._pickMultiCache(multi)
	if conns != nil {
		return conns, nil
	}
	for {
		if err := c.refresh(ctx); err != nil {
			return nil, err
		}
		if conns = c._pickMultiCache(multi); conns != nil {
			return conns, nil
		}
		slots := make([]uint16, len(multi))
		for i, cmd := range multi {
			slots[i] = cmd.Cmd.Slot()
		}
		if err := c.waitForPrimary(ctx, func() bool {
			conns = c._pickMultiCache(multi)
			return conns != nil
		}, slots...); err != nil {
			return nil, err
		}
		if conns != nil {
			return conns, nil
		}
	}
}

func (c *clusterClient) resultcachefn(
	ctx context.Context, results *redisresults, retries *connretrycache, mu *sync.Mutex, cc conn, cIndexes []int, commands []CacheableTTL, resps []RedisResult, attempts int,
) (clean bool) {
	clean = true
	for i, resp := range resps {
		clean = clean && resp.NonRedisError() == nil
		ii := cIndexes[i]
		cm := commands[i]
		results.s[ii] = resp
		addr, mode := c.shouldRefreshRetry(resp.Error(), ctx)
		if c.isClosingRedirect(resp) {
			results.s[ii] = NewErrorResult(ErrClosing)
		}
		if mode != RedirectNone {
			nc := cc
			retryDelay := time.Duration(-1)
			if mode == RedirectRetry {
				if !c.retry {
					continue
				}
				retryDelay = c.retryHandler.RetryDelay(attempts, Completed(cm.Cmd), resp.Error())
			} else {
				nc = c.redirectOrNew(addr, cc, cm.Cmd.Slot(), mode)
			}
			mu.Lock()
			if mode != RedirectRetry {
				retries.Redirects++
			}
			if mode == RedirectRetry && retryDelay >= 0 {
				retries.RetryDelay = max(retries.RetryDelay, retryDelay)
			}
			nr := retries.m[nc]
			if nr == nil {
				nr = retrycachep.Get(0, len(commands))
				retries.m[nc] = nr
			}
			if mode == RedirectAsk {
				nr.aIndexes = append(nr.aIndexes, ii)
				nr.cAskings = append(nr.cAskings, cm)
			} else {
				nr.cIndexes = append(nr.cIndexes, ii)
				nr.commands = append(nr.commands, cm)
			}
			mu.Unlock()
		}
	}
	return clean
}

// rebucketRetriesCache mirrors rebucketRetries for the DoMultiCache path.
// Cacheable commands never contain MULTI/EXEC so the transaction pinning
// is omitted, but the ASK-preservation and empty-bucket cleanup match.
func (c *clusterClient) rebucketRetriesCache(retries *connretrycache) {
	type moved struct {
		nc     conn
		cIndex int
		cmd    CacheableTTL
	}
	var moves []moved
	for oldConn, nr := range retries.m {
		if len(nr.commands) == 0 {
			continue
		}
		keepIdx := nr.cIndexes[:0]
		keepCmd := nr.commands[:0]
		for j, cm := range nr.commands {
			nc := c._pick(cm.Cmd.Slot(), c.toReplica(Completed(cm.Cmd)))
			if nc == nil || nc == oldConn {
				keepIdx = append(keepIdx, nr.cIndexes[j])
				keepCmd = append(keepCmd, cm)
				continue
			}
			moves = append(moves, moved{nc: nc, cIndex: nr.cIndexes[j], cmd: cm})
		}
		nr.cIndexes = keepIdx
		nr.commands = keepCmd
		if len(nr.cIndexes) == 0 && len(nr.cAskings) == 0 {
			retrycachep.Put(nr)
			delete(retries.m, oldConn)
		}
	}
	for _, mv := range moves {
		nr := retries.m[mv.nc]
		if nr == nil {
			nr = retrycachep.Get(0, 1)
			retries.m[mv.nc] = nr
		}
		nr.cIndexes = append(nr.cIndexes, mv.cIndex)
		nr.commands = append(nr.commands, mv.cmd)
	}
}

func (c *clusterClient) doretrycache(
	ctx context.Context, cc conn, results *redisresults, retries *connretrycache, re *retrycache, mu *sync.Mutex, wg *sync.WaitGroup, attempts int,
) {
	clean := true
	if len(re.commands) != 0 {
		resps := cc.DoMultiCache(ctx, re.commands...)
		if c.hasLftm {
			var ml []CacheableTTL
		recover:
			ml = ml[:0]
			for i, resp := range resps.s {
				if resp.NonRedisError() == errConnExpired {
					ml = re.commands[i:]
					break
				}
			}
			if len(ml) > 0 {
				rs := cc.DoMultiCache(ctx, ml...).s
				resps.s = append(resps.s[:len(resps.s)-len(rs)], rs...)
				goto recover
			}
		}
		clean = c.resultcachefn(ctx, results, retries, mu, cc, re.cIndexes, re.commands, resps.s, attempts)
		resultsp.Put(resps)
	}
	if len(re.cAskings) != 0 {
		resps := c.askingMultiCache(cc, ctx, re.cAskings)
		clean = c.resultcachefn(ctx, results, retries, mu, cc, re.aIndexes, re.cAskings, resps.s, attempts) && clean
		resultsp.Put(resps)
	}
	if clean {
		retrycachep.Put(re)
	}
	wg.Done()
}

func (c *clusterClient) DoMultiCache(ctx context.Context, multi ...CacheableTTL) []RedisResult {
	if len(multi) == 0 {
		return nil
	}

	retries, err := c.pickMultiCache(ctx, multi)
	if err != nil {
		return fillErrs(len(multi), err)
	}
	defer connretrycachep.Put(retries)

	var wg sync.WaitGroup
	var mu sync.Mutex

	results := resultsp.Get(len(multi), len(multi))

	attempts := 1
	redirects := 0

retry:
	retries.RetryDelay = -1 // Assume no retry. Because a client retry flag can be set to false.

	var cc1 conn
	var re1 *retrycache
	wg.Add(len(retries.m))
	mu.Lock()
	for cc, re := range retries.m {
		delete(retries.m, cc)
		cc1 = cc
		re1 = re
		break
	}
	for cc, re := range retries.m {
		delete(retries.m, cc)
		go c.doretrycache(ctx, cc, results, retries, re, &mu, &wg, attempts)
	}
	mu.Unlock()
	c.doretrycache(ctx, cc1, results, retries, re1, &mu, &wg, attempts)
	wg.Wait()

	if len(retries.m) != 0 {
		if retries.Redirects > 0 {
			redirects++
			if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
				return results.s
			}
			retries.Redirects = 0
			goto retry
		}
		if retries.RetryDelay >= 0 {
			c.retryHandler.WaitForRetry(ctx, retries.RetryDelay)
			c.rebucketRetriesCache(retries)
			attempts++
			goto retry
		}
	}

	for i, cmd := range multi {
		if err := results.s[i].NonRedisError(); err == nil || err == ErrDoCacheAborted {
			cmds.PutCacheable(cmd.Cmd)
		}
	}
	return results.s
}

func (c *clusterClient) Receive(ctx context.Context, subscribe Completed, fn func(msg PubSubMessage)) (err error) {
	attempts := 1
retry:
	cc, err := c.pick(ctx, subscribe.Slot(), c.toReplica(subscribe))
	if err != nil {
		goto ret
	}
	err = cc.Receive(ctx, subscribe, fn)
	if err == errConnExpired {
		goto retry
	}
	if addr, mode := c.shouldRefreshRetry(err, ctx); mode != RedirectNone {
		// Route the slot to the node named by MOVED, so that the retry goes there, or the caller's next attempt when
		// retries are disabled. With ReplicaOnly the slot map holds replicas; the refresh scheduled by
		// shouldRefreshRetry updates them.
		if mode == RedirectMove && !c.replicaOnly() {
			c.redirectOrNew(addr, cc, subscribe.Slot(), mode)
		}
		if c.retry {
			shouldRetry := c.retryHandler.WaitOrSkipRetry(ctx, attempts, subscribe, err)
			if shouldRetry {
				attempts++
				goto retry
			}
		}
	}
ret:
	if err == nil {
		cmds.PutCompleted(subscribe)
	}
	return err
}

func (c *clusterClient) DoStream(ctx context.Context, cmd Completed) RedisResultStream {
	cc, err := c.pick(ctx, cmd.Slot(), c.toReplica(cmd))
	if err != nil {
		return NewErrorResultStream(err)
	}
	ret := cc.DoStream(ctx, cmd)
	cmds.PutCompleted(cmd)
	return ret
}

func (c *clusterClient) DoMultiStream(ctx context.Context, multi ...Completed) MultiRedisResultStream {
	if len(multi) == 0 {
		return NewErrorResultStream(io.EOF)
	}
	slot := multi[0].Slot()
	repl := c.toReplica(multi[0])
	for i := 1; i < len(multi); i++ {
		if s := multi[i].Slot(); s != cmds.InitSlot {
			if slot == cmds.InitSlot {
				slot = s
			} else if slot != s {
				panic("DoMultiStream across multiple slots is not supported")
			}
		}
		repl = repl && c.toReplica(multi[i])
	}
	cc, err := c.pick(ctx, slot, repl)
	if err != nil {
		return NewErrorResultStream(err)
	}
	ret := cc.DoMultiStream(ctx, multi...)
	for _, cmd := range multi {
		cmds.PutCompleted(cmd)
	}
	return ret
}

func (c *clusterClient) Dedicated(fn func(DedicatedClient) error) (err error) {
	dcc := &dedicatedClusterClient{cmd: c.cmd, client: c, slot: cmds.NoSlot, retry: c.retry, retryHandler: c.retryHandler}
	err = fn(dcc)
	dcc.release()
	return err
}

func (c *clusterClient) Dedicate() (DedicatedClient, func()) {
	dcc := &dedicatedClusterClient{cmd: c.cmd, client: c, slot: cmds.NoSlot, retry: c.retry, retryHandler: c.retryHandler}
	return dcc, dcc.release
}

func (c *clusterClient) Nodes() map[string]Client {
	c.mu.RLock()
	_nodes := make(map[string]Client, len(c.conns))
	disableCache := c.opt != nil && c.opt.DisableCache
	for addr, cc := range c.conns {
		if !cc.hidden {
			_nodes[addr] = newSingleClientWithConn(cc.conn, c.cmd, c.retry, disableCache, c.retryHandler, false)
		}
	}
	c.mu.RUnlock()
	return _nodes
}

func (c *clusterClient) Mode() ClientMode {
	return ClientModeCluster
}

func (c *clusterClient) Close() {
	if atomic.CompareAndSwapUint32(&c.stop, 0, 1) {
		close(c.stopCh)
	}

	c.mu.RLock()
	for _, cc := range c.conns {
		go cc.conn.Close()
	}
	c.mu.RUnlock()
}

func (c *clusterClient) shouldRefreshRetry(err error, ctx context.Context) (addr string, mode RedirectMode) {
	if err != nil && err != Nil && err != ErrDoCacheAborted && atomic.LoadUint32(&c.stop) == 0 {
		if err, ok := err.(*RedisError); ok {
			if addr, ok = err.IsMoved(); ok {
				mode = RedirectMove
			} else if addr, ok = err.IsAsk(); ok {
				mode = RedirectAsk
			} else if err.IsClusterDown() || err.IsTryAgain() || err.IsLoading() {
				mode = RedirectRetry
			}
		} else if ctx.Err() == nil {
			mode = RedirectRetry
		}
		// ASK means that the slot is being migrated and is still owned by the node that replied, so the slot
		// map is right and a refresh has nothing to learn. The MOVED replies after the migration refresh it.
		if mode != RedirectNone && mode != RedirectAsk {
			c.lazyRefresh()
		}
	}
	return
}

func (c *clusterClient) isClosingRedirect(resp RedisResult) bool {
	if atomic.LoadUint32(&c.stop) == 0 {
		return false
	}
	if err, ok := resp.Error().(*RedisError); ok {
		_, moved := err.IsMoved()
		_, ask := err.IsAsk()
		return moved || ask
	}
	return false
}

type dedicatedClusterClient struct {
	conn         conn
	wire         wire
	retryHandler retryHandler
	client       *clusterClient
	pshks        *pshks
	mu           sync.Mutex
	cmd          Builder
	slot         uint16
	retry        bool
	mark         bool
}

func (c *dedicatedClusterClient) acquire(ctx context.Context, slot uint16) (wire wire, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mark {
		return nil, ErrDedicatedClientRecycled
	}
	if c.slot == cmds.NoSlot {
		c.slot = slot
	} else if c.slot != slot && slot != cmds.InitSlot {
		panic(panicMsgCxSlot)
	}
	if c.wire != nil {
		return c.wire, nil
	}
	if c.conn, err = c.client.pick(ctx, c.slot, false); err != nil {
		if p := c.pshks; p != nil {
			c.pshks = nil
			p.close <- err
			close(p.close)
		}
		return nil, err
	}
	c.wire = c.conn.Acquire(ctx)
	if p := c.pshks; p != nil {
		c.pshks = nil
		ch := c.wire.SetPubSubHooks(p.hooks)
		go func(ch <-chan error) {
			for e := range ch {
				p.close <- e
			}
			close(p.close)
		}(ch)
	}
	return c.wire, nil
}

func (c *dedicatedClusterClient) release() {
	c.mu.Lock()
	if !c.mark {
		if p := c.pshks; p != nil {
			c.pshks = nil
			close(p.close)
		}
		if c.wire != nil {
			c.conn.Store(c.wire)
		}
	}
	c.mark = true
	c.mu.Unlock()
}

func (c *dedicatedClusterClient) B() Builder {
	return c.cmd
}

func (c *dedicatedClusterClient) Do(ctx context.Context, cmd Completed) (resp RedisResult) {
	cmds.ClearUnblockOnCancel(&cmd)
	attempts := 1
retry:
	if w, err := c.acquire(ctx, cmd.Slot()); err != nil {
		resp = NewErrorResult(err)
	} else {
		resp = w.Do(ctx, cmd)
		switch _, mode := c.client.shouldRefreshRetry(resp.Error(), ctx); mode {
		case RedirectRetry:
			if c.retry && cmd.IsRetryable() && w.Error() == nil {
				shouldRetry := c.retryHandler.WaitOrSkipRetry(
					ctx, attempts, cmd, resp.Error(),
				)
				if shouldRetry {
					attempts++
					goto retry
				}
			}
		}
	}
	if resp.NonRedisError() == nil {
		cmds.PutCompleted(cmd)
	}
	return resp
}

func (c *dedicatedClusterClient) DoMulti(ctx context.Context, multi ...Completed) (resp []RedisResult) {
	if len(multi) == 0 {
		return nil
	}
	slot := chooseSlot(multi)
	if slot == cmds.NoSlot {
		panic(panicMsgCxSlot)
	}
	retryable := c.retry
	if retryable {
		retryable = allRetryable(multi)
	}
	attempts := 1
retry:
	if w, err := c.acquire(ctx, slot); err == nil {
		resp = w.DoMulti(ctx, multi...).s
		for i, r := range resp {
			_, mode := c.client.shouldRefreshRetry(r.Error(), ctx)
			if mode == RedirectRetry && retryable && w.Error() == nil {
				shouldRetry := c.retryHandler.WaitOrSkipRetry(
					ctx, attempts, multi[i], r.Error(),
				)
				if shouldRetry {
					attempts++
					goto retry
				}
			}
			if mode != RedirectNone {
				break
			}
		}
	} else {
		resp = resultsp.Get(len(multi), len(multi)).s
		for i := range resp {
			resp[i] = NewErrorResult(err)
		}
	}
	for i, cmd := range multi {
		if resp[i].NonRedisError() == nil {
			cmds.PutCompleted(cmd)
		}
	}
	return resp
}

func (c *dedicatedClusterClient) Receive(ctx context.Context, subscribe Completed, fn func(msg PubSubMessage)) (err error) {
	var (
		w        wire
		attempts = 1
	)
retry:
	if w, err = c.acquire(ctx, subscribe.Slot()); err == nil {
		err = w.Receive(ctx, subscribe, fn)
		if _, mode := c.client.shouldRefreshRetry(err, ctx); c.retry && mode == RedirectRetry && w.Error() == nil {
			shouldRetry := c.retryHandler.WaitOrSkipRetry(ctx, attempts, subscribe, err)
			if shouldRetry {
				attempts++
				goto retry
			}
		}
	}
	if err == nil {
		cmds.PutCompleted(subscribe)
	}
	return err
}

func (c *dedicatedClusterClient) SetPubSubHooks(hooks PubSubHooks) <-chan error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mark {
		ch := make(chan error, 1)
		ch <- ErrDedicatedClientRecycled
		return ch
	}
	if p := c.pshks; p != nil {
		c.pshks = nil
		close(p.close)
	}
	if c.wire != nil {
		return c.wire.SetPubSubHooks(hooks)
	}
	if hooks.isZero() {
		return nil
	}
	ch := make(chan error, 1)
	c.pshks = &pshks{hooks: hooks, close: ch}
	return ch
}

func (c *dedicatedClusterClient) SetOnInvalidations(fn func([]RedisMessage)) <-chan error {
	c.mu.Lock()
	var hooks PubSubHooks
	if c.wire != nil {
		hooks = c.wire.GetPubSubHooks()
	} else if c.pshks != nil {
		hooks = c.pshks.hooks
	}
	c.mu.Unlock()
	hooks.onInvalidations = fn
	return c.SetPubSubHooks(hooks)
}

func (c *dedicatedClusterClient) Close() {
	c.mu.Lock()
	if p := c.pshks; p != nil {
		c.pshks = nil
		p.close <- ErrClosing
		close(p.close)
	}
	if c.wire != nil {
		c.wire.Close()
	}
	c.mu.Unlock()
	c.release()
}

type RedirectMode int

const (
	RedirectNone RedirectMode = iota
	RedirectMove
	RedirectAsk
	RedirectRetry

	panicMsgCxSlot = "cross slot command in Dedicated is prohibited"
	panicMixCxSlot = "Mixing no-slot and cross slot commands in DoMulti is prohibited"
)
