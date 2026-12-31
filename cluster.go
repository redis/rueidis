package rueidis

import (
	"context"
	"errors"
	"io"
	"maps"
	"math/rand"
	"net"
	"slices"
	"sort"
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
	wslots        [16384]conn
	retryHandler  retryHandler
	opt           *ClientOption
	conns         map[string]connrole
	connFn        connFn
	stopCh        chan struct{}
	sc            call
	rslots        [][]NodeInfo
	primaryGroups map[string]group // retained only for ReplicaOnly write redirects
	unresolved    [][2]int64       // advertised slot ranges without a usable primary
	uncertain     routeUncertainty
	mu            sync.RWMutex
	stop          uint32
	cmd           Builder
	retry         bool
	hasLftm       bool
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
}

func (s clusterslots) parse(tls bool) (map[string]group, []group) {
	if !s.useShards {
		return parseSlots(s.reply.val, s.addr), nil
	}
	return parseShards(s.reply.val, s.addr, tls)
}

type routeUncertainty struct {
	unknownPrimary [][2]int64
	advertised     [][2]int64 // populated only when a slotless ambiguous shard exists
	slotless       bool
}

func (u routeUncertainty) bounds(slot uint16) bool {
	return slotInRanges(slot, u.unknownPrimary) || (u.slotless && !slotInRanges(slot, u.advertised))
}

func routeField(v RedisMessage, key string) RedisMessage {
	fields := v.values()
	for i := 0; i+1 < len(fields); i += 2 {
		if fields[i].string() == key {
			return fields[i+1]
		}
	}
	return RedisMessage{}
}

func (s clusterslots) routeUncertainty() (u routeUncertainty) {
	if !s.useShards {
		return u
	}
	for _, shard := range s.reply.val.values() {
		primaries, online, unknown := 0, 0, false
		nodes, slots := routeField(shard, "nodes"), routeField(shard, "slots")
		for _, node := range nodes.values() {
			role, health, endpoint := routeField(node, "role"), routeField(node, "health"), routeField(node, "endpoint")
			if role.string() == "master" {
				primaries++
				if health.string() == "online" {
					online++
					unknown = unknown || endpoint.string() == "?"
				}
			}
		}
		ranges := slots.values()
		if len(ranges) == 0 {
			u.slotless = u.slotless || (primaries > 1 && online > 0) || unknown
		} else if unknown {
			for i := 0; i+1 < len(ranges); i += 2 {
				u.unknownPrimary = append(u.unknownPrimary, [2]int64{ranges[i].intlen, ranges[i+1].intlen})
			}
		}
	}
	if u.slotless {
		for _, shard := range s.reply.val.values() {
			slots := routeField(shard, "slots")
			ranges := slots.values()
			for i := 0; i+1 < len(ranges); i += 2 {
				u.advertised = append(u.advertised, [2]int64{ranges[i].intlen, ranges[i+1].intlen})
			}
		}
	}
	return u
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
	return clusterslots{reply: c.Do(ctx, cmds.ShardsCmd), addr: c.Addr(), useShards: true}
}

func (c *clusterClient) _refresh() (err error) {
	batchDelay := c.clusterRefreshBatchDelay()
	result, err := c.refreshConns(c.clusterRefreshConns(), batchDelay)
	if err != nil {
		return err
	}

	uncertainty := result.routeUncertainty()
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
			if len(g.nodes) == 0 {
				continue // Retain unresolved slots even when no replica is readable yet.
			}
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
		reconcileReplacedConns(append(slices.Collect(maps.Values(groups)), replicaGroups...), replaced, &wslots, rslots)
	}
	if c.replicaOnly() {
		c.primaryGroups = groups
	}
	c.wslots = wslots
	c.rslots = rslots
	c.unresolved = unresolved
	c.uncertain = uncertainty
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

