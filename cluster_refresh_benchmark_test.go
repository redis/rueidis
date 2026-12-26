package rueidis

import (
	"fmt"
	"testing"
)

func BenchmarkRefresh500Shards(b *testing.B) {
	shards := make([]RedisMessage, 500)
	for i := range shards {
		shards[i] = testShard([][2]int64{{int64(i * 16384 / 500), int64((i+1)*16384/500 - 1)}}, testShardNode{endpoint: fmt.Sprintf("node%d", i), role: "master", health: "online", port: 7000})
	}
	reply := NewResult(slicemsg(typeArray, shards), nil)
	makeConn := func(dst string, _ *ClientOption) conn {
		return &mockConn{AddrFn: func() string { return dst }, VersionFn: func() int { return 8 }, DoFn: func(Completed) RedisResult { return reply }}
	}
	opt := &ClientOption{InitAddress: []string{":0"}, ClusterOption: ClusterOption{PreferInitAddressRefresh: true}}
	c := &clusterClient{opt: opt, connFn: makeConn, conns: map[string]connrole{":0": {conn: makeConn(":0", opt)}}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := c._refresh(); err != nil {
			b.Fatal(err)
		}
	}
}