// reconcileReplacedConns publishes the live connections in both route maps
// and retained node metadata. The refresh caller holds c.mu.
func reconcileReplacedConns(groups []group, replaced map[conn]conn, wslots *[16384]conn, rslots [][]NodeInfo) {
	for _, g := range groups {
		hit := false
		for i := range g.nodes {
			if cc, ok := replaced[g.nodes[i].conn]; ok {
				g.nodes[i].conn = cc
				hit = true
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
// Shards with advertised slots and no usable primary are reported in replicaGroups
// when they have readable replicas or an online primary whose endpoint is unknown.
func parseShards(shards RedisMessage, defaultAddr string, tls bool) (map[string]group, []group) {
	groups := make(map[string]group, len(shards.values()))
	var replicaGroups []group
	for _, v := range shards.values() {
		m := -1
		unknownPrimary := false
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
			if dictRole := dict["role"]; dictRole.string() == "master" && dictEndpoint.string() == "?" {
				unknownPrimary = true
			}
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
		} else if len(g.slots) > 0 && (len(g.nodes) > 0 || unknownPrimary) {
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
	waiting := []unknownMoved{{slot: slot, replica: toReplica}}
	for {
		if err = c.refreshRoute(ctx); err != nil {
			return nil, err
		}
		if p = c._pick(slot, toReplica); p != nil {
			return p, nil
		}
		if err = c.waitForPrimary(ctx, func() bool {
			p = c._pick(slot, toReplica)
			return p != nil
		}, waiting...); err != nil {
			return nil, err
		}
		if p != nil {
			return p, nil
		}
	}
}

// noSlotRetryInterval is the pause between topology refreshes while waiting for a primary.
const noSlotRetryInterval = 100 * time.Millisecond

// Allow temporary whole-shard omissions and unknown primary endpoints to heal.
// Ordinary known-endpoint promotion waits still follow the caller's context.
const missingSlotConfirmTimeout = 5 * time.Second

// refreshRoute paces concurrent calls that are waiting on uncertain topology.
func (c *clusterClient) refreshRoute(ctx context.Context) error {
	c.mu.RLock()
	paced := c.uncertain.slotless || len(c.uncertain.unknownPrimary) != 0
	c.mu.RUnlock()
	if paced {
		return c.sc.DoNowInterval(ctx, c._refresh, noSlotRetryInterval)
	}
	return c.refresh(ctx)
}

// waitForPrimary preserves promotion waits, but bounds unknown endpoints and
// missing initial routes while a slotless shard advertises uncertain ownership.
func (c *clusterClient) waitForPrimary(ctx context.Context, repick func() bool, waiting ...unknownMoved) error {
	wait, failed := false, !c.retry
	now := time.Now()
	if c.retry {
		c.mu.RLock()
		for i := range waiting {
			m := &waiting[i]
			if int(m.slot) >= len(c.wslots) {
				continue
			}
			available := c.wslots[m.slot] != nil
			if m.replica && c.rslots != nil {
				available = c.readRoutePresentLocked(m.slot)
			}
			if available {
				m.missingSince = time.Time{}
				m.noSlot = false
				continue
			}
			bounded := c.uncertain.bounds(m.slot)
			advertised := slotInRanges(m.slot, c.unresolved)
			bounded = bounded || (!advertised && !m.missingSince.IsZero())
			if !bounded && !advertised {
				failed = true
				break
			}
			m.missingSince, m.noSlot = confirmSlotAbsence(m.missingSince, now, bounded)
			if m.noSlot {
				failed = true
				break
			}
			wait = true
		}
		c.mu.RUnlock()
	}
	if failed || !wait {
		// A refresh or MOVED may have supplied a route since the failed pick.
		if repick() {
			return nil
		}
		return ErrNoSlot
	}
	return c.pause(ctx)
}

func (c *clusterClient) pause(ctx context.Context) error {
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
	from := cc
	resp = cc.Do(ctx, cmd)
	if resp.NonRedisError() == errConnExpired {
		goto retry
	}
process:
	switch addr, mode := c.shouldRefreshRetry(resp.Error(), ctx, false); mode {
	case RedirectMove:
		redirects++
		if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
			return resp
		}
		prev := cc
		if isUnknownEndpoint(addr) {
			prev = from // Compare topology with the node that actually sent MOVED ?.
		}
		ncc, err := c.redirectTarget(ctx, addr, prev, movedSlot(resp.Error(), cmd.Slot()), mode, c.toReplica(cmd), c.replicaOnly() && !cmd.IsReadOnly())
		if err == ErrNoSlot && !c.retry {
			return resp
		}
		if err != nil {
			return NewErrorResult(err)
		}
	recover1:
		resp = ncc.Do(ctx, cmd)
		if resp.NonRedisError() == errConnExpired {
			goto recover1
		}
		from = ncc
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
		from = ncc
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
	waiting := make([]unknownMoved, len(multi))
	forcePrimary := slices.ContainsFunc(multi, func(cmd Completed) bool { return cmd.Slot() == cmds.InitSlot })
	for i, cmd := range multi {
		waiting[i] = unknownMoved{slot: cmd.Slot(), replica: !forcePrimary && c.toReplica(cmd)}
	}
	for {
		if err := c.refreshRoute(ctx); err != nil {
			return nil, false, err
		}
		if conns, hasInit = c._pickMulti(multi); conns != nil {
			return conns, hasInit, nil
		}
		if err := c.waitForPrimary(ctx, func() bool {
			conns, hasInit = c._pickMulti(multi)
			return conns != nil
		}, waiting...); err != nil {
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
	replayedThrough := -1
	clean = true
	for i, resp := range resps {
		clean = clean && resp.NonRedisError() == nil
		if i <= replayedThrough {
			continue
		}
		ii := cIndexes[i]
		cm := commands[i]
		results.s[ii] = resp
		addr, mode := c.shouldRefreshRetry(resp.Error(), ctx, false)
		if c.isClosingRedirect(resp) {
			results.s[ii] = NewErrorResult(ErrClosing)
		}
		if mode != RedirectNone {
			nc := cc
			unknown := false
			retryDelay := time.Duration(-1)
			if mode == RedirectRetry {
				if !c.retry || !cm.IsRetryable() {
					continue
				}
				retryDelay = c.retryHandler.RetryDelay(attempts, cm, resp.Error())
				if retryDelay < 0 {
					continue
				}
			} else if unknown = mode == RedirectMove && isUnknownEndpoint(addr); !unknown {
				nc = c.redirectOrNew(addr, cc, cm.Slot(), mode)
			} // else DoMulti finds the slot's new owner once for all such replies.
			if hasInit && ei < i { // find out if there is a transaction block or not.
				for mi = i; mi >= 0 && !isMulti(commands[mi]) && !isExec(commands[mi]); mi-- {
				}
				for ei = i; ei < len(commands) && !isMulti(commands[ei]) && !isExec(commands[ei]); ei++ {
				}
				if mi >= 0 && ei < len(commands) && isMulti(commands[mi]) && isExec(commands[ei]) && resps[mi].val.string() == ok { // a transaction is found.
					mu.Lock()
					retries.Redirects++
					if unknown {
						retries.Unknown = append(retries.Unknown, unknownMoved{prev: cc, slot: movedSlot(resp.Error(), cm.Slot()), primary: c.replicaOnly(), index: ii})
					}
					nr := retries.m[nc]
					if nr == nil {
						nr = retryp.Get(0, len(commands))
						retries.m[nc] = nr
					}
					// A following read may have succeeded on the demoted primary
					// before this transaction was replayed. Resend the contiguous
					// read suffix on the same primary, but never duplicate a later write.
					replayedThrough = ei
					for j := mi + 1; j < ei; j++ {
						if !commands[j].IsReadOnly() {
							for replayedThrough+1 < len(commands) && commands[replayedThrough+1].IsReadOnly() {
								replayedThrough++
							}
							break
						}
					}
					for i := mi; i <= replayedThrough; i++ {
						ii := cIndexes[i]
						cm := commands[i]
						results.s[ii] = resps[i]
						if i > ei {
							// This reply is no longer valid until its transaction succeeds.
							results.s[ii] = resp
							if unknown {
								retries.Unknown = append(retries.Unknown, unknownMoved{prev: cc, slot: movedSlot(resp.Error(), cm.Slot()), primary: c.replicaOnly(), index: ii})
							}
						}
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
				continue // Preserve replies from malformed or incomplete transaction spans.
			}
			mu.Lock()
			if mode != RedirectRetry {
				retries.Redirects++
			}
			if unknown {
				retries.Unknown = append(retries.Unknown, unknownMoved{prev: cc, slot: movedSlot(resp.Error(), cm.Slot()), replica: !hasInit && c.toReplica(cm), primary: c.replicaOnly() && !cm.IsReadOnly(), index: ii})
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

type retryRouting uint8

const (
	repickRetryRoutes retryRouting = iota
	preserveRetryRoutes
)

// rebucketRetries moves resolved MOVED ? commands to their selected targets.
// A topology wait preserves other redirects already followed; retry backoff
// re-picks routes to recover from failed connections. ASK buckets stay pinned.
// MULTI..EXEC spans always move as a unit.
func (c *clusterClient) rebucketRetries(retries *connretry, forcePrimary bool, routing retryRouting) {
	targets := resolvedMovedTargets(retries.Unknown)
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
				nc := targets[nr.cIndexes[i]]
				if nc == nil && routing == preserveRetryRoutes {
					nc = oldConn
				}
				if nc == nil && cmd.Slot() == cmds.InitSlot {
					nc = prev
				}
				if nc == nil {
					nc = c._pick(cmd.Slot(), !forcePrimary && c.toReplica(cmd))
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
			var nc conn
			for k := i; k <= j; k++ {
				if nc = targets[nr.cIndexes[k]]; nc != nil {
					break
				}
			}
			if nc == nil && routing == preserveRetryRoutes {
				nc = oldConn
			}
			if nc == nil {
				nc = c._pick(spanSlot, false)
			}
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
	for _, nr := range retries.m {
		sort.Sort(retryOrder{nr.cIndexes, nr.commands})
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

	var held *connretry
	defer func() {
		if held != nil {
			connretryp.Put(held)
		}
	}()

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
	if held != nil && len(held.m) != 0 {
		restoreHeldRetries(retries, held)
	}

	if len(retries.m) != 0 {
		if retries.Redirects > 0 {
			redirects++
			if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
				return results.s
			}
		}
		if len(retries.Unknown) != 0 {
			if err := c.refreshMoved(ctx, retries.Unknown...); err != nil {
				if err != ErrNoSlot {
					failMovedTransactions(results.s, multi, err)
				}
				removeUnknownRetries(retries, retries.Unknown)
				if len(retries.m) == 0 {
					return results.s
				}
				retries.Unknown = resolvedMovedOnly(retries.Unknown)
			}
			if held == nil {
				held = connretryp.Get(0, 0)
			}
			holdUnresolvedRetries(retries, held, hasInit)
			if len(retries.m) == 0 && len(held.m) != 0 {
				restoreHeldRetries(retries, held)
				if err := c.waitForOwners(ctx, retries.Unknown...); err != nil {
					if err != ErrNoSlot {
						failMovedTransactions(results.s, multi, err)
					}
					removeUnknownRetries(retries, retries.Unknown)
					if len(retries.m) == 0 {
						return results.s
					}
				}
			}
			if missing := confirmedMissingMoved(retries.Unknown); len(missing) != 0 {
				failMovedTransactions(results.s, multi, ErrNoSlot, missing...)
				removeUnknownRetries(retries, missing)
				if len(retries.m) == 0 {
					return results.s
				}
			}
			// A resolved parked MOVED remains a pending redirect. Merely restoring
			// parked work must not bypass the retry policy of other commands.
			retries.Unknown = resolvedMovedOnly(retries.Unknown)
			if len(retries.Unknown) != 0 {
				retries.Redirects = max(retries.Redirects, 1)
			}
			c.rebucketRetries(retries, hasInit, preserveRetryRoutes)
			clear(retries.Unknown)
			retries.Unknown = retries.Unknown[:0]
		}
		if retries.Redirects > 0 {
			retries.Redirects = 0
			goto retry
		}
		if retries.RetryDelay >= 0 {
			c.retryHandler.WaitForRetry(ctx, retries.RetryDelay)
			c.rebucketRetries(retries, hasInit, repickRetryRoutes)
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
	completed := Completed(cmd)
	attempts := 1
	redirects := 0

retry:
	cc, err := c.pick(ctx, cmd.Slot(), c.toReplica(completed))
	if err != nil {
		return NewErrorResult(err)
	}
	from := cc
	resp = cc.DoCache(ctx, cmd, ttl)
	if resp.NonRedisError() == errConnExpired {
		goto retry
	}
process:
	switch addr, mode := c.shouldRefreshRetry(resp.Error(), ctx, false); mode {
	case RedirectMove:
		redirects++
		if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
			return resp
		}
		prev := cc
		if isUnknownEndpoint(addr) {
			prev = from // Compare topology with the node that actually sent MOVED ?.
		}
		ncc, err := c.redirectTarget(ctx, addr, prev, movedSlot(resp.Error(), cmd.Slot()), mode, c.toReplica(completed), c.replicaOnly() && !completed.IsReadOnly())
		if err == ErrNoSlot && !c.retry {
			return resp
		}
		if err != nil {
			return NewErrorResult(err)
		}
	recover:
		resp = ncc.DoCache(ctx, cmd, ttl)
		if resp.NonRedisError() == errConnExpired {
			goto recover
		}
		from = ncc
		goto process
	case RedirectAsk:
		redirects++
		if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
			return resp
		}
		from = c.redirectOrNew(addr, cc, cmd.Slot(), mode)
		results := c.askingMultiCache(from, ctx, []CacheableTTL{CT(cmd, ttl)})
		resp = results.s[0]
		resultsp.Put(results)
		goto process
	case RedirectRetry:
		if c.retry {
			shouldRetry := c.retryHandler.WaitOrSkipRetry(ctx, attempts, completed, resp.Error())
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
	waiting := make([]unknownMoved, len(multi))
	for i, cmd := range multi {
		waiting[i] = unknownMoved{slot: cmd.Cmd.Slot(), replica: c.toReplica(Completed(cmd.Cmd))}
	}
	for {
		if err := c.refreshRoute(ctx); err != nil {
			return nil, err
		}
		if conns = c._pickMultiCache(multi); conns != nil {
			return conns, nil
		}
		if err := c.waitForPrimary(ctx, func() bool {
			conns = c._pickMultiCache(multi)
			return conns != nil
		}, waiting...); err != nil {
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
		addr, mode := c.shouldRefreshRetry(resp.Error(), ctx, false)
		if c.isClosingRedirect(resp) {
			results.s[ii] = NewErrorResult(ErrClosing)
		}
		if mode != RedirectNone {
			nc := cc
			unknown := false
			retryDelay := time.Duration(-1)
			if mode == RedirectRetry {
				if !c.retry {
					continue
				}
				retryDelay = c.retryHandler.RetryDelay(attempts, Completed(cm.Cmd), resp.Error())
				if retryDelay < 0 {
					continue
				}
			} else if unknown = mode == RedirectMove && isUnknownEndpoint(addr); !unknown {
				nc = c.redirectOrNew(addr, cc, cm.Cmd.Slot(), mode)
			} // else DoMultiCache finds the slot's new owner once for all such replies.
			mu.Lock()
			if mode != RedirectRetry {
				retries.Redirects++
			}
			if unknown {
				retries.Unknown = append(retries.Unknown, unknownMoved{prev: cc, slot: movedSlot(resp.Error(), cm.Cmd.Slot()), replica: c.toReplica(Completed(cm.Cmd)), index: ii})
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
func (c *clusterClient) rebucketRetriesCache(retries *connretrycache, routing retryRouting) {
	targets := resolvedMovedTargets(retries.Unknown)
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
			nc := targets[nr.cIndexes[j]]
			if nc == nil && routing == preserveRetryRoutes {
				nc = oldConn
			}
			if nc == nil {
				nc = c._pick(cm.Cmd.Slot(), c.toReplica(Completed(cm.Cmd)))
			}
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

	var held *connretrycache
	defer func() {
		if held != nil {
			connretrycachep.Put(held)
		}
	}()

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
	if held != nil && len(held.m) != 0 {
		restoreHeldCacheRetries(retries, held)
	}

	if len(retries.m) != 0 {
		if retries.Redirects > 0 {
			redirects++
			if c.opt.ClusterOption.MaxMovedRedirections > 0 && redirects > c.opt.ClusterOption.MaxMovedRedirections {
				return results.s
			}
		}
		if len(retries.Unknown) != 0 {
			if err := c.refreshMoved(ctx, retries.Unknown...); err != nil {
				if err != ErrNoSlot {
					failUnknownMoved(results.s, err)
				}
				removeUnknownCacheRetries(retries, retries.Unknown)
				if len(retries.m) == 0 {
					return results.s
				}
				retries.Unknown = resolvedMovedOnly(retries.Unknown)
			}
			if held == nil {
				held = connretrycachep.Get(0, 0)
			}
			holdUnresolvedCacheRetries(retries, held)
			if len(retries.m) == 0 && len(held.m) != 0 {
				restoreHeldCacheRetries(retries, held)
				if err := c.waitForOwners(ctx, retries.Unknown...); err != nil {
					if err != ErrNoSlot {
						failUnknownMoved(results.s, err)
					}
					removeUnknownCacheRetries(retries, retries.Unknown)
					if len(retries.m) == 0 {
						return results.s
					}
				}
			}
			if missing := confirmedMissingMoved(retries.Unknown); len(missing) != 0 {
				for _, m := range missing {
					results.s[m.index] = NewErrorResult(ErrNoSlot)
				}
				removeUnknownCacheRetries(retries, missing)
				if len(retries.m) == 0 {
					return results.s
				}
			}
			// A resolved parked MOVED remains a pending redirect. Merely restoring
			// parked work must not bypass the retry policy of other commands.
			retries.Unknown = resolvedMovedOnly(retries.Unknown)
			if len(retries.Unknown) != 0 {
				retries.Redirects = max(retries.Redirects, 1)
			}
			c.rebucketRetriesCache(retries, preserveRetryRoutes)
			clear(retries.Unknown)
			retries.Unknown = retries.Unknown[:0]
		}
		if retries.Redirects > 0 {
			retries.Redirects = 0
			goto retry
		}
		if retries.RetryDelay >= 0 {
			c.retryHandler.WaitForRetry(ctx, retries.RetryDelay)
			c.rebucketRetriesCache(retries, repickRetryRoutes)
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
receive:
	err = cc.Receive(ctx, subscribe, fn)
	if err == errConnExpired {
		goto retry
	}
	if addr, mode := c.shouldRefreshRetry(err, ctx, false); mode != RedirectNone {
		var target conn
		// Route the slot to the node named by MOVED, so that the retry goes there, or the caller's next attempt when
		// retries are disabled. With ReplicaOnly the slot map holds replicas; the refresh scheduled by
		// shouldRefreshRetry updates them.
		if mode == RedirectMove && isUnknownEndpoint(addr) {
			moved := []unknownMoved{{prev: cc, slot: movedSlot(err, subscribe.Slot()), replica: c.toReplica(subscribe)}}
			if refreshErr := c.waitForOwners(ctx, moved...); refreshErr != nil {
				if refreshErr != ErrNoSlot || c.retry {
					err = refreshErr
				}
				goto ret
			}
			if moved[0].noSlot {
				err = ErrNoSlot
				goto ret
			}
			target = moved[0].target
		} else if mode == RedirectMove && !c.replicaOnly() {
			c.redirectOrNew(addr, cc, subscribe.Slot(), mode)
		}
		if c.retry {
			shouldRetry := c.retryHandler.WaitOrSkipRetry(ctx, attempts, subscribe, err)
			if shouldRetry {
				attempts++
				if target != nil {
					cc = target
					goto receive
				}
				goto retry
			}
		}
	}
ret:
	if err != nil && atomic.LoadUint32(&c.stop) != 0 {
		err = ErrClosing
	}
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

func (c *clusterClient) shouldRefreshRetry(err error, ctx context.Context, dedicated bool) (addr string, mode RedirectMode) {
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
		// map is right and a refresh has nothing to learn. Ordinary clients resolve MOVED ? in the
		// foreground after collecting the batch; dedicated clients only refresh in the background.
		if mode != RedirectNone && mode != RedirectAsk && (dedicated || ctx.Err() != nil || !(mode == RedirectMove && isUnknownEndpoint(addr))) {
			c.lazyRefresh()
		}
	}
	return
}

// redirectTarget resolves MOVED ? through topology rather than installing a connection to "?".
func (c *clusterClient) redirectTarget(ctx context.Context, addr string, prev conn, slot uint16, mode RedirectMode, replica, primary bool) (conn, error) {
	if mode != RedirectMove || !isUnknownEndpoint(addr) {
		return c.redirectOrNew(addr, prev, slot, mode), nil
	}
	moved := []unknownMoved{{prev: prev, slot: slot, replica: replica, primary: primary}}
	if err := c.waitForOwners(ctx, moved...); err != nil {
		return nil, err
	}
	if moved[0].noSlot {
		return nil, ErrNoSlot
	}
	if moved[0].target != nil {
		return moved[0].target, nil
	}
	return c.pick(ctx, slot, false)
}

// unknownMoved records the slot and the node that returned MOVED ?, and whether the retry reads from replicas.
type unknownMoved struct {
	missingSince time.Time // retained while this command is parked between refreshes
	noSlot       bool      // absence window elapsed; this command must not be resent
	prev         conn
	target       conn // retained until the retry is dispatched
	index        int  // original batch index; unused by single-command calls
	slot         uint16
	replica      bool
	primary      bool
}

// waitForOwners shares each refresh across all MOVED ? replies in a batch, and waits
// for a usable route, including the node that replied. DisableRetry permits one refresh.
func (c *clusterClient) waitForOwners(ctx context.Context, moved ...unknownMoved) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if atomic.LoadUint32(&c.stop) != 0 {
			return ErrClosing
		}
		if err := c.sc.DoNowInterval(ctx, c._refresh, noSlotRetryInterval); err != nil {
			return err
		}
		if c.resolveMoved(moved) {
			return nil
		}
		if !c.retry {
			return ErrNoSlot
		}
		if err := c.pause(ctx); err != nil {
			return err
		}
	}
}

func (c *clusterClient) resolveMoved(moved []unknownMoved) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	type readRoute struct {
		prev conn
		slot uint16
	}
	var readTargets map[readRoute]conn
	now := time.Now()
	ready := true
	for i := range moved {
		m := &moved[i]
		m.target = nil
		m.noSlot = false
		if int(m.slot) >= len(c.wslots) {
			continue // Keyless commands have no particular owner.
		}
		p := c.wslots[m.slot]
		if m.primary {
			p = nil
			for _, g := range c.primaryGroups {
				for _, r := range g.slots {
					if int64(m.slot) >= r[0] && int64(m.slot) <= r[1] {
						p = g.nodes[0].conn
						break
					}
				}
				if p != nil {
					break
				}
			}
		}
		if m.replica && c.rslots != nil {
			nodes := c.rslots[m.slot]
			p = nil
			if len(nodes) > 0 {
				if readTargets == nil {
					readTargets = make(map[readRoute]conn)
				}
				key := readRoute{prev: m.prev, slot: m.slot}
				var selected bool
				if p, selected = readTargets[key]; !selected {
					p = nodes[selectReadNode(m.slot, nodes, c.opt.ReadNodeSelector)].conn
					readTargets[key] = p
				}
			}
		}
		// A retained write route to the node that just returned MOVED ? is not
		// evidence that the unknown primary is usable. A known replica may serve
		// reads, and the original owner becomes eligible once failback is advertised.
		replicaOnlyRead := c.opt != nil && c.replicaOnly() && !m.primary
		if !m.replica && !replicaOnlyRead && p == m.prev && c.uncertain.bounds(m.slot) {
			p = nil
		}
		bounded := p == nil && (c.missingSlotLocked(m.slot) || c.uncertain.bounds(m.slot))
		m.missingSince, m.noSlot = confirmSlotAbsence(m.missingSince, now, bounded)
		if m.noSlot {
			continue
		}

		if p == nil || (!c.retry && p == m.prev) {
			ready = false
			continue
		}
		m.target = p
	}
	return ready
}

// missingSlotLocked excludes every advertised or usable route from removal confirmation.
// The caller holds c.mu for reading.
func (c *clusterClient) missingSlotLocked(slot uint16) bool {
	if c.wslots[slot] != nil {
		return false
	}
	return !c.readRoutePresentLocked(slot) && !slotInRanges(slot, c.unresolved)
}

func (c *clusterClient) readRoutePresentLocked(slot uint16) bool {
	if int(slot) < len(c.rslots) {
		for _, node := range c.rslots[slot] {
			if node.conn != nil {
				return true
			}
		}
	}
	return false
}

func slotInRanges(slot uint16, ranges [][2]int64) bool {
	for _, r := range ranges {
		if int64(slot) >= r[0] && int64(slot) <= r[1] {
			return true
		}
	}
	return false
}

func confirmSlotAbsence(since, now time.Time, bounded bool) (time.Time, bool) {
	if !bounded {
		return time.Time{}, false
	}
	if since.IsZero() {
		since = now
	}
	return since, now.Sub(since) >= missingSlotConfirmTimeout
}

func confirmedMissingMoved(moved []unknownMoved) []unknownMoved {
	var missing []unknownMoved
	for _, m := range moved {
		if m.noSlot {
			missing = append(missing, m)
		}
	}
	return missing
}

// MOVED names the slot even when an arbitrary command has none attached.
func movedSlot(err error, fallback uint16) uint16 {
	if fallback < 16384 {
		return fallback
	}
	if e, ok := err.(*RedisError); ok {
		fields := strings.Fields(e.Error())
		if len(fields) == 3 && fields[0] == "MOVED" {
			if n, err := strconv.ParseUint(fields[1], 10, 14); err == nil {
				return uint16(n)
			}
		}
	}
	return fallback
}

func (c *clusterClient) refreshMoved(ctx context.Context, moved ...unknownMoved) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if atomic.LoadUint32(&c.stop) != 0 {
		return ErrClosing
	}
	if err := c.sc.DoNowInterval(ctx, c._refresh, noSlotRetryInterval); err != nil {
		return err
	}
	// Resolve independently: one missing route must not block ordinary redirects.
	c.resolveMoved(moved)
	if !c.retry {
		for _, m := range moved {
			if m.target == nil {
				return ErrNoSlot
			}
		}
	}
	return nil
}

type retryOrder struct {
	indexes  []int
	commands []Completed
}

func (r retryOrder) Len() int           { return len(r.indexes) }
func (r retryOrder) Less(i, j int) bool { return r.indexes[i] < r.indexes[j] }
func (r retryOrder) Swap(i, j int) {
	r.indexes[i], r.indexes[j] = r.indexes[j], r.indexes[i]
	r.commands[i], r.commands[j] = r.commands[j], r.commands[i]
}

func failMovedTransactions(results []RedisResult, commands []Completed, failure error, only ...unknownMoved) {
	var selected map[int]bool
	if len(only) != 0 {
		selected = make(map[int]bool, len(only))
		for _, m := range only {
			selected[m.index] = true
		}
	}
	start := -1
	for i, cmd := range commands {
		if isMulti(cmd) {
			start = i
		}
		if isExec(cmd) {
			start = -1
		}
		if selected != nil && !selected[i] {
			continue
		}
		if e, ok := results[i].Error().(*RedisError); ok {
			if addr, moved := e.IsMoved(); moved && isUnknownEndpoint(addr) {
				if start >= 0 {
					for j := start; j < len(commands); j++ {
						results[j] = NewErrorResult(failure)
						if isExec(commands[j]) {
							break
						}
					}
				} else {
					results[i] = NewErrorResult(failure)
				}
			}
		}
	}
}

func removeUnknownRetries(retries *connretry, moved []unknownMoved) {
	blocked := make(map[int]bool)
	for _, m := range moved {
		if m.target == nil {
			blocked[m.index] = true
		}
	}
	for cc, nr := range retries.m {
		start := -1
		for i, cmd := range nr.commands {
			if isMulti(cmd) {
				start = i
			}
			if blocked[nr.cIndexes[i]] && start >= 0 {
				for j := start; j < len(nr.commands); j++ {
					blocked[nr.cIndexes[j]] = true
					if isExec(nr.commands[j]) {
						break
					}
				}
			}
			if isExec(cmd) {
				start = -1
			}
		}
		n := 0
		for i, index := range nr.cIndexes {
			if !blocked[index] {
				nr.cIndexes[n] = index
				nr.commands[n] = nr.commands[i]
				n++
			}
		}
		nr.cIndexes, nr.commands = nr.cIndexes[:n], nr.commands[:n]
		if n == 0 && len(nr.cAskings) == 0 {
			delete(retries.m, cc)
			retryp.Put(nr)
		}
	}
}

func removeUnknownCacheRetries(retries *connretrycache, moved []unknownMoved) {
	blocked := make(map[int]bool)
	for _, m := range moved {
		if m.target == nil {
			blocked[m.index] = true
		}
	}
	for cc, nr := range retries.m {
		n := 0
		for i, index := range nr.cIndexes {
			if !blocked[index] {
				nr.cIndexes[n] = index
				nr.commands[n] = nr.commands[i]
				n++
			}
		}
		nr.cIndexes, nr.commands = nr.cIndexes[:n], nr.commands[:n]
		if n == 0 && len(nr.cAskings) == 0 {
			delete(retries.m, cc)
			retrycachep.Put(nr)
		}
	}
}

// Hold commands whose slot still has no route. Other slots can follow their
// redirects before these commands wait again. Same-slot commands stay ordered.
func holdUnresolvedRetries(retries, held *connretry, hasInit bool) {
	blocked, slots := unresolvedMoved(retries.Unknown)
	if len(blocked) == 0 {
		return
	}
	for cc, nr := range retries.m {
		var dst *retry
		move := func(index int, cmd Completed, ask bool) {
			if dst == nil {
				dst = held.m[cc]
				if dst == nil {
					dst = retryp.Get(0, 1)
					held.m[cc] = dst
				}
			}
			if ask {
				dst.aIndexes = append(dst.aIndexes, index)
				dst.cAskings = append(dst.cAskings, cmd)
			} else {
				dst.cIndexes = append(dst.cIndexes, index)
				dst.commands = append(dst.commands, cmd)
			}
			blocked[index] = true
		}
		n := 0
		for i, index := range nr.cIndexes {
			cmd := nr.commands[i]
			if blocked[index] || slots[cmd.Slot()] || hasInit {
				move(index, cmd, false)
			} else {
				nr.cIndexes[n] = index
				nr.commands[n] = cmd
				n++
			}
		}
		nr.cIndexes, nr.commands = nr.cIndexes[:n], nr.commands[:n]
		n = 0
		for i, index := range nr.aIndexes {
			cmd := nr.cAskings[i]
			if blocked[index] || slots[cmd.Slot()] || hasInit {
				move(index, cmd, true)
			} else {
				nr.aIndexes[n] = index
				nr.cAskings[n] = cmd
				n++
			}
		}
		nr.aIndexes, nr.cAskings = nr.aIndexes[:n], nr.cAskings[:n]
		if len(nr.commands) == 0 && len(nr.cAskings) == 0 {
			delete(retries.m, cc)
			retryp.Put(nr)
		}
	}
	kept := retries.Unknown[:0]
	for _, m := range retries.Unknown {
		if blocked[m.index] {
			held.Unknown = append(held.Unknown, m)
		} else {
			kept = append(kept, m)
		}
	}
	retries.Unknown = kept
}

func restoreHeldRetries(retries, held *connretry) {
	for cc, nr := range held.m {
		if dst := retries.m[cc]; dst != nil {
			dst.cIndexes = append(dst.cIndexes, nr.cIndexes...)
			dst.commands = append(dst.commands, nr.commands...)
			dst.aIndexes = append(dst.aIndexes, nr.aIndexes...)
			dst.cAskings = append(dst.cAskings, nr.cAskings...)
			retryp.Put(nr)
		} else {
			retries.m[cc] = nr
		}
		delete(held.m, cc)
	}
	retries.Unknown = append(retries.Unknown, held.Unknown...)
	clear(held.Unknown)
	held.Unknown = held.Unknown[:0]
}

func holdUnresolvedCacheRetries(retries, held *connretrycache) {
	blocked, slots := unresolvedMoved(retries.Unknown)
	if len(blocked) == 0 {
		return
	}
	for cc, nr := range retries.m {
		var dst *retrycache
		move := func(index int, cmd CacheableTTL, ask bool) {
			if dst == nil {
				dst = held.m[cc]
				if dst == nil {
					dst = retrycachep.Get(0, 1)
					held.m[cc] = dst
				}
			}
			if ask {
				dst.aIndexes = append(dst.aIndexes, index)
				dst.cAskings = append(dst.cAskings, cmd)
			} else {
				dst.cIndexes = append(dst.cIndexes, index)
				dst.commands = append(dst.commands, cmd)
			}
			blocked[index] = true
		}
		n := 0
		for i, index := range nr.cIndexes {
			cmd := nr.commands[i]
			if blocked[index] || slots[cmd.Cmd.Slot()] {
				move(index, cmd, false)
			} else {
				nr.cIndexes[n] = index
				nr.commands[n] = cmd
				n++
			}
		}
		nr.cIndexes, nr.commands = nr.cIndexes[:n], nr.commands[:n]
		n = 0
		for i, index := range nr.aIndexes {
			cmd := nr.cAskings[i]
			if blocked[index] || slots[cmd.Cmd.Slot()] {
				move(index, cmd, true)
			} else {
				nr.aIndexes[n] = index
				nr.cAskings[n] = cmd
				n++
			}
		}
		nr.aIndexes, nr.cAskings = nr.aIndexes[:n], nr.cAskings[:n]
		if len(nr.commands) == 0 && len(nr.cAskings) == 0 {
			delete(retries.m, cc)
			retrycachep.Put(nr)
		}
	}
	kept := retries.Unknown[:0]
	for _, m := range retries.Unknown {
		if blocked[m.index] {
			held.Unknown = append(held.Unknown, m)
		} else {
			kept = append(kept, m)
		}
	}
	retries.Unknown = kept
}

func restoreHeldCacheRetries(retries, held *connretrycache) {
	for cc, nr := range held.m {
		if dst := retries.m[cc]; dst != nil {
			dst.cIndexes = append(dst.cIndexes, nr.cIndexes...)
			dst.commands = append(dst.commands, nr.commands...)
			dst.aIndexes = append(dst.aIndexes, nr.aIndexes...)
			dst.cAskings = append(dst.cAskings, nr.cAskings...)
			retrycachep.Put(nr)
		} else {
			retries.m[cc] = nr
		}
		delete(held.m, cc)
	}
	retries.Unknown = append(retries.Unknown, held.Unknown...)
	clear(held.Unknown)
	held.Unknown = held.Unknown[:0]
}

func unresolvedMoved(moved []unknownMoved) (map[int]bool, map[uint16]bool) {
	var blocked map[int]bool
	var slots map[uint16]bool
	for _, m := range moved {
		if m.target == nil {
			if blocked == nil {
				blocked = make(map[int]bool)
				slots = make(map[uint16]bool)
			}
			blocked[m.index] = true
			slots[m.slot] = true
		}
	}
	return blocked, slots
}

func resolvedMovedOnly(moved []unknownMoved) []unknownMoved {
	kept := moved[:0]
	for _, m := range moved {
		if m.target != nil {
			kept = append(kept, m)
		}
	}
	clear(moved[len(kept):])
	return kept
}

func resolvedMovedTargets(moved []unknownMoved) map[int]conn {
	if len(moved) == 0 {
		return nil
	}
	targets := make(map[int]conn, len(moved))
	for _, m := range moved {
		if m.target != nil {
			targets[m.index] = m.target
		}
	}
	return targets
}

// Keep successful and unrelated replies when waiting for unknown MOVED targets fails.
func failUnknownMoved(results []RedisResult, failure error) {
	for i, result := range results {
		if err, ok := result.Error().(*RedisError); ok {
			if addr, moved := err.IsMoved(); moved && isUnknownEndpoint(addr) {
				results[i] = NewErrorResult(failure)
			}
		}
	}
}

// isUnknownEndpoint reports a redirect target that Redis sent as "?", meaning it does not know the node's endpoint.
func isUnknownEndpoint(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	return err == nil && host == "?"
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
		switch _, mode := c.client.shouldRefreshRetry(resp.Error(), ctx, true); mode {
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
			_, mode := c.client.shouldRefreshRetry(r.Error(), ctx, true)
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
		if _, mode := c.client.shouldRefreshRetry(err, ctx, true); c.retry && mode == RedirectRetry && w.Error() == nil {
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
