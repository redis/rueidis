package rueidis

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/rueidis/internal/cmds"
)

var slotsResp = NewResult(slicemsg('*', []RedisMessage{
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 16383},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.0.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica
			strmsg('+', "127.0.1.1"),
			{typ: ':', intlen: 1},
			strmsg('+', ""),
		}),
	}),
}), nil)

var slotsMultiResp = NewResult(slicemsg('*', []RedisMessage{
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 8192},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.0.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica
			strmsg('+', "127.0.1.1"),
			{typ: ':', intlen: 1},
			strmsg('+', ""),
		}),
	}),
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 8193},
		{typ: ':', intlen: 16383},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.2.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica
			strmsg('+', "127.0.3.1"),
			{typ: ':', intlen: 1},
			strmsg('+', ""),
		}),
	}),
}), nil)

var slotsMultiRespWithoutReplicas = NewResult(slicemsg('*', []RedisMessage{
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 8192},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.0.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
	}),
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 8193},
		{typ: ':', intlen: 16383},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.1.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
	}),
}), nil)

var slotsMultiRespWithMultiReplicas = NewResult(slicemsg('*', []RedisMessage{
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 8192},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.0.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica1
			strmsg('+', "127.0.0.2"),
			{typ: ':', intlen: 1},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica2
			strmsg('+', "127.0.0.3"),
			{typ: ':', intlen: 2},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica3
			strmsg('+', "127.0.0.4"),
			{typ: ':', intlen: 3},
			strmsg('+', ""),
		}),
	}),
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 8193},
		{typ: ':', intlen: 16383},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.1.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica1
			strmsg('+', "127.0.1.2"),
			{typ: ':', intlen: 1},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica2
			strmsg('+', "127.0.1.3"),
			{typ: ':', intlen: 2},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica3
			strmsg('+', "127.0.1.4"),
			{typ: ':', intlen: 3},
			strmsg('+', ""),
		}),
	}),
}), nil)

var singleSlotResp = NewResult(slicemsg('*', []RedisMessage{
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 0},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.0.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
	}),
}), nil)

var singleSlotResp2 = NewResult(slicemsg('*', []RedisMessage{
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 0},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.3.1"),
			{typ: ':', intlen: 3},
			strmsg('+', ""),
		}),
	}),
}), nil)

var singleSlotWithoutIP = NewResult(slicemsg('*', []RedisMessage{
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 0},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', ""),
			{typ: ':', intlen: 4},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica
			strmsg('+', "?"),
			{typ: ':', intlen: 1},
			strmsg('+', ""),
		}),
	}),
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 0},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "?"),
			{typ: ':', intlen: 4},
			strmsg('+', ""),
		}),
	}),
}), nil)

var shardsResp = NewResult(slicemsg(typeArray, []RedisMessage{
	slicemsg(typeMap, []RedisMessage{
		strmsg(typeBlobString, "slots"),
		slicemsg(typeArray, []RedisMessage{
			strmsg(typeBlobString, "0"),
			strmsg(typeBlobString, "16383"),
		}),
		strmsg(typeBlobString, "nodes"),
		slicemsg(typeArray, []RedisMessage{
			slicemsg(typeMap, []RedisMessage{ // failed master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 0},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.0.99"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.0.99"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "fail"),
			}),
			slicemsg(typeMap, []RedisMessage{ // master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 0},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.0.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.0.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
			slicemsg(typeMap, []RedisMessage{ // replica
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 1},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.1.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.1.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "replica"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
		}),
	}),
}), nil)

var shardsRespTls = NewResult(slicemsg(typeArray, []RedisMessage{
	slicemsg(typeMap, []RedisMessage{
		strmsg(typeBlobString, "slots"),
		slicemsg(typeArray, []RedisMessage{
			strmsg(typeBlobString, "0"),
			strmsg(typeBlobString, "16383"),
		}),
		strmsg(typeBlobString, "nodes"),
		slicemsg(typeArray, []RedisMessage{
			slicemsg(typeMap, []RedisMessage{ // replica, tls
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "tls-port"),
				{typ: typeInteger, intlen: 2},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.2.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.2.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "replica"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
			slicemsg(typeMap, []RedisMessage{ // failed master, tls + port
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 0},

				strmsg(typeBlobString, "tls-port"),
				{typ: typeInteger, intlen: 1},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.1.99"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.1.99"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "fail"),
			}),
			slicemsg(typeMap, []RedisMessage{ // master, tls + port
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 0},

				strmsg(typeBlobString, "tls-port"),
				{typ: typeInteger, intlen: 1},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.1.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.1.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
			slicemsg(typeMap, []RedisMessage{ // replica, port
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 3},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.3.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.3.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "replica"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
		}),
	}),
}), nil)

var shardsMultiResp = NewResult(slicemsg('*', []RedisMessage{
	slicemsg(typeMap, []RedisMessage{
		strmsg(typeBlobString, "slots"),
		slicemsg(typeArray, []RedisMessage{
			strmsg(typeBlobString, "0"),
			strmsg(typeBlobString, "8192"),
		}),
		strmsg(typeBlobString, "nodes"),
		slicemsg(typeArray, []RedisMessage{
			slicemsg(typeMap, []RedisMessage{ // failed master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 0},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.0.99"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.0.99"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "fail"),
			}),
			slicemsg(typeMap, []RedisMessage{ // master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 0},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.0.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.0.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
			slicemsg(typeMap, []RedisMessage{ // replica
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 1},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.1.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.1.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "replica"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
		}),
	}),
	slicemsg(typeMap, []RedisMessage{
		strmsg(typeBlobString, "slots"),
		slicemsg(typeArray, []RedisMessage{
			strmsg(typeBlobString, "8193"),
			strmsg(typeBlobString, "16383"),
		}),
		strmsg(typeBlobString, "nodes"),
		slicemsg(typeArray, []RedisMessage{
			slicemsg(typeMap, []RedisMessage{ // failed master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 0},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.2.99"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.2.99"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "fail"),
			}),
			slicemsg(typeMap, []RedisMessage{ // master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 0},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.2.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.2.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
			slicemsg(typeMap, []RedisMessage{ // replica
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 1},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.3.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.3.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "replica"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
		}),
	}),
}), nil)

var singleShardResp2 = NewResult(slicemsg('*', []RedisMessage{
	slicemsg(typeMap, []RedisMessage{
		strmsg(typeBlobString, "slots"),
		slicemsg(typeArray, []RedisMessage{
			strmsg(typeBlobString, "0"),
			strmsg(typeBlobString, "0"),
		}),
		strmsg(typeBlobString, "nodes"),
		slicemsg(typeArray, []RedisMessage{
			slicemsg(typeMap, []RedisMessage{ // failed master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 3},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.3.99"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.3.99"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "fail"),
			}),
			slicemsg(typeMap, []RedisMessage{ // master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 3},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "127.0.3.1"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "127.0.3.1"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
		}),
	}),
}), nil)

var singleShardWithoutIP = NewResult(slicemsg(typeArray, []RedisMessage{
	slicemsg(typeMap, []RedisMessage{
		strmsg(typeBlobString, "slots"),
		slicemsg(typeArray, []RedisMessage{
			strmsg(typeBlobString, "0"),
			strmsg(typeBlobString, "0"),
		}),
		strmsg(typeBlobString, "nodes"),
		slicemsg(typeArray, []RedisMessage{
			slicemsg(typeMap, []RedisMessage{ // failed master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 4},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "fail"),
			}),
			slicemsg(typeMap, []RedisMessage{ // master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 4},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
			slicemsg(typeMap, []RedisMessage{ // replica
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 1},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "?"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "?"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "replica"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
		}),
	}),
	slicemsg(typeMap, []RedisMessage{
		strmsg(typeBlobString, "slots"),
		slicemsg(typeArray, []RedisMessage{
			strmsg(typeBlobString, "0"),
			strmsg(typeBlobString, "0"),
		}),
		strmsg(typeBlobString, "nodes"),
		slicemsg(typeArray, []RedisMessage{
			slicemsg(typeMap, []RedisMessage{ // master
				strmsg(typeBlobString, "id"),
				strmsg(typeBlobString, ""),

				strmsg(typeBlobString, "port"),
				{typ: typeInteger, intlen: 4},

				strmsg(typeBlobString, "ip"),
				strmsg(typeBlobString, "?"),

				strmsg(typeBlobString, "endpoint"),
				strmsg(typeBlobString, "?"),

				strmsg(typeBlobString, "role"),
				strmsg(typeBlobString, "master"),

				strmsg(typeBlobString, "replication-offset"),
				{typ: typeInteger, intlen: 72156},

				strmsg(typeBlobString, "health"),
				strmsg(typeBlobString, "online"),
			}),
		}),
	}),
}), nil)

//gocyclo:ignore
func TestClusterClientInit(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("Init no nodes", func(t *testing.T) {
		if _, err := newClusterClient(
			&ClientOption{InitAddress: []string{}},
			func(dst string, opt *ClientOption) conn { return nil },
			newRetryer(defaultRetryDelayFn),
		); err != ErrNoAddr {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Init no dialable", func(t *testing.T) {
		v := errors.New("dial err")
		if _, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DialFn: func() error { return v }}
			},
			newRetryer(defaultRetryDelayFn),
		); err != v {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Init ReadNodeSelector and ReplicaSelector both should not be set", func(t *testing.T) {
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				SendToReplicas: func(cmd Completed) bool {
					return true
				},
				ReadNodeSelector: func(slot uint16, nodes []NodeInfo) int {
					return 0
				}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DialFn: func() error { return nil }}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if client.opt.ReplicaSelector != nil {
			t.Fatal("unexpected ReplicaSelector set")
		}
	})

	t.Run("Refresh err", func(t *testing.T) {
		v := errors.New("refresh err")
		if _, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult { return NewErrorResult(v) }}
			},
			newRetryer(defaultRetryDelayFn),
		); err != v {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Refresh skip zero slots", func(t *testing.T) {
		var first int64
		if _, err := newClusterClient(
			&ClientOption{InitAddress: []string{"127.0.0.1:0", "127.0.1.1:1"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						if atomic.AddInt64(&first, 1) == 1 {
							return NewResult(slicemsg('*', []RedisMessage{}), nil)
						}
						return slotsResp
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		); err != nil || atomic.AddInt64(&first, 1) < 2 {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Refresh skip zero shards", func(t *testing.T) {
		var first int64
		if _, err := newClusterClient(
			&ClientOption{InitAddress: []string{"127.0.0.1:0", "127.0.1.1:1"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						if atomic.AddInt64(&first, 1) == 1 {
							return NewResult(slicemsg('*', []RedisMessage{}), nil)
						}
						return shardsResp
					},
					VersionFn: func() int { return 8 },
				}
			},
			newRetryer(defaultRetryDelayFn),
		); err != nil || atomic.AddInt64(&first, 1) < 2 {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Refresh prefers InitAddress only", func(t *testing.T) {
		var mu sync.Mutex
		var calls []string
		behavior := map[string]func() RedisResult{}
		initAddrs := map[string]struct{}{
			"127.0.0.1:0": {},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				ClusterOption: ClusterOption{
					PreferInitAddressRefresh: true,
				},
			},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					AddrFn: func() string { return dst },
					DoFn: func(cmd Completed) RedisResult {
						mu.Lock()
						calls = append(calls, dst)
						fn := behavior[dst]
						mu.Unlock()
						if fn != nil {
							return fn()
						}
						return slotsMultiResp
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		resetCalls := func() {
			mu.Lock()
			defer mu.Unlock()
			calls = nil
		}
		snapshotCalls := func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), calls...)
		}
		setBehavior := func(addr string, fn func() RedisResult) {
			mu.Lock()
			defer mu.Unlock()
			behavior[addr] = fn
		}
		emptyResp := func() RedisResult {
			return NewResult(slicemsg('*', []RedisMessage{}), nil)
		}

		resetCalls()
		if err := client.refresh(context.Background()); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for _, addr := range snapshotCalls() {
			if _, ok := initAddrs[addr]; !ok {
				t.Fatalf("unexpected fallback refresh call %v", addr)
			}
		}

		setBehavior("127.0.0.1:0", emptyResp)
		resetCalls()
		if err := client.refresh(context.Background()); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		var fallbackCalled bool
		for _, addr := range snapshotCalls() {
			if _, ok := initAddrs[addr]; !ok {
				fallbackCalled = true
			}
		}
		if fallbackCalled {
			t.Fatalf("unexpected fallback refresh call")
		}
	})

	t.Run("Refresh no slots cluster", func(t *testing.T) {
		if _, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return NewResult(slicemsg('*', []RedisMessage{}), nil)
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Refresh no shards cluster", func(t *testing.T) {
		if _, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return NewResult(slicemsg('*', []RedisMessage{}), nil)
					},
					VersionFn: func() int { return 8 },
				}
			},
			newRetryer(defaultRetryDelayFn),
		); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Refresh cluster of 1 node without knowing its own ip", func(t *testing.T) {
		getClient := func(version int) (client *clusterClient, err error) {
			return newClusterClient(
				&ClientOption{InitAddress: []string{"127.0.4.1:4"}},
				func(dst string, opt *ClientOption) conn {
					return &mockConn{
						DoFn: func(cmd Completed) RedisResult {
							if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
								return singleSlotWithoutIP
							}
							return singleShardWithoutIP
						},
						AddrFn:    func() string { return "127.0.4.1:4" },
						VersionFn: func() int { return version },
					}
				},
				newRetryer(defaultRetryDelayFn),
			)
		}

		t.Run("slots", func(t *testing.T) {
			client, err := getClient(6)
			if err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			nodes := client.nodes()
			sort.Strings(nodes)
			if len(nodes) != 1 ||
				nodes[0] != "127.0.4.1:4" {
				t.Fatalf("unexpected nodes %v", nodes)
			}
		})

		t.Run("shards", func(t *testing.T) {
			client, err := getClient(8)
			if err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			nodes := client.nodes()
			sort.Strings(nodes)
			if len(nodes) != 1 ||
				nodes[0] != "127.0.4.1:4" {
				t.Fatalf("unexpected nodes %v", nodes)
			}
		})
	})

	t.Run("Refresh replace", func(t *testing.T) {
		testFunc := func(t *testing.T, client *clusterClient, num *int64) {
			nodes := client.nodes()
			sort.Strings(nodes)
			if len(nodes) != 3 ||
				nodes[0] != "127.0.0.1:0" ||
				nodes[1] != "127.0.1.1:1" ||
				nodes[2] != "127.0.2.1:2" {
				t.Fatalf("unexpected nodes %v", nodes)
			}

			atomic.AddInt64(num, 1)

			if err := client.refresh(context.Background()); err != nil {
				t.Fatalf("unexpected err %v", err)
			}

			nodes = client.nodes()
			sort.Strings(nodes)
			if len(nodes) != 3 ||
				nodes[0] != "127.0.1.1:1" ||
				nodes[1] != "127.0.2.1:2" ||
				nodes[2] != "127.0.3.1:3" {
				t.Fatalf("unexpected nodes %v", nodes)
			}
		}

		t.Run("slots", func(t *testing.T) {
			var first int64
			client, err := newClusterClient(
				&ClientOption{InitAddress: []string{"127.0.1.1:1", "127.0.2.1:2"}},
				func(dst string, opt *ClientOption) conn {
					return &mockConn{
						DoFn: func(cmd Completed) RedisResult {
							if atomic.LoadInt64(&first) == 1 {
								return singleSlotResp2
							}
							return slotsResp
						},
					}
				},
				newRetryer(defaultRetryDelayFn),
			)
			if err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			testFunc(t, client, &first)
		})

		t.Run("shards", func(t *testing.T) {
			var first int64
			client, err := newClusterClient(
				&ClientOption{InitAddress: []string{"127.0.1.1:1", "127.0.2.1:2"}},
				func(dst string, opt *ClientOption) conn {
					return &mockConn{
						DoFn: func(cmd Completed) RedisResult {
							if atomic.LoadInt64(&first) == 1 {
								return singleShardResp2
							}
							return shardsResp
						},
						VersionFn: func() int { return 8 },
					}
				},
				newRetryer(defaultRetryDelayFn),
			)
			if err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			testFunc(t, client, &first)
		})
	})

	t.Run("Refresh InitAddress which is not in CLUSTER SLOTS / CLUSTER SHARDS should be hidden", func(t *testing.T) {
		testFunc := func(t *testing.T, client *clusterClient, num *int64) {
			nodesWithHidden := client.nodes()
			sort.Strings(nodesWithHidden)
			if len(nodesWithHidden) != 4 ||
				nodesWithHidden[0] != "127.0.0.1:0" ||
				nodesWithHidden[1] != "127.0.1.1:1" ||
				nodesWithHidden[2] != "127.0.2.1:2" ||
				nodesWithHidden[3] != "redis.example.com" {
				t.Fatalf("unexpected nodes %v", nodesWithHidden)
			}

			nodes := client.Nodes()
			_, ok := nodes["127.0.0.1:0"]
			_, ok2 := nodes["127.0.1.1:1"]
			if len(nodes) != 2 || !ok || !ok2 {
				t.Fatalf("unexpected nodes %v", nodes)
			}

			atomic.AddInt64(num, 1)

			if err := client.refresh(context.Background()); err != nil {
				t.Fatalf("unexpected err %v", err)
			}

			nodesWithHidden = client.nodes()
			sort.Strings(nodesWithHidden)
			if len(nodesWithHidden) != 4 ||
				nodesWithHidden[0] != "127.0.1.1:1" ||
				nodesWithHidden[1] != "127.0.2.1:2" ||
				nodesWithHidden[2] != "127.0.3.1:3" ||
				nodesWithHidden[3] != "redis.example.com" {
				t.Fatalf("unexpected nodes %v", nodesWithHidden)
			}

			nodes = client.Nodes()
			_, ok = nodes["127.0.3.1:3"]
			if len(nodes) != 1 || !ok {
				t.Fatalf("unexpected nodes %v", nodes)
			}
		}

		t.Run("slots", func(t *testing.T) {
			var first int64
			client, err := newClusterClient(
				&ClientOption{InitAddress: []string{"127.0.1.1:1", "127.0.2.1:2", "redis.example.com"}},
				func(dst string, opt *ClientOption) conn {
					return &mockConn{
						DoFn: func(cmd Completed) RedisResult {
							if atomic.LoadInt64(&first) == 1 {
								return singleSlotResp2
							}
							return slotsResp
						},
					}
				},
				newRetryer(defaultRetryDelayFn),
			)
			if err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			testFunc(t, client, &first)
		})

		t.Run("shards", func(t *testing.T) {
			var first int64
			client, err := newClusterClient(
				&ClientOption{InitAddress: []string{"127.0.1.1:1", "127.0.2.1:2", "redis.example.com"}},
				func(dst string, opt *ClientOption) conn {
					return &mockConn{
						DoFn: func(cmd Completed) RedisResult {
							if atomic.LoadInt64(&first) == 1 {
								return singleShardResp2
							}
							return shardsResp
						},
						VersionFn: func() int { return 8 },
					}
				},
				newRetryer(defaultRetryDelayFn),
			)
			if err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			testFunc(t, client, &first)
		})
	})

	t.Run("Shards tls", func(t *testing.T) {
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{"127.0.0.1:0"}, TLSConfig: &tls.Config{}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return shardsRespTls
					},
					VersionFn: func() int { return 8 },
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		nodes := client.nodes()
		sort.Strings(nodes)
		if len(nodes) != 4 ||
			nodes[0] != "127.0.0.1:0" ||
			nodes[1] != "127.0.1.1:1" ||
			nodes[2] != "127.0.2.1:2" ||
			nodes[3] != "127.0.3.1:3" {
			t.Fatalf("unexpected nodes %v", nodes)
		}
	})

	t.Run("Refresh cluster which has only primary node per shard with SendToReplica option", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiRespWithoutReplicas
				}
				return RedisResult{}
			},
		}

		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				SendToReplicas: func(cmd Completed) bool {
					return true
				},
			},
			func(dst string, opt *ClientOption) conn {
				copiedM := *m
				return &copiedM
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		if client.wslots[0] != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 0")
		}
		if client.wslots[8192] != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 8192")
		}
		if client.wslots[8193] != client.conns["127.0.1.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 8193")
		}
		if client.wslots[16383] != client.conns["127.0.1.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 16383")
		}
		if client.rslots[0][0].conn != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to rslot 0")
		}
		if client.rslots[8192][0].conn != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to rslot 8192")
		}
		if client.rslots[8193][0].conn != client.conns["127.0.1.1:0"].conn {
			t.Fatalf("unexpected node assigned to rslot 8193")
		}
		if client.rslots[16383][0].conn != client.conns["127.0.1.1:0"].conn {
			t.Fatalf("unexpected node assigned to rslot 16383")
		}
	})

	t.Run("Refresh cluster which has multi nodes per shard with SendToReplica option", func(t *testing.T) {
		primaryNodeConn := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}

		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				SendToReplicas: func(cmd Completed) bool {
					return true
				},
			},
			func(dst string, opt *ClientOption) conn {
				// Every node, primaries included, is dialed with READONLY so a primary demoted by a failover can serve
				// replica reads over its reused conn instead of returning MOVED.
				if !opt.ReplicaOnly {
					t.Fatalf("unexpected missing replicaOnly option in node %s", dst)
				}
				if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" {
					return primaryNodeConn
				}
				return replicaNodeConn
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		if client.wslots[0] != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 0")
		}
		if client.wslots[8192] != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 8192")
		}
		if client.wslots[8193] != client.conns["127.0.2.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 8193")
		}
		if client.wslots[16383] != client.conns["127.0.2.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 16383")
		}
		if client.rslots[0][0].conn != client.conns["127.0.1.1:1"].conn {
			t.Fatalf("unexpected node assigned to rslot 0")
		}
		if client.rslots[8192][0].conn != client.conns["127.0.1.1:1"].conn {
			t.Fatalf("unexpected node assigned to rslot 8192")
		}
		if client.rslots[8193][0].conn != client.conns["127.0.3.1:1"].conn {
			t.Fatalf("unexpected node assigned to rslot 8193")
		}
		if client.rslots[16383][0].conn != client.conns["127.0.3.1:1"].conn {
			t.Fatalf("unexpected node assigned to rslot 16383")
		}
	})

	t.Run("Negative ShardRefreshInterval", func(t *testing.T) {
		_, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				ClusterOption: ClusterOption{
					ShardsRefreshInterval: -1 * time.Millisecond,
				},
			},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return singleSlotResp
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if !errors.Is(err, ErrInvalidShardsRefreshInterval) {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Refresh cluster which has only primary node per shard with ReplicaSelector option", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiRespWithoutReplicas
				}
				return RedisResult{}
			},
		}

		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				SendToReplicas: func(cmd Completed) bool {
					return true
				},
				ReplicaSelector: func(slot uint16, replicas []NodeInfo) int {
					return 0
				},
			},
			func(dst string, opt *ClientOption) conn {
				copiedM := *m
				return &copiedM
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		if client.wslots[0] != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 0")
		}
		if client.wslots[8192] != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 8192")
		}
		if client.wslots[8193] != client.conns["127.0.1.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 8193")
		}
		if client.wslots[16383] != client.conns["127.0.1.1:0"].conn {
			t.Fatalf("unexpected node assigned to pslot 16383")
		}
		if client.rslots[0][0].conn != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to rslot 0")
		}
		if client.rslots[8192][0].conn != client.conns["127.0.0.1:0"].conn {
			t.Fatalf("unexpected node assigned to rslot 8192")
		}
		if client.rslots[8193][0].conn != client.conns["127.0.1.1:0"].conn {
			t.Fatalf("unexpected node assigned to rslot 8193")
		}
		if client.rslots[16383][0].conn != client.conns["127.0.1.1:0"].conn {
			t.Fatalf("unexpected node assigned to rslot 16383")
		}
	})

	t.Run("Refresh cluster which has multi replicas per shard with ReplicaSelector option. Returned index is within range", func(t *testing.T) {
		primaryNodeConn := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiRespWithMultiReplicas
				}
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn1 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn2 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn3 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}

		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				SendToReplicas: func(cmd Completed) bool {
					return true
				},
				ReplicaSelector: func(slot uint16, replicas []NodeInfo) int {
					return 1
				},
			},
			func(dst string, opt *ClientOption) conn {
				switch {
				case dst == "127.0.0.2:1" || dst == "127.0.1.2:1":
					return replicaNodeConn1
				case dst == "127.0.0.3:2" || dst == "127.0.1.3:2":
					return replicaNodeConn2
				case dst == "127.0.0.4:3" || dst == "127.0.1.4:3":
					return replicaNodeConn3
				default:
					return primaryNodeConn
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		if client.wslots[0] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 0")
		}
		if client.wslots[8192] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 8192")
		}
		if client.wslots[8193] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 8193")
		}
		if client.wslots[16383] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 16383")
		}
		if client.rslots[0][0].conn != replicaNodeConn2 {
			t.Fatalf("unexpected node assigned to rslot 0")
		}
		if client.rslots[8192][0].conn != replicaNodeConn2 {
			t.Fatalf("unexpected node assigned to rslot 8192")
		}
		if client.rslots[8193][0].conn != replicaNodeConn2 {
			t.Fatalf("unexpected node assigned to rslot 8193")
		}
		if client.rslots[16383][0].conn != replicaNodeConn2 {
			t.Fatalf("unexpected node assigned to rslot 16383")
		}
	})

	t.Run("Refresh cluster which has multi replicas per shard with ReplicaSelector option. Returned index is out of range", func(t *testing.T) {
		primaryNodeConn := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiRespWithMultiReplicas
				}
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn1 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn2 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn3 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}

		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				SendToReplicas: func(cmd Completed) bool {
					return true
				},
				ReplicaSelector: func(slot uint16, replicas []NodeInfo) int {
					return -1
				},
			},
			func(dst string, opt *ClientOption) conn {
				switch {
				case dst == "127.0.0.2:1" || dst == "127.0.1.2:1":
					return replicaNodeConn1
				case dst == "127.0.0.3:2" || dst == "127.0.1.3:2":
					return replicaNodeConn2
				case dst == "127.0.0.4:3" || dst == "127.0.1.4:3":
					return replicaNodeConn3
				default:
					return primaryNodeConn
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		if client.wslots[0] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 0")
		}
		if client.wslots[8192] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 8192")
		}
		if client.wslots[8193] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 8193")
		}
		if client.wslots[16383] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 16383")
		}
		if client.rslots[0][0].conn != primaryNodeConn {
			t.Fatalf("unexpected node assigned to rslot 0")
		}
		if client.rslots[8192][0].conn != primaryNodeConn {
			t.Fatalf("unexpected node assigned to rslot 8192")
		}
		if client.rslots[8193][0].conn != primaryNodeConn {
			t.Fatalf("unexpected node assigned to rslot 8193")
		}
		if client.rslots[16383][0].conn != primaryNodeConn {
			t.Fatalf("unexpected node assigned to rslot 16383")
		}
	})

	t.Run("Refresh cluster which has multi replicas with az", func(t *testing.T) {
		primaryNodeConn := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiRespWithMultiReplicas
				}
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
			AZFn: func() string {
				return "us-west-1a"
			},
		}
		replicaNodeConn1 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
			AZFn: func() string {
				return "us-west-1a"
			},
		}
		replicaNodeConn2 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
			AZFn: func() string {
				return "us-west-1b"
			},
		}
		replicaNodeConn3 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
			AZFn: func() string {
				return "us-west-1c"
			},
		}

		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				SendToReplicas: func(cmd Completed) bool {
					return true
				},
				ReplicaSelector: func(slot uint16, replicas []NodeInfo) int {
					for i, replica := range replicas {
						if replica.AZ == "us-west-1b" {
							return i
						}
					}
					return -1
				},
				EnableReplicaAZInfo: true,
			},
			func(dst string, opt *ClientOption) conn {
				switch {
				case dst == "127.0.0.2:1" || dst == "127.0.1.2:1":
					return replicaNodeConn1
				case dst == "127.0.0.3:2" || dst == "127.0.1.3:2":
					return replicaNodeConn2
				case dst == "127.0.0.4:3" || dst == "127.0.1.4:3":
					return replicaNodeConn3
				default:
					return primaryNodeConn
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		if client.wslots[0] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 0")
		}
		if client.wslots[8192] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 8192")
		}
		if client.wslots[8193] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 8193")
		}
		if client.wslots[16383] != primaryNodeConn {
			t.Fatalf("unexpected node assigned to pslot 16383")
		}
		if client.rslots[0][0].conn != replicaNodeConn2 {
			t.Fatalf("unexpected node assigned to rslot 0")
		}
		if client.rslots[8192][0].conn != replicaNodeConn2 {
			t.Fatalf("unexpected node assigned to rslot 8192")
		}
		if client.rslots[8193][0].conn != replicaNodeConn2 {
			t.Fatalf("unexpected node assigned to rslot 8193")
		}
		if client.rslots[16383][0].conn != replicaNodeConn2 {
			t.Fatalf("unexpected node assigned to rslot 16383")
		}
	})

	t.Run("Refresh cluster which has multi replicas with ReadNodeSelector option", func(t *testing.T) {
		primaryNodeConn := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiRespWithMultiReplicas
				}
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn1 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn2 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}
		replicaNodeConn3 := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				return RedisResult{
					err: errors.New("unexpected call"),
				}
			},
		}

		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				SendToReplicas: func(cmd Completed) bool {
					return true
				},
				ReadNodeSelector: func(slot uint16, nodes []NodeInfo) int {
					return 0
				},
			},
			func(dst string, opt *ClientOption) conn {
				switch {
				case dst == "127.0.0.2:1" || dst == "127.0.1.2:1":
					return replicaNodeConn1
				case dst == "127.0.0.3:2" || dst == "127.0.1.3:2":
					return replicaNodeConn2
				case dst == "127.0.0.4:3" || dst == "127.0.1.4:3":
					return replicaNodeConn3
				default:
					return primaryNodeConn
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		for i := range 16384 {
			if client.wslots[i] != primaryNodeConn {
				t.Fatalf("unexpected node assigned to pslot %d", i)
			}
		}

		for i := range 16384 {
			if len(client.rslots[i]) != 4 {
				t.Fatalf("unexpected number of replicas for rslot %d, expected 4, got %d", i, len(client.rslots[i]))
			}
		}

		for i := range 16384 {
			for j := range 4 {
				if j == 0 && client.rslots[i][j].conn != primaryNodeConn {
					t.Fatalf("unexpected node assigned to rslot %d at index %d", i, j)
				} else if j == 1 && client.rslots[i][j].conn != replicaNodeConn1 {
					t.Fatalf("unexpected node assigned to rslot %d at index %d", i, j)
				} else if j == 2 && client.rslots[i][j].conn != replicaNodeConn2 {
					t.Fatalf("unexpected node assigned to rslot %d at index %d", i, j)
				} else if j == 3 && client.rslots[i][j].conn != replicaNodeConn3 {
					t.Fatalf("unexpected node assigned to rslot %d at index %d", i, j)
				}
			}
		}
	})
}

//gocyclo:ignore
func TestClusterClient(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	m := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			return RedisResult{}
		},
		DoStreamFn: func(cmd Completed) RedisResultStream {
			return NewErrorResultStream(errors.New(cmd.Commands()[1]))
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoMultiStreamFn: func(cmd ...Completed) MultiRedisResultStream {
			return MultiRedisResultStream{e: errors.New(cmd[0].Commands()[1])}
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Do"), nil)
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Info"), nil)
			},
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "DoCache"), nil)
			},
		},
	}

	client, err := newClusterClient(
		&ClientOption{InitAddress: []string{"127.0.0.1:0"}},
		func(dst string, opt *ClientOption) conn {
			return m
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("Nodes", func(t *testing.T) {
		nodes := client.Nodes()
		if len(nodes) != 4 || nodes["127.0.0.1:0"] == nil || nodes["127.0.1.1:1"] == nil ||
			nodes["127.0.2.1:0"] == nil || nodes["127.0.3.1:1"] == nil {
			t.Fatalf("unexpected Nodes")
		}
	})

	t.Run("Mode", func(t *testing.T) {
		if client.Mode() != ClientModeCluster {
			t.Fatalf("unexpected mode %v", client.Mode())
		}
	})

	t.Run("Delegate Do with no slot", func(t *testing.T) {
		c := client.B().Info().Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "Info" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Delegate Do", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "Do" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Delegate DoStream", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if s := client.DoStream(context.Background(), c); s.Error().Error() != "Do" {
			t.Fatalf("unexpected response %v", s.Error())
		}
	})

	t.Run("Delegate DoMulti Empty", func(t *testing.T) {
		if resps := client.DoMulti(context.Background()); resps != nil {
			t.Fatalf("unexpected response %v", resps)
		}
	})

	t.Run("Delegate DoMultiStream Empty", func(t *testing.T) {
		if s := client.DoMultiStream(context.Background()); s.Error() != io.EOF {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Delegate DoMulti Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Delegate DoMultiStream Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		if s := client.DoMultiStream(context.Background(), c1, c2); s.Error().Error() != "K1{a}" {
			t.Fatalf("unexpected response %v", s.Error())
		}
	})

	t.Run("Delegate DoMulti Single Slot + Init Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Info().Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "INFO" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Delegate DoMultiStream Single Slot + Init Slot", func(t *testing.T) {
		c1 := client.B().Info().Section("ANY").Build()
		c2 := client.B().Get().Key("K1{a}").Build()
		if s := client.DoMultiStream(context.Background(), c1, c2); s.Error().Error() != "ANY" {
			t.Fatalf("unexpected response %v", s.Error())
		}
	})

	t.Run("Delegate DoMulti Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMixCxSlot {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMulti(context.Background(), c1, c2, c3)
	})

	t.Run("Delegate DoMultiStream Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); !strings.Contains(err.(string), "across multiple slots") {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMultiStream(context.Background(), c1, c2, c3)
	})

	t.Run("Delegate DoMulti Multi Slot", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Delegate DoCache", func(t *testing.T) {
		c := client.B().Get().Key("DoCache").Cache()
		if v, err := client.DoCache(context.Background(), c, 100).ToString(); err != nil || v != "DoCache" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Delegate DoMultiCache Empty", func(t *testing.T) {
		if resps := client.DoMultiCache(context.Background()); resps != nil {
			t.Fatalf("unexpected response %v", resps)
		}
	})

	t.Run("Delegate DoMultiCache Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{a}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Delegate DoMultiCache Multi Slot", func(t *testing.T) {
		multi := make([]CacheableTTL, 500)
		for i := range multi {
			multi[i] = CT(client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Cache(), time.Second)
		}
		resps := client.DoMultiCache(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Delegate Receive", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		m.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Delegate Receive Redis Err", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		e := &RedisError{}
		m.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		if err := client.Receive(context.Background(), c, func(message PubSubMessage) {}); err != e {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Delegate Close", func(t *testing.T) {
		once := sync.Once{}
		called := make(chan struct{})
		m.CloseFn = func() {
			once.Do(func() { close(called) })
		}
		client.Close()
		<-called
		select {
		case _, ok := <-client.stopCh:
			if ok {
				t.Fatalf("stopCh should be closed")
			}
		}
	})

	t.Run("Dedicated Do clears UnblockOnCancel", func(t *testing.T) {
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				if cmd.IsUnblockOnCancel() || !cmd.IsBlock() {
					t.Fatalf("unexpected command flags %v", cmd)
				}
				return NewResult(strmsg('+', "Delegate"), nil)
			},
		}
		m.AcquireFn = func() wire { return w }
		m.StoreFn = func(ww wire) {}
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Do(context.Background(), c.B().Blpop().Key("a").Timeout(0).Build().UnblockOnCancel()).Error()
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated Err, but no retry", func(t *testing.T) {
		v := errors.New("fn err")
		if err := client.Dedicated(func(client DedicatedClient) error {
			return v
		}); err != v {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated Cross Slot Err", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		m.AcquireFn = func() wire { return &mockWire{} }
		client.Dedicated(func(c DedicatedClient) error {
			c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
			return c.Do(context.Background(), c.B().Get().Key("b").Build()).Error()
		})
	})

	t.Run("Dedicated Cross Slot Err Multi", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		m.AcquireFn = func() wire {
			return &mockWire{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{strmsg('+', "a")}), nil),
					}}
				},
			}
		}
		client.Dedicated(func(c DedicatedClient) (err error) {
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("b").Build(),
				c.B().Exec().Build(),
			)
			return nil
		})
	})

	t.Run("Dedicated Multi Cross Slot Err", func(t *testing.T) {
		m.AcquireFn = func() wire { return &mockWire{} }
		err := client.Dedicated(func(c DedicatedClient) (err error) {
			defer func() {
				err = errors.New(recover().(string))
			}()
			c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("b").Build(),
			)
			return nil
		})
		if err == nil || err.Error() != panicMsgCxSlot {
			t.Errorf("Multi should panic if cross slots is used")
		}
	})

	t.Run("Dedicated Delegate Receive Redis Err", func(t *testing.T) {
		e := &RedisError{}
		w := &mockWire{
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return e
			},
		}
		m.AcquireFn = func() wire {
			return w
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Receive(context.Background(), c.B().Subscribe().Channel("a").Build(), func(msg PubSubMessage) {})
		}); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated Delegate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		m.AcquireFn = func() wire {
			return w
		}
		stored := false
		m.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if v := c.DoMulti(context.Background()); len(v) != 0 {
				t.Fatalf("received unexpected response %v", v)
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Info().Build(),
				c.B().Info().Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)[3].val.values() {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-ch; err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			c.Close()
			return nil
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicated Delegate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		m.AcquireFn = func() wire {
			return w
		}
		stored := false
		m.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		c, cancel := client.Dedicate()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v := c.DoMulti(context.Background()); len(v) != 0 {
			t.Fatalf("received unexpected response %v", v)
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Info().Build(),
			c.B().Info().Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Multi().Build(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
			c.B().Exec().Build(),
		)[3].val.values() {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		c.Close()
		cancel()

		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicate Delegate Release On Close", func(t *testing.T) {
		stored := 0
		w := &mockWire{}
		m.AcquireFn = func() wire { return w }
		m.StoreFn = func(ww wire) { stored++ }
		c, _ := client.Dedicate()
		c.Do(context.Background(), c.B().Get().Key("a").Build())

		c.Close()

		if stored != 1 {
			t.Fatalf("unexpected stored count %v", stored)
		}
	})

	t.Run("Dedicate Delegate No Duplicate Release", func(t *testing.T) {
		stored := 0
		w := &mockWire{}
		m.AcquireFn = func() wire { return w }
		m.StoreFn = func(ww wire) { stored++ }
		c, cancel := client.Dedicate()
		c.Do(context.Background(), c.B().Get().Key("a").Build())

		c.Close()
		c.Close() // should have no effect
		cancel()  // should have no effect
		cancel()  // should have no effect

		if stored != 1 {
			t.Fatalf("unexpected stored count %v", stored)
		}
	})

	t.Run("Dedicated SetPubSubHooks Released", func(t *testing.T) {
		c, cancel := client.Dedicate()
		ch1 := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		ch2 := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		<-ch1
		cancel()
		<-ch2
	})

	t.Run("Dedicated SetPubSubHooks Close", func(t *testing.T) {
		c, cancel := client.Dedicate()
		defer cancel()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		c.Close()
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", ch)
		}
	})

	t.Run("Dedicated SetPubSubHooks Released", func(t *testing.T) {
		c, cancel := client.Dedicate()
		defer cancel()
		if ch := c.SetPubSubHooks(PubSubHooks{}); ch != nil {
			t.Fatalf("unexpected ret %v", ch)
		}
	})

	t.Run("Dedicate ErrDedicatedClientRecycled after released", func(t *testing.T) {
		check := func(err error) {
			if !errors.Is(err, ErrDedicatedClientRecycled) {
				t.Fatalf("unexpected err %v", err)
			}
		}
		for _, closeFn := range []func(client DedicatedClient, cancel func()){
			func(client DedicatedClient, cancel func()) {
				client.Close()
			},
			func(client DedicatedClient, cancel func()) {
				cancel()
			},
		} {
			c, cancel := client.Dedicate()
			closeFn(c, cancel)
			for _, fn := range []func(){
				func() {
					resp := c.Do(context.Background(), c.B().Get().Key("k").Build())
					check(resp.Error())
				},
				func() {
					resp := c.DoMulti(context.Background(), c.B().Get().Key("k").Build())
					for _, r := range resp {
						check(r.Error())
					}
				},
				func() {
					err := c.Receive(context.Background(), c.B().Subscribe().Channel("k").Build(), func(msg PubSubMessage) {})
					check(err)
				},
				func() {
					ch := c.SetPubSubHooks(PubSubHooks{})
					check(<-ch)
				},
			} {
				fn()
			}
		}
	})
}

//gocyclo:ignore
func TestClusterClient_SendToOnlyPrimaryNodes(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
			"GET K1{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
	}
	replicaNodeConn := &mockConn{}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return false
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary nodes
				return primaryNodeConn
			} else { // replica nodes
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("Do", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "GET Do" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot + Init Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Info().Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "INFO" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMixCxSlot {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMulti(context.Background(), c1, c2, c3)
	})

	t.Run("DoMulti Multi Slot", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("DoCache", func(t *testing.T) {
		c := client.B().Get().Key("DoCache").Cache()
		if v, err := client.DoCache(context.Background(), c, 100).ToString(); err != nil || v != "GET DoCache" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{a}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		multi := make([]CacheableTTL, 500)
		for i := range multi {
			multi[i] = CT(client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Cache(), time.Second)
		}
		resps := client.DoMultiCache(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Receive", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}

		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Receive Redis Err", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		e := &RedisError{}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		if err := client.Receive(context.Background(), c, func(message PubSubMessage) {}); err != e {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Dedicated Err", func(t *testing.T) {
		v := errors.New("fn err")
		if err := client.Dedicated(func(client DedicatedClient) error {
			return v
		}); err != v {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated Cross Slot Err", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		client.Dedicated(func(c DedicatedClient) error {
			c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
			return c.Do(context.Background(), c.B().Get().Key("b").Build()).Error()
		})
	})

	t.Run("Dedicated Cross Slot Err Multi", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire {
			return &mockWire{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{strmsg('+', "a")}), nil),
					}}
				},
			}
		}
		client.Dedicated(func(c DedicatedClient) (err error) {
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("b").Build(),
				c.B().Exec().Build(),
			)
			return nil
		})
	})

	t.Run("Dedicated Multi Cross Slot Err", func(t *testing.T) {
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		err := client.Dedicated(func(c DedicatedClient) (err error) {
			defer func() {
				err = errors.New(recover().(string))
			}()
			c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("b").Build(),
			)
			return nil
		})
		if err == nil || err.Error() != panicMsgCxSlot {
			t.Errorf("Multi should panic if cross slots is used")
		}
	})

	t.Run("Dedicated Receive Redis Err", func(t *testing.T) {
		e := &RedisError{}
		w := &mockWire{
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return e
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {})
		}); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if v := c.DoMulti(context.Background()); len(v) != 0 {
				t.Fatalf("received unexpected response %v", v)
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Info().Build(),
				c.B().Info().Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)[3].val.values() {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-ch; err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			c.Close()
			return nil
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		c, cancel := client.Dedicate()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v := c.DoMulti(context.Background()); len(v) != 0 {
			t.Fatalf("received unexpected response %v", v)
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Info().Build(),
			c.B().Info().Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Multi().Build(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
			c.B().Exec().Build(),
		)[3].val.values() {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		c.Close()
		cancel()

		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})
}

//gocyclo:ignore
func TestClusterClient_SendToOnlyReplicaNodes(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
		},
	}
	replicaNodeConn := &mockConn{
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return true
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary nodes
				return primaryNodeConn
			} else { // replica nodes
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("Do", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "GET Do" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot + Init Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Info().Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "INFO" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMixCxSlot {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMulti(context.Background(), c1, c2, c3)
	})

	t.Run("DoMulti Multi Slot", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("DoCache", func(t *testing.T) {
		c := client.B().Get().Key("DoCache").Cache()
		if v, err := client.DoCache(context.Background(), c, 100).ToString(); err != nil || v != "GET DoCache" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{a}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		multi := make([]CacheableTTL, 500)
		for i := range multi {
			multi[i] = CT(client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Cache(), time.Second)
		}
		resps := client.DoMultiCache(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Receive", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Receive Redis Err", func(t *testing.T) {
		c := client.B().Ssubscribe().Channel("ch").Build()
		e := &RedisError{}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		if err := client.Receive(context.Background(), c, func(message PubSubMessage) {}); err != e {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Dedicated Cross Slot Err", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		client.Dedicated(func(c DedicatedClient) error {
			c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
			return c.Do(context.Background(), c.B().Get().Key("b").Build()).Error()
		})
	})

	t.Run("Dedicated Cross Slot Err Multi", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire {
			return &mockWire{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{strmsg('+', "a")}), nil),
					}}
				},
			}
		}
		client.Dedicated(func(c DedicatedClient) (err error) {
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("b").Build(),
				c.B().Exec().Build(),
			)
			return nil
		})
	})

	t.Run("Dedicated Multi Cross Slot Err", func(t *testing.T) {
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		err := client.Dedicated(func(c DedicatedClient) (err error) {
			defer func() {
				err = errors.New(recover().(string))
			}()
			c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("b").Build(),
			)
			return nil
		})
		if err == nil || err.Error() != panicMsgCxSlot {
			t.Errorf("Multi should panic if cross slots is used")
		}
	})

	t.Run("Dedicated Receive Redis Err", func(t *testing.T) {
		e := &RedisError{}
		w := &mockWire{
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return e
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		replicaNodeConn.AcquireFn = func() wire {
			return w
		} // Subscribe can work on replicas
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Receive(context.Background(), c.B().Subscribe().Channel("a").Build(), func(msg PubSubMessage) {})
		}); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if v := c.DoMulti(context.Background()); len(v) != 0 {
				t.Fatalf("received unexpected response %v", v)
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Info().Build(),
				c.B().Info().Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)[3].val.values() {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-ch; err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			c.Close()
			return nil
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		c, cancel := client.Dedicate()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v := c.DoMulti(context.Background()); len(v) != 0 {
			t.Fatalf("received unexpected response %v", v)
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Info().Build(),
			c.B().Info().Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Multi().Build(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
			c.B().Exec().Build(),
		)[3].val.values() {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		c.Close()
		cancel()

		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})
}

//gocyclo:ignore
func TestClusterClient_SendReadOperationToReplicaNodesWriteOperationToPrimaryNodes(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
			"SET Do V": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "SET Do V"), nil)
			},
			"SET K2{a} V2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "SET K2{a} V2{a}"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "SET K1") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "SET K2") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "MULTI") {
					resps[i] = NewResult(strmsg('+', "MULTI"), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "EXEC") {
					resps[i] = NewResult(strmsg('+', "EXEC"), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
	}
	replicaNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "GET K1") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
			"GET K1{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Cmd.Commands(), " "), "GET K1") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return cmd.IsReadOnly()
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary nodes
				return primaryNodeConn
			} else { // replica nodes
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("Do read operation", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "GET Do" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Do write operation", func(t *testing.T) {
		c := client.B().Set().Key("Do").Value("V").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "SET Do V" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot All Read Operations", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot Read Operation And Write Operation", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Set().Key("K2{a}").Value("V2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "SET K2{a} V2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot Operations + Init Slot", func(t *testing.T) {
		c1 := client.B().Multi().Build()
		c2 := client.B().Set().Key("K1{a}").Value("V1{a}").Build()
		c3 := client.B().Set().Key("K2{a}").Value("V2{a}").Build()
		c4 := client.B().Exec().Build()
		resps := client.DoMulti(context.Background(), c1, c2, c3, c4)
		if v, err := resps[0].ToString(); err != nil || v != "MULTI" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "SET K1{a} V1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "SET K2{a} V2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "EXEC" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMixCxSlot {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMulti(context.Background(), c1, c2, c3)
	})

	t.Run("DoMulti Multi Slot All Read Operations", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})
	t.Run("DoMulti Multi Slot Read & Write Operations", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			if i%2 == 0 {
				multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
			} else {
				multi[i] = client.B().Set().Key(fmt.Sprintf("K2{%d}", i)).Value(fmt.Sprintf("V2{%d}", i)).Build()
			}
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if i%2 == 0 {
				if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			} else {
				if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("SET K2{%d} V2{%d}", i, i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
		}
	})

	t.Run("DoCache Operation", func(t *testing.T) {
		c := client.B().Get().Key("DoCache").Cache()
		if v, err := client.DoCache(context.Background(), c, 100).ToString(); err != nil || v != "GET DoCache" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{a}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		multi := make([]CacheableTTL, 500)
		for i := range multi {
			multi[i] = CT(client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Cache(), time.Second)
		}
		resps := client.DoMultiCache(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Receive", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Receive Redis Err", func(t *testing.T) {
		c := client.B().Ssubscribe().Channel("ch").Build()
		e := &RedisError{}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		if err := client.Receive(context.Background(), c, func(message PubSubMessage) {}); err != e {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Dedicated Cross Slot Err", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		client.Dedicated(func(c DedicatedClient) error {
			c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
			return c.Do(context.Background(), c.B().Get().Key("b").Build()).Error()
		})
	})

	t.Run("Dedicated Cross Slot Err Multi", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire {
			return &mockWire{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{strmsg('+', "a")}), nil),
					}}
				},
			}
		}
		client.Dedicated(func(c DedicatedClient) (err error) {
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("b").Build(),
				c.B().Exec().Build(),
			)
			return nil
		})
	})

	t.Run("Dedicated Multi Cross Slot Err", func(t *testing.T) {
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		err := client.Dedicated(func(c DedicatedClient) (err error) {
			defer func() {
				err = errors.New(recover().(string))
			}()
			c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("b").Build(),
			)
			return nil
		})
		if err == nil || err.Error() != panicMsgCxSlot {
			t.Errorf("Multi should panic if cross slots is used")
		}
	})

	t.Run("Dedicated Receive Redis Err", func(t *testing.T) {
		e := &RedisError{}
		w := &mockWire{
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return e
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		replicaNodeConn.AcquireFn = func() wire {
			return w
		} // Subscribe can work on replicas
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Receive(context.Background(), c.B().Subscribe().Channel("a").Build(), func(msg PubSubMessage) {})
		}); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if v := c.DoMulti(context.Background()); len(v) != 0 {
				t.Fatalf("received unexpected response %v", v)
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Info().Build(),
				c.B().Info().Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)[3].val.values() {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-ch; err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			c.Close()
			return nil
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		c, cancel := client.Dedicate()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v := c.DoMulti(context.Background()); len(v) != 0 {
			t.Fatalf("received unexpected response %v", v)
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Info().Build(),
			c.B().Info().Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Multi().Build(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
			c.B().Exec().Build(),
		)[3].val.values() {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		c.Close()
		cancel()

		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})
}

//gocyclo:ignore
func TestClusterClient_SendPrimaryNodeOnlyButOneSlotAssigned(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return singleSlotResp
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "MULTI") {
					resps[i] = NewResult(strmsg('+', "MULTI"), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "EXEC") {
					resps[i] = NewResult(strmsg('+', "EXEC"), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return false
			},
		},
		func(dst string, opt *ClientOption) conn {
			return primaryNodeConn
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("DoMulti Init Slot Operations", func(t *testing.T) {
		c1 := client.B().Multi().Build()
		c2 := client.B().Exec().Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "MULTI" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "EXEC" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})
}

// isMoved reports whether a Redis error is a MOVED redirect.
//
//gocyclo:ignore
func isMoved(err *RedisError) bool {
	_, moved := err.IsMoved()
	return moved
}

func TestClusterClientErr(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	t.Run("not refresh on context error", func(t *testing.T) {
		var count int64
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		v := ctx.Err()
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					atomic.AddInt64(&count, 1)
					return slotsResp
				}
				return NewErrorResult(v)
			},
			DoStreamFn: func(cmd Completed) RedisResultStream {
				return NewErrorResultStream(v)
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				res := make([]RedisResult, len(multi))
				for i := range res {
					res[i] = NewErrorResult(v)
				}
				return &redisresults{s: res}
			},
			DoMultiStreamFn: func(cmd ...Completed) MultiRedisResultStream {
				return MultiRedisResultStream{e: v}
			},
			DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewErrorResult(v)
			},
			DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
				res := make([]RedisResult, len(multi))
				for i := range res {
					res[i] = NewErrorResult(v)
				}
				return &redisresults{s: res}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return v
			},
		}
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if err := client.Do(ctx, client.B().Get().Key("a").Build()).Error(); err != v {
			t.Fatalf("unexpected err %v", err)
		}
		if s := client.DoStream(ctx, client.B().Get().Key("a").Build()); s.Error() != v {
			t.Fatalf("unexpected err %v", s.Error())
		}
		if err := client.DoMulti(ctx, client.B().Get().Key("a").Build())[0].Error(); err != v {
			t.Fatalf("unexpected err %v", err)
		}
		if s := client.DoMultiStream(ctx, client.B().Get().Key("a").Build()); s.Error() != v {
			t.Fatalf("unexpected err %v", s.Error())
		}
		if err := client.DoCache(ctx, client.B().Get().Key("a").Cache(), 100).Error(); err != v {
			t.Fatalf("unexpected err %v", err)
		}
		if err := client.DoMultiCache(ctx, CT(client.B().Get().Key("a").Cache(), 100))[0].Error(); err != v {
			t.Fatalf("unexpected err %v", err)
		}
		if err := client.Receive(ctx, client.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != v {
			t.Fatalf("unexpected err %v", err)
		}
		if c := atomic.LoadInt64(&count); c != 1 {
			t.Fatalf("unexpected refresh count %v", c)
		}
	})

	t.Run("refresh err on pick", func(t *testing.T) {
		var first int64
		v := errors.New("refresh err")
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if atomic.AddInt64(&first, 1) == 1 {
					return singleSlotResp
				}
				return NewErrorResult(v)
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return v
			},
		}
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if err := client.Do(context.Background(), client.B().Get().Key("a").Build()).Error(); err != v {
			t.Fatalf("unexpected err %v", err)
		}
		if s := client.DoStream(context.Background(), client.B().Get().Key("a").Build()); s.Error() != v {
			t.Fatalf("unexpected err %v", s.Error())
		}
		if err := client.DoMulti(context.Background(), client.B().Get().Key("a").Build())[0].Error(); err != v {
			t.Fatalf("unexpected err %v", err)
		}
		if s := client.DoMultiStream(context.Background(), client.B().Get().Key("a").Build()); s.Error() != v {
			t.Fatalf("unexpected err %v", s.Error())
		}
		for _, resp := range client.DoMulti(context.Background(), client.B().Get().Key("a").Build(), client.B().Get().Key("b").Build()) {
			if err := resp.Error(); err != v {
				t.Fatalf("unexpected err %v", err)
			}
		}
		if err := client.DoCache(context.Background(), client.B().Get().Key("a").Cache(), 100).Error(); err != v {
			t.Fatalf("unexpected err %v", err)
		}
		if err := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100))[0].Error(); err != v {
			t.Fatalf("unexpected err %v", err)
		}
		for _, resp := range client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100), CT(client.B().Get().Key("b").Cache(), 100)) {
			if err := resp.Error(); err != v {
				t.Fatalf("unexpected err %v", err)
			}
		}
		if err := client.Receive(context.Background(), client.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != v {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("refresh empty on pick", func(t *testing.T) {
		m := &mockConn{DoFn: func(cmd Completed) RedisResult {
			return singleSlotResp
		}}
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if err := client.Do(context.Background(), client.B().Get().Key("a").Build()).Error(); err != ErrNoSlot {
			t.Fatalf("unexpected err %v", err)
		}
		if err := client.DoMulti(context.Background(), client.B().Get().Key("a").Build())[0].Error(); err != ErrNoSlot {
			t.Fatalf("unexpected err %v", err)
		}
		for _, resp := range client.DoMulti(context.Background(), client.B().Get().Key("a").Build(), client.B().Get().Key("b").Build()) {
			if err := resp.Error(); err != ErrNoSlot {
				t.Fatalf("unexpected err %v", err)
			}
		}
		if err := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100))[0].Error(); err != ErrNoSlot {
			t.Fatalf("unexpected err %v", err)
		}
		for _, resp := range client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100), CT(client.B().Get().Key("b").Cache(), 100)) {
			if err := resp.Error(); err != ErrNoSlot {
				t.Fatalf("unexpected err %v", err)
			}
		}
	})

	t.Run("refresh empty on pick in dedicated wire", func(t *testing.T) {
		m := &mockConn{DoFn: func(cmd Completed) RedisResult {
			return singleSlotResp
		}}
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		var ch <-chan error
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch = c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			return c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
		}); err != ErrNoSlot {
			t.Fatalf("unexpected err %v", err)
		}
		if err := <-ch; err != ErrNoSlot {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("refresh empty on pick in dedicated wire (multi)", func(t *testing.T) {
		m := &mockConn{DoFn: func(cmd Completed) RedisResult {
			return singleSlotResp
		}}
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		var ch <-chan error
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch = c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			for _, v := range c.DoMulti(context.Background(), c.B().Get().Key("a").Build()) {
				if err := v.Error(); err != nil {
					return err
				}
			}
			return nil
		}); err != ErrNoSlot {
			t.Fatalf("unexpected err %v", err)
		}
		if err := <-ch; err != ErrNoSlot {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("slot reconnect", func(t *testing.T) {
		var count, check int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				atomic.AddInt64(&check, 1)
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						return slotsMultiResp
					}
					if atomic.AddInt64(&count, 1) <= 3 {
						return NewResult(strmsg('-', "MOVED 0 :0"), nil)
					}
					return NewResult(strmsg('+', "b"), nil)
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.Do(context.Background(), client.B().Get().Key("a").Build()).ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if atomic.LoadInt64(&check) != 6 {
			t.Fatalf("unexpected check count %v", check)
		}
	})

	t.Run("slot moved", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						return slotsMultiResp
					}
					if atomic.AddInt64(&count, 1) <= 3 {
						return NewResult(strmsg('-', "MOVED 0 :1"), nil)
					}
					return NewResult(strmsg('+', "b"), nil)
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.Do(context.Background(), client.B().Get().Key("a").Build()).ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved to unknown endpoint", func(t *testing.T) {
		// The old owner knows the slot moved but not the new owner's endpoint, so it answers "?".
		newClient := func(t *testing.T) *clusterClient {
			var slotsCalls int64
			client, err := newClusterClient(
				&ClientOption{InitAddress: []string{":0"}},
				func(dst string, opt *ClientOption) conn {
					if strings.HasPrefix(dst, "?") {
						t.Errorf("dialed unknown endpoint %q", dst)
					}
					reply := func(cmd Completed) RedisResult {
						if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
							if atomic.AddInt64(&slotsCalls, 1) == 1 {
								return slotsResp // every slot on 127.0.0.1:0
							}
							return slotsMultiResp // slot 15495 now on 127.0.2.1:0
						}
						if dst == "127.0.0.1:0" {
							return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
						}
						return NewResult(strmsg('+', "OK"), nil)
					}
					return &mockConn{DoFn: reply, DoMultiFn: func(multi ...Completed) *redisresults {
						ret := make([]RedisResult, len(multi))
						for i, cmd := range multi {
							ret[i] = reply(cmd)
						}
						return &redisresults{s: ret}
					}, DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
						return reply(Completed(cmd))
					}, DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
						ret := make([]RedisResult, len(multi))
						for i, cmd := range multi {
							ret[i] = reply(Completed(cmd.Cmd))
						}
						return &redisresults{s: ret}
					}}
				},
				newRetryer(defaultRetryDelayFn),
			)
			if err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			return client
		}
		// "a" hashes to slot 15495. SET is not retryable, but MOVED means it did not run.
		client := newClient(t)
		if err := client.Do(context.Background(), client.B().Set().Key("a").Value("1").Build()).Error(); err != nil {
			t.Fatalf("Do: unexpected err %v", err)
		}
		client = newClient(t)
		for _, r := range client.DoMulti(context.Background(), client.B().Set().Key("a").Value("1").Build()) {
			if err := r.Error(); err != nil {
				t.Fatalf("DoMulti: unexpected err %v", err)
			}
		}
		client = newClient(t)
		if err := client.DoCache(context.Background(), client.B().Get().Key("a").Cache(), time.Second).Error(); err != nil {
			t.Fatalf("DoCache: unexpected err %v", err)
		}
		client = newClient(t)
		for _, r := range client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), time.Second)) {
			if err := r.Error(); err != nil {
				t.Fatalf("DoMultiCache: unexpected err %v", err)
			}
		}
	})

	t.Run("slot moved to unknown endpoint without a new owner keeps the MOVED reply", func(t *testing.T) {
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				if strings.HasPrefix(dst, "?") {
					t.Errorf("dialed unknown endpoint %q", dst)
				}
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						return slotsResp // the topology still names the old owner
					}
					return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		err = client.Do(context.Background(), client.B().Set().Key("a").Value("1").Build()).Error()
		if ret, ok := IsRedisErr(err); !ok || !isMoved(ret) {
			t.Fatalf("want the MOVED reply, got %v", err)
		}
	})

	t.Run("ask to unknown endpoint retries after refresh", func(t *testing.T) {
		var slotsCalls int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				if strings.HasPrefix(dst, "?") {
					t.Errorf("dialed unknown endpoint %q", dst)
				}
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						if atomic.AddInt64(&slotsCalls, 1) == 1 {
							return slotsResp
						}
						return slotsMultiResp
					}
					if dst == "127.0.0.1:0" {
						return NewResult(strmsg('-', "ASK 15495 ?:6379"), nil)
					}
					return NewResult(strmsg('+', "OK"), nil)
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if err := client.Do(context.Background(), client.B().Get().Key("a").Build()).Error(); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("slot moved to unknown endpoint shares one refresh", func(t *testing.T) {
		var slotsCalls int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						if atomic.AddInt64(&slotsCalls, 1) == 1 {
							return slotsResp
						}
						time.Sleep(20 * time.Millisecond) // keep the refresh in flight while others arrive
						return slotsMultiResp
					}
					if dst == "127.0.0.1:0" {
						return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
					}
					return NewResult(strmsg('+', "OK"), nil)
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		var wg sync.WaitGroup
		for i := 0; i < 50; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := client.Do(context.Background(), client.B().Set().Key("a").Value("1").Build()).Error(); err != nil {
					t.Errorf("unexpected err %v", err)
				}
			}()
		}
		wg.Wait()
		// One refresh at init, then the 50 redirects share the in-flight refreshes.
		if n := atomic.LoadInt64(&slotsCalls); n > 5 {
			t.Fatalf("50 concurrent redirects caused %d topology refreshes", n)
		}
	})

	t.Run("slot moved redirect once", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
							return slotsMultiResp
						}

						if strings.Contains(dst, ":0") {
							atomic.AddInt64(&count, 1)
							return NewResult(strmsg('-', "MOVED 0 :2"), nil)
						}

						return NewResult(strmsg('+', "b"), nil)
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		for range 10 {
			if v, err := client.Do(context.Background(), client.B().Get().Key("a").Build()).ToString(); err != nil || v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}

		if atomic.LoadInt64(&count) != 1 {
			t.Fatalf("unexpected count %v", count)
		}
	})

	t.Run("slot moved DoMulti (single)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					ret := make([]RedisResult, len(multi))
					if atomic.AddInt64(&count, 1) <= 3 {
						for i := range ret {
							ret[i] = NewResult(strmsg('-', "MOVED 0 :1"), nil)
						}
						return &redisresults{s: ret}
					}
					for i := range ret {
						ret[i] = NewResult(strmsg('+', multi[i].Commands()[1]), nil)
					}
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoMulti(context.Background(), client.B().Get().Key("a").Build())[0].ToString(); err != nil || v != "a" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved DoMulti (single) redirect once", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoMultiFn: func(multi ...Completed) *redisresults {
						ret := make([]RedisResult, len(multi))

						if strings.Contains(dst, ":0") {
							atomic.AddInt64(&count, 1)
							for i := range ret {
								ret[i] = NewResult(strmsg('-', "MOVED 0 :2"), nil)
							}
							return &redisresults{s: ret}
						}

						for i := range ret {
							ret[i] = NewResult(strmsg('+', multi[i].Commands()[1]), nil)
						}
						return &redisresults{s: ret}
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		for range 10 {
			if v, err := client.DoMulti(context.Background(), client.B().Get().Key("a").Build())[0].ToString(); err != nil || v != "a" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}

		if atomic.LoadInt64(&count) != 1 {
			t.Fatalf("unexpected count %v", count)
		}
	})

	t.Run("slot moved DoMulti transactions", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					switch atomic.AddInt64(&count, 1) {
					case 1:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('+', "4"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('+', "7"), nil),
						}}
					case 2:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "2"),
								strmsg('+', "3"),
							}), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "5"),
								strmsg('+', "6"),
							}), nil),
						}}
					}
					return nil
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		resps := client.DoMulti(
			context.Background(),
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("2{t}").Build(),
			client.B().Get().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("5{t}").Build(),
			client.B().Get().Key("6{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("7{t}").Build(),
		)
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[4].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"2", "3"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[5].ToString(); err != nil || v != "4" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[6].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[7].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[8].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[9].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"5", "6"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[10].ToString(); err != nil || v != "7" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved DoMulti transactions ASKING", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					switch atomic.AddInt64(&count, 1) {
					case 1:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('-', "ASK 0 :1"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('+', "4"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('-', "ASK 0 :1"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('+', "7"), nil),
						}}
					case 2:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "2"),
								strmsg('+', "3"),
							}), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "5"),
								strmsg('+', "6"),
							}), nil),
						}}
					}
					return nil
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		resps := client.DoMulti(
			context.Background(),
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("2{t}").Build(),
			client.B().Get().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("5{t}").Build(),
			client.B().Get().Key("6{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("7{t}").Build(),
		)
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[4].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"2", "3"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[5].ToString(); err != nil || v != "4" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[6].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[7].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[8].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[9].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"5", "6"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[10].ToString(); err != nil || v != "7" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved DoMulti except transactions", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					switch atomic.AddInt64(&count, 1) {
					case 1:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "2"),
								strmsg('+', "3"),
							}), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "5"),
								strmsg('+', "6"),
							}), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
						}}
					case 2:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "1"), nil),
							NewResult(strmsg('+', "4"), nil),
							NewResult(strmsg('+', "7"), nil),
						}}
					}
					return nil
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		resps := client.DoMulti(
			context.Background(),
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("2{t}").Build(),
			client.B().Get().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("5{t}").Build(),
			client.B().Get().Key("6{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("7{t}").Build(),
		)
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[4].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"2", "3"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[5].ToString(); err != nil || v != "4" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[6].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[7].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[8].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[9].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"5", "6"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[10].ToString(); err != nil || v != "7" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved DoMulti except transactions ASKING", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					switch atomic.AddInt64(&count, 1) {
					case 1:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('-', "ASK 0 :1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "2"),
								strmsg('+', "3"),
							}), nil),
							NewResult(strmsg('-', "ASK 0 :1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "5"),
								strmsg('+', "6"),
							}), nil),
							NewResult(strmsg('-', "ASK 0 :1"), nil),
						}}
					case 2:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "4"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "7"), nil),
						}}
					}
					return nil
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		resps := client.DoMulti(
			context.Background(),
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("2{t}").Build(),
			client.B().Get().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("5{t}").Build(),
			client.B().Get().Key("6{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("7{t}").Build(),
		)
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[4].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"2", "3"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[5].ToString(); err != nil || v != "4" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[6].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[7].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[8].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[9].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"5", "6"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[10].ToString(); err != nil || v != "7" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved DoMulti transactions mixed", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					switch atomic.AddInt64(&count, 1) {
					case 1:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('+', "7"), nil),
						}}
					case 2:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "2"),
								strmsg('+', "3"),
							}), nil),
							NewResult(strmsg('+', "4"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "5"),
								strmsg('+', "6"),
							}), nil),
						}}
					}
					return nil
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		resps := client.DoMulti(
			context.Background(),
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("2{t}").Build(),
			client.B().Get().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("5{t}").Build(),
			client.B().Get().Key("6{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("7{t}").Build(),
		)
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[4].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"2", "3"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[5].ToString(); err != nil || v != "4" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[6].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[7].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[8].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[9].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"5", "6"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[10].ToString(); err != nil || v != "7" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved DoMulti transactions mixed ASKING", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					switch atomic.AddInt64(&count, 1) {
					case 1:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('-', "ASK 0 :1"), nil),
							NewResult(strmsg('-', "ASK 0 :1"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('-', "ASK 0 :1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('-', "ASK 0 :1"), nil),
							NewResult(strmsg('-', "ASK 0 :1"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('+', "7"), nil),
						}}
					case 2:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "2"),
								strmsg('+', "3"),
							}), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "4"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(strmsg('+', "QUEUED"), nil),
							NewResult(slicemsg('*', []RedisMessage{
								strmsg('+', "5"),
								strmsg('+', "6"),
							}), nil),
						}}
					}
					return nil
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		resps := client.DoMulti(
			context.Background(),
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("2{t}").Build(),
			client.B().Get().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("5{t}").Build(),
			client.B().Get().Key("6{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("7{t}").Build(),
		)
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[4].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"2", "3"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[5].ToString(); err != nil || v != "4" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[6].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[7].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[8].ToString(); err != nil || v != "QUEUED" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[9].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"5", "6"}) {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[10].ToString(); err != nil || v != "7" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved DoMulti transactions edge cases 1", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					switch atomic.AddInt64(&count, 1) {
					case 1:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('-', "ERR Command not allowed inside a transaction"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
						}}
					case 2:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "4"), nil),
						}}
					}
					return nil
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		resps := client.DoMulti(
			context.Background(),
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Multi().Build(), // nested multi
			client.B().Get().Key("2{t}").Build(),
			client.B().Get().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
		)
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if err := resps[2].Error(); err == nil || !strings.Contains(err.Error(), "Command not allowed inside a transaction") {
			t.Fatalf("unexpected err %v", err)
		}
		if err := resps[3].Error(); err == nil || !strings.Contains(err.Error(), "MOVED 0 :1") {
			t.Fatalf("unexpected err %v", err)
		}
		if err := resps[4].Error(); err == nil || !strings.Contains(err.Error(), "MOVED 0 :1") {
			t.Fatalf("unexpected err %v", err)
		}
		if err := resps[5].Error(); err == nil || !strings.Contains(err.Error(), "EXECABORT") {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := resps[6].ToString(); err != nil || v != "4" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved DoMulti transactions edge cases 2", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					switch atomic.AddInt64(&count, 1) {
					case 1:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "ERR Command not allowed inside a transaction"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "EXECABORT"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
						}}
					case 2:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "4"), nil),
						}}
					}
					return nil
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		resps := client.DoMulti(
			context.Background(),
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("2{t}").Build(),
			client.B().Multi().Build(), // nested multi
			client.B().Get().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
		)
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if err := resps[2].Error(); err == nil || !strings.Contains(err.Error(), "MOVED 0 :1") {
			t.Fatalf("unexpected err %v", err)
		}
		if err := resps[3].Error(); err == nil || !strings.Contains(err.Error(), "Command not allowed inside a transaction") {
			t.Fatalf("unexpected err %v", err)
		}
		if err := resps[4].Error(); err == nil || !strings.Contains(err.Error(), "MOVED 0 :1") {
			t.Fatalf("unexpected err %v", err)
		}
		if err := resps[5].Error(); err == nil || !strings.Contains(err.Error(), "EXECABORT") {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := resps[6].ToString(); err != nil || v != "4" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved DoMulti transactions edge cases 3", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					switch atomic.AddInt64(&count, 1) {
					case 1:
						return &redisresults{s: []RedisResult{
							NewResult(strmsg('+', "1"), nil),
							NewResult(strmsg('+', "OK"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
							NewResult(strmsg('-', "ERR Command not allowed inside a transaction"), nil),
							NewResult(strmsg('-', "MOVED 0 :1"), nil),
						}}
					}
					return nil
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		resps := client.DoMulti(
			context.Background(),
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Get().Key("2{t}").Build(),
			client.B().Multi().Build(), // nested multi
			client.B().Get().Key("3{t}").Build(),
		)
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if err := resps[2].Error(); err == nil || !strings.Contains(err.Error(), "MOVED 0 :1") {
			t.Fatalf("unexpected err %v", err)
		}
		if err := resps[3].Error(); err == nil || !strings.Contains(err.Error(), "Command not allowed inside a transaction") {
			t.Fatalf("unexpected err %v", err)
		}
		if err := resps[4].Error(); err == nil || !strings.Contains(err.Error(), "MOVED 0 :1") {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("slot moved DoMulti (multi)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					ret := make([]RedisResult, len(multi))
					if atomic.AddInt64(&count, 1) <= 3 {
						for i := range ret {
							ret[i] = NewResult(strmsg('-', "MOVED 0 :1"), nil)
						}
						return &redisresults{s: ret}
					}
					for i := range ret {
						ret[i] = NewResult(strmsg('+', multi[i].Commands()[1]), nil)
					}
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for i, resp := range client.DoMulti(context.Background(), client.B().Set().Key("a").Value("a").Build(), client.B().Get().Key("b").Build()) {
			if v, err := resp.ToString(); err != nil {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 0 && v != "a" {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 1 && v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}
	})

	t.Run("slot moved DoMulti (multi) TRYAGAIN", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					ret := make([]RedisResult, len(multi))
					if atomic.AddInt64(&count, 1) <= 2 {
						for i := range ret {
							ret[i] = NewResult(strmsg('-', "TRYAGAIN"), nil)
						}
						return &redisresults{s: ret}
					}
					for i := range ret {
						ret[i] = NewResult(strmsg('+', multi[i].Commands()[1]), nil)
					}
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for i, resp := range client.DoMulti(context.Background(), client.B().Set().Key("a").Value("a").Build(), client.B().Get().Key("b").Build()) {
			if v, err := resp.ToString(); err != nil && i != 0 && !strings.Contains(err.Error(), "TRYAGAIN") {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 1 && v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}
	})

	t.Run("slot moved new", func(t *testing.T) {
		var count, check int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				if dst == ":2" {
					atomic.AddInt64(&check, 1)
				}
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						return slotsMultiResp
					}
					if atomic.AddInt64(&count, 1) <= 3 {
						return NewResult(strmsg('-', "MOVED 0 :2"), nil)
					}
					return NewResult(strmsg('+', "b"), nil)
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.Do(context.Background(), client.B().Get().Key("a").Build()).ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if atomic.LoadInt64(&check) == 0 {
			t.Fatalf("unexpected check value %v", check)
		}
	})

	t.Run("slot moved new (multi 1)", func(t *testing.T) {
		var count, check int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				if dst == ":2" {
					atomic.AddInt64(&check, 1)
				}
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					ret := make([]RedisResult, len(multi))
					if atomic.AddInt64(&count, 1) <= 3 {
						for i := range ret {
							ret[i] = NewResult(strmsg('-', "MOVED 0 :2"), nil)
						}
						return &redisresults{s: ret}
					}
					for i := range ret {
						ret[i] = NewResult(strmsg('+', multi[i].Commands()[1]), nil)
					}
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoMulti(context.Background(), client.B().Get().Key("a").Build())[0].ToString(); err != nil || v != "a" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
		if atomic.LoadInt64(&check) == 0 {
			t.Fatalf("unexpected check value %v", check)
		}
	})

	t.Run("slot moved new (multi 2)", func(t *testing.T) {
		var count, check int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				if dst == ":2" {
					atomic.AddInt64(&check, 1)
				}
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					ret := make([]RedisResult, len(multi))
					if atomic.AddInt64(&count, 1) <= 3 {
						for i := range ret {
							ret[i] = NewResult(strmsg('-', "MOVED 0 :2"), nil)
						}
						return &redisresults{s: ret}
					}
					for i := range ret {
						ret[i] = NewResult(strmsg('+', multi[i].Commands()[1]), nil)
					}
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for i, resp := range client.DoMulti(context.Background(), client.B().Set().Key("a").Value("a").Build(), client.B().Get().Key("b").Build()) {
			if v, err := resp.ToString(); err != nil {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 0 && v != "a" {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 1 && v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}
		if atomic.LoadInt64(&check) == 0 {
			t.Fatalf("unexpected check value %v", check)
		}
	})

	t.Run("slot moved new (multi 2) TRYAGAIN", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					ret := make([]RedisResult, len(multi))
					if atomic.AddInt64(&count, 1) <= 2 {
						for i := range ret {
							ret[i] = NewResult(strmsg('-', "TRYAGAIN"), nil)
						}
						return &redisresults{s: ret}
					}
					for i := range ret {
						ret[i] = NewResult(strmsg('+', multi[i].Commands()[1]), nil)
					}
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for i, resp := range client.DoMulti(context.Background(), client.B().Set().Key("a").Value("a").Build(), client.B().Get().Key("b").Build()) {
			if v, err := resp.ToString(); err != nil && i != 0 && !strings.Contains(err.Error(), "TRYAGAIN") {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 1 && v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}
	})

	t.Run("slot moved (cache)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
						if atomic.AddInt64(&count, 1) <= 3 {
							return NewResult(strmsg('-', "MOVED 0 :1"), nil)
						}
						return NewResult(strmsg('+', "b"), nil)
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoCache(context.Background(), client.B().Get().Key("a").Cache(), 100).ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved (cache) redirect once", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
						if strings.Contains(dst, ":0") {
							atomic.AddInt64(&count, 1)
							return NewResult(strmsg('-', "MOVED 0 :2"), nil)
						}

						return NewResult(strmsg('+', "b"), nil)
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		for range 10 {
			if v, err := client.DoCache(context.Background(), client.B().Get().Key("a").Cache(), 100).ToString(); err != nil || v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}

		if atomic.LoadInt64(&count) != 1 {
			t.Fatalf("unexpected count %v", count)
		}
	})

	t.Run("slot moved (cache multi 1)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
					ret := make([]RedisResult, len(multi))
					if atomic.AddInt64(&count, 1) <= 3 {
						for i := range ret {
							ret[i] = NewResult(strmsg('-', "MOVED 0 :1"), nil)
						}
						return &redisresults{s: ret}
					}
					for i := range ret {
						ret[i] = NewResult(strmsg('+', multi[i].Cmd.Commands()[1]), nil)
					}
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100))[0].ToString(); err != nil || v != "a" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot moved (cache multi 1) redirect once", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
						ret := make([]RedisResult, len(multi))

						if strings.Contains(dst, ":0") {
							atomic.AddInt64(&count, 1)
							for i := range ret {
								ret[i] = NewResult(strmsg('-', "MOVED 0 :2"), nil)
							}
							return &redisresults{s: ret}
						}

						for i := range ret {
							ret[i] = NewResult(strmsg('+', multi[i].Cmd.Commands()[1]), nil)
						}
						return &redisresults{s: ret}
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		for range 10 {
			if v, err := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100))[0].ToString(); err != nil || v != "a" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}

		if atomic.LoadInt64(&count) != 1 {
			t.Fatalf("unexpected count %v", count)
		}
	})

	t.Run("slot moved (cache multi 2)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
					ret := make([]RedisResult, len(multi))
					if atomic.AddInt64(&count, 1) <= 3 {
						for i := range ret {
							ret[i] = NewResult(strmsg('-', "MOVED 0 :1"), nil)
						}
						return &redisresults{s: ret}
					}
					for i := range ret {
						ret[i] = NewResult(strmsg('+', multi[i].Cmd.Commands()[1]), nil)
					}
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for i, resp := range client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100), CT(client.B().Get().Key("b").Cache(), 100)) {
			if v, err := resp.ToString(); err != nil {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 0 && v != "a" {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 1 && v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}
	})

	t.Run("slot asking", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
							return slotsMultiResp
						}
						return NewResult(strmsg('-', "ASK 0 :1"), nil)
					},
					DoMultiFn: func(multi ...Completed) *redisresults {
						if atomic.AddInt64(&count, 1) <= 3 {
							return &redisresults{s: []RedisResult{{}, NewResult(strmsg('-', "ASK 0 :1"), nil)}}
						}
						return &redisresults{s: []RedisResult{{}, NewResult(strmsg('+', "b"), nil)}}
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.Do(context.Background(), client.B().Get().Key("a").Build()).ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot asking DoMulti (single)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoMultiFn: func(multi ...Completed) *redisresults {
						ret := make([]RedisResult, len(multi))
						if atomic.AddInt64(&count, 1) <= 3 {
							for i := range ret {
								ret[i] = NewResult(strmsg('-', "ASK 0 :1"), nil)
							}
							return &redisresults{s: ret}
						}
						for i := 0; i < len(multi); i += 2 {
							ret[i] = NewResult(strmsg('+', "OK"), nil)
							ret[i+1] = NewResult(strmsg('+', multi[i+1].Commands()[1]), nil)
						}
						return &redisresults{s: ret}
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoMulti(context.Background(), client.B().Get().Key("a").Build())[0].ToString(); err != nil || v != "a" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot asking DoMulti (multi)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoMultiFn: func(multi ...Completed) *redisresults {
						ret := make([]RedisResult, len(multi))
						if atomic.AddInt64(&count, 1) <= 3 {
							for i := range ret {
								ret[i] = NewResult(strmsg('-', "ASK 0 :1"), nil)
							}
							return &redisresults{s: ret}
						}
						for i := 0; i < len(multi); i += 2 {
							ret[i] = NewResult(strmsg('+', "OK"), nil)
							ret[i+1] = NewResult(strmsg('+', multi[i+1].Commands()[1]), nil)
						}
						return &redisresults{s: ret}
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for i, resp := range client.DoMulti(context.Background(), client.B().Get().Key("a").Build(), client.B().Get().Key("b").Build()) {
			if v, err := resp.ToString(); err != nil {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 0 && v != "a" {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 1 && v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}
	})

	t.Run("slot asking (cache)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
						return NewResult(strmsg('-', "ASK 0 :1"), nil)
					},
					DoMultiFn: func(multi ...Completed) *redisresults {
						if atomic.AddInt64(&count, 1) <= 3 {
							return &redisresults{s: []RedisResult{{}, {}, {}, {}, {}, NewResult(strmsg('-', "ASK 0 :1"), nil)}}
						}
						return &redisresults{s: []RedisResult{{}, {}, {}, {}, {}, NewResult(slicemsg('*', []RedisMessage{{}, strmsg('+', "b")}), nil)}}
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoCache(context.Background(), client.B().Get().Key("a").Cache(), 100).ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot asking (cache multi 1)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
						return &redisresults{s: []RedisResult{NewResult(strmsg('-', "ASK 0 :1"), nil)}}
					},
					DoMultiFn: func(multi ...Completed) *redisresults {
						if atomic.AddInt64(&count, 1) <= 3 {
							return &redisresults{s: []RedisResult{{}, {}, {}, {}, {}, NewResult(strmsg('-', "ASK 0 :1"), nil)}}
						}
						return &redisresults{s: []RedisResult{{}, {}, {}, {}, {}, NewResult(slicemsg('*', []RedisMessage{{}, strmsg('+', "b")}), nil)}}
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100))[0].ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot asking (cache multi 2)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
						return &redisresults{s: []RedisResult{NewResult(strmsg('-', "ASK 0 :1"), nil)}}
					},
					DoMultiFn: func(multi ...Completed) *redisresults {
						if atomic.AddInt64(&count, 1) <= 3 {
							return &redisresults{s: []RedisResult{
								{}, {}, {}, {}, {}, NewResult(strmsg('-', "ASK 0 :1"), nil),
								{}, {}, {}, {}, {}, NewResult(strmsg('-', "ASK 0 :1"), nil),
							}}
						}
						return &redisresults{s: []RedisResult{
							{}, {}, {}, {}, {}, NewResult(slicemsg('*', []RedisMessage{{}, {}, strmsg('+', multi[4].Commands()[1])}), nil),
							{}, {}, {}, {}, {}, NewResult(slicemsg('*', []RedisMessage{{}, {}, strmsg('+', multi[10].Commands()[1])}), nil),
						}}
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for i, resp := range client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100), CT(client.B().Get().Key("b").Cache(), 100)) {
			if v, err := resp.ToString(); err != nil {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 0 && v != "a" {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 1 && v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}
	})

	t.Run("slot try again", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						return slotsMultiResp
					}
					if atomic.AddInt64(&count, 1) <= 3 {
						return NewResult(strmsg('-', "TRYAGAIN"), nil)
					}
					return NewResult(strmsg('+', "b"), nil)
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.Do(context.Background(), client.B().Get().Key("a").Build()).ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot try again DoMulti 1", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					if atomic.AddInt64(&count, 1) <= 3 {
						return &redisresults{s: []RedisResult{NewResult(strmsg('-', "TRYAGAIN"), nil)}}
					}
					ret := make([]RedisResult, len(multi))
					ret[0] = NewResult(strmsg('+', "b"), nil)
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoMulti(context.Background(), client.B().Get().Key("a").Build())[0].ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot try again DoMulti 2", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiFn: func(multi ...Completed) *redisresults {
					if atomic.AddInt64(&count, 1) <= 3 {
						return &redisresults{s: []RedisResult{NewResult(strmsg('-', "TRYAGAIN"), nil)}}
					}
					ret := make([]RedisResult, len(multi))
					ret[0] = NewResult(strmsg('+', multi[0].Commands()[1]), nil)
					return &redisresults{s: ret}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for i, resp := range client.DoMulti(context.Background(), client.B().Get().Key("a").Build(), client.B().Get().Key("b").Build()) {
			if v, err := resp.ToString(); err != nil {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 0 && v != "a" {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 1 && v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}
	})

	t.Run("slot try again (cache)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						return slotsMultiResp
					},
					DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
						if atomic.AddInt64(&count, 1) <= 3 {
							return NewResult(strmsg('-', "TRYAGAIN"), nil)
						}
						return NewResult(strmsg('+', "b"), nil)
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoCache(context.Background(), client.B().Get().Key("a").Cache(), 100).ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot try again (cache multi 1)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					return slotsMultiResp
				}, DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
					if atomic.AddInt64(&count, 1) <= 3 {
						return &redisresults{s: []RedisResult{NewResult(strmsg('-', "TRYAGAIN"), nil)}}
					}
					return &redisresults{s: []RedisResult{NewResult(strmsg('+', "b"), nil)}}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if v, err := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100))[0].ToString(); err != nil || v != "b" {
			t.Fatalf("unexpected resp %v %v", v, err)
		}
	})

	t.Run("slot try again (cache multi 2)", func(t *testing.T) {
		var count int64
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						return slotsMultiResp
					}
					return shardsMultiResp
				}, DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
					if atomic.AddInt64(&count, 1) <= 3 {
						return &redisresults{s: []RedisResult{NewResult(strmsg('-', "TRYAGAIN"), nil)}}
					}
					return &redisresults{s: []RedisResult{NewResult(strmsg('+', multi[0].Cmd.Commands()[1]), nil)}}
				}}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		for i, resp := range client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100), CT(client.B().Get().Key("b").Cache(), 100)) {
			if v, err := resp.ToString(); err != nil {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 0 && v != "a" {
				t.Fatalf("unexpected resp %v %v", v, err)
			} else if i == 1 && v != "b" {
				t.Fatalf("unexpected resp %v %v", v, err)
			}
		}
	})
}

func TestClusterClientRetry(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	SetupClientRetry(t, func(m *mockConn) Client {
		m.DoOverride = map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult { return slotsMultiResp },
		}
		c, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		return c
	})
}

func TestClusterClientReplicaOnly_PickReplica(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	m := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			return RedisResult{}
		},
	}

	client, err := newClusterClient(
		&ClientOption{InitAddress: []string{"127.0.0.1:0"}, ReplicaOnly: true},
		func(dst string, opt *ClientOption) conn {
			copiedM := *m
			return &copiedM
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	t.Run("replicas should be picked", func(t *testing.T) {
		if client.wslots[0] != client.conns["127.0.1.1:1"].conn {
			t.Fatalf("unexpected replica node assigned to slot 0")
		}
		if client.wslots[8192] != client.conns["127.0.1.1:1"].conn {
			t.Fatalf("unexpected replica node assigned to slot 8192")
		}
		if client.wslots[8193] != client.conns["127.0.3.1:1"].conn {
			t.Fatalf("unexpected replica node assigned to slot 8193")
		}
		if client.wslots[16383] != client.conns["127.0.3.1:1"].conn {
			t.Fatalf("unexpected replica node assigned to slot 16383")
		}
	})
}

func TestClusterClientReplicaOnly_PickMasterIfNoReplica(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("replicas should be picked", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
		}

		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{"127.0.0.1:0"}, ReplicaOnly: true},
			func(dst string, opt *ClientOption) conn {
				copiedM := *m
				return &copiedM
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		if client.wslots[0] != client.conns["127.0.1.1:1"].conn {
			t.Fatalf("unexpected replica node assigned to slot 0")
		}
		if client.wslots[8192] != client.conns["127.0.1.1:1"].conn {
			t.Fatalf("unexpected replica node assigned to slot 8192")
		}
		if client.wslots[8193] != client.conns["127.0.3.1:1"].conn {
			t.Fatalf("unexpected replica node assigned to slot 8193")
		}
		if client.wslots[16383] != client.conns["127.0.3.1:1"].conn {
			t.Fatalf("unexpected replica node assigned to slot 16383")
		}
	})

	t.Run("distributed to replicas", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiRespWithMultiReplicas
				}
				return RedisResult{}
			},
		}

		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{"127.0.0.1:0"}, ReplicaOnly: true},
			func(dst string, opt *ClientOption) conn {
				copiedM := *m
				return &copiedM
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		for slot := range 8193 {
			if client.wslots[slot] == client.conns["127.0.0.2:1"].conn {
				continue
			}
			if client.wslots[slot] == client.conns["127.0.0.3:2"].conn {
				continue
			}
			if client.wslots[slot] == client.conns["127.0.0.4:3"].conn {
				continue
			}

			t.Fatalf("unexpected replica node assigned to slot %d", slot)
		}

		for slot := 8193; slot < 16384; slot++ {
			if client.wslots[slot] == client.conns["127.0.1.2:1"].conn {
				continue
			}
			if client.wslots[slot] == client.conns["127.0.1.3:2"].conn {
				continue
			}
			if client.wslots[slot] == client.conns["127.0.1.4:3"].conn {
				continue
			}

			t.Fatalf("unexpected replica node assigned to slot %d", slot)
		}
	})
}

func TestClusterSlotsParsing(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("existing fixtures", func(t *testing.T) {
		for _, test := range []struct {
			name     string
			resp     RedisMessage
			expected map[string]group
		}{
			{
				name: "single shard",
				resp: slotsResp.val,
				expected: map[string]group{
					"127.0.0.1:0": {
						nodes: nodes{{Addr: "127.0.0.1:0"}, {Addr: "127.0.1.1:1"}},
						slots: [][2]int64{{0, 16383}},
					},
				},
			},
			{
				name: "multi shard",
				resp: slotsMultiResp.val,
				expected: map[string]group{
					"127.0.0.1:0": {
						nodes: nodes{{Addr: "127.0.0.1:0"}, {Addr: "127.0.1.1:1"}},
						slots: [][2]int64{{0, 8192}},
					},
					"127.0.2.1:0": {
						nodes: nodes{{Addr: "127.0.2.1:0"}, {Addr: "127.0.3.1:1"}},
						slots: [][2]int64{{8193, 16383}},
					},
				},
			},
			{
				name: "without replicas",
				resp: slotsMultiRespWithoutReplicas.val,
				expected: map[string]group{
					"127.0.0.1:0": {
						nodes: nodes{{Addr: "127.0.0.1:0"}},
						slots: [][2]int64{{0, 8192}},
					},
					"127.0.1.1:0": {
						nodes: nodes{{Addr: "127.0.1.1:0"}},
						slots: [][2]int64{{8193, 16383}},
					},
				},
			},
		} {
			t.Run(test.name, func(t *testing.T) {
				result := parseSlots(test.resp, "127.0.0.1:5")
				if !reflect.DeepEqual(result, test.expected) {
					t.Fatalf("unexpected result %#v", result)
				}
			})
		}
	})

	t.Run("skips malformed entries", func(t *testing.T) {
		resp := slicemsg('*', []RedisMessage{
			slicemsg('*', []RedisMessage{}),
			slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 0},
				{typ: ':', intlen: 1},
				slicemsg('*', []RedisMessage{
					strmsg('+', "127.0.9.1"),
				}),
			}),
			slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 2},
				{typ: ':', intlen: 3},
				slicemsg('*', []RedisMessage{
					strmsg('+', "127.0.0.1"),
					{typ: ':', intlen: 0},
					strmsg('+', ""),
				}),
				slicemsg('*', []RedisMessage{
					strmsg('+', "127.0.1.1"),
				}),
				slicemsg('*', []RedisMessage{
					strmsg('+', "127.0.1.2"),
					{typ: ':', intlen: 2},
					strmsg('+', ""),
				}),
			}),
		})
		expected := map[string]group{
			"127.0.0.1:0": {
				nodes: nodes{{Addr: "127.0.0.1:0"}, {Addr: "127.0.1.2:2"}},
				slots: [][2]int64{{2, 3}},
			},
		}

		result := parseSlots(resp, "127.0.0.1:5")
		if !reflect.DeepEqual(result, expected) {
			t.Fatalf("unexpected result %#v", result)
		}
	})

	t.Run("malformed reply returns no groups", func(t *testing.T) {
		resp := slicemsg('*', []RedisMessage{
			slicemsg('*', []RedisMessage{}),
			slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 0},
			}),
			slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 0},
				{typ: ':', intlen: 1},
				slicemsg('*', []RedisMessage{}),
			}),
		})

		result := parseSlots(resp, "127.0.0.1:5")
		if len(result) != 0 {
			t.Fatalf("unexpected result %#v", result)
		}
	})
}

func TestClusterShardsParsing(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("master selection", func(t *testing.T) {
		result, _ := parseShards(shardsRespTls.val, "127.0.0.1:5", true)
		if len(result) != 1 {
			t.Fatalf("unexpected result %v", result)
		}
		if _, ok := result["127.0.1.1:1"]; !ok {
			t.Fatal("unexpected master node")
		}
	})

	t.Run("port selection", func(t *testing.T) {
		result, _ := parseShards(shardsRespTls.val, "127.0.0.1:5", true)
		if len(result) != 1 {
			t.Fatalf("unexpected result %v", result)
		}
		for _, val := range result {
			_nodes := val.nodes
			sort.Slice(_nodes, func(i, j int) bool {
				return _nodes[i].Addr < _nodes[j].Addr
			})
			if len(_nodes) != 3 ||
				_nodes[0].Addr != "127.0.1.1:1" ||
				_nodes[1].Addr != "127.0.2.1:2" ||
				_nodes[2].Addr != "127.0.3.1:3" {
				t.Fatalf("unexpected nodes %v", _nodes)
			}
		}

		result, _ = parseShards(shardsRespTls.val, "127.0.0.1:5", false)
		if len(result) != 1 {
			t.Fatalf("unexpected result %v", result)
		}
		for _, val := range result {
			_nodes := val.nodes
			sort.Slice(_nodes, func(i, j int) bool {
				return _nodes[i].Addr < _nodes[j].Addr
			})
			if len(_nodes) != 3 ||
				_nodes[0].Addr != "127.0.1.1:0" ||
				_nodes[1].Addr != "127.0.2.1:0" ||
				_nodes[2].Addr != "127.0.3.1:3" {
				t.Fatalf("unexpected nodes %v", _nodes)
			}
		}
	})

	t.Run("master position", func(t *testing.T) {
		result, _ := parseShards(shardsRespTls.val, "127.0.0.1:5", true)
		if len(result) != 1 {
			t.Fatalf("unexpected result %v", result)
		}
		for master, group := range result {
			if len(group.nodes) == 0 || group.nodes[0].Addr != master {
				t.Fatalf("unexpected first node %v", group)
			}
		}
	})
}

// https://github.com/redis/rueidis/issues/543
func TestConnectToNonAvailableCluster(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				_, err := NewClient(ClientOption{
					InitAddress: []string{"127.0.0.1:3000", "127.0.0.1:3001", "127.0.0.1:3002"},
				})
				if err == nil {
					t.Errorf("expected connect error")
				}
			}
		}()
	}
	wg.Wait()
}

func TestGetClusterSlotsPreferShards(t *testing.T) {
	for _, tc := range []struct {
		version      int
		preferShards bool
		wantCmd      string
		wantShards   bool
	}{
		{version: 8, preferShards: false, wantCmd: "CLUSTER SHARDS", wantShards: true}, // >= 8 always shards
		{version: 7, preferShards: false, wantCmd: "CLUSTER SLOTS", wantShards: false}, // default keeps 7.x on slots
		{version: 7, preferShards: true, wantCmd: "CLUSTER SHARDS", wantShards: true},  // opt-in enables shards on 7
		{version: 6, preferShards: true, wantCmd: "CLUSTER SLOTS", wantShards: false},  // floor: no shards below 7
		{version: 5, preferShards: true, wantCmd: "CLUSTER SLOTS", wantShards: false},  // RESP2 fallback stays slots
	} {
		t.Run(fmt.Sprintf("v%d_prefer%v", tc.version, tc.preferShards), func(t *testing.T) {
			var got string
			c := &mockConn{
				VersionFn: func() int { return tc.version },
				AddrFn:    func() string { return "127.0.0.1:0" },
				DoFn: func(cmd Completed) RedisResult {
					got = strings.Join(cmd.Commands(), " ")
					return NewResult(slicemsg('*', []RedisMessage{}), nil)
				},
			}
			res := getClusterSlots(c, 0, tc.preferShards)
			if got != tc.wantCmd {
				t.Fatalf("version %d preferShards %v: sent %q, want %q", tc.version, tc.preferShards, got, tc.wantCmd)
			}
			if res.useShards != tc.wantShards {
				t.Fatalf("version %d preferShards %v: useShards %v, want %v", tc.version, tc.preferShards, res.useShards, tc.wantShards)
			}
		})
	}
}

func TestClusterTopologyRefreshment(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	t.Run("no refreshment", func(t *testing.T) {
		var callCount int64
		cc, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				ClusterOption: ClusterOption{
					ShardsRefreshInterval: 0,
				},
			},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						// initial call
						if atomic.CompareAndSwapInt64(&callCount, 0, 1) {
							return singleSlotResp
						}

						t.Fatalf("unexpected call")
						return singleSlotResp
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		defer cc.Close()

		time.Sleep(3 * time.Second) // verify that no refreshment is called

		if atomic.LoadInt64(&callCount) != 1 {
			t.Fatalf("unexpected call count %d", callCount)
		}
	})

	t.Run("nothing changed", func(t *testing.T) {
		var callCount int64
		refreshWaitCh := make(chan struct{})
		cli, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				ClusterOption: ClusterOption{
					ShardsRefreshInterval: time.Second,
				},
			},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						if atomic.AddInt64(&callCount, 1) >= 3 {
							defer func() { recover() }()
							defer close(refreshWaitCh)
							return singleSlotResp
						}
						return singleSlotResp
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		select {
		case <-refreshWaitCh:
			cli.Close()

			cli.mu.Lock()
			conns := cli.conns
			cli.mu.Unlock()
			if len(conns) != 1 {
				t.Fatalf("unexpected conns %v", conns)
			}
			if _, ok := conns["127.0.0.1:0"]; !ok {
				t.Fatalf("unexpected conns %v", conns)
			}
		}
	})

	t.Run("replicas are changed", func(t *testing.T) {
		var callCount int64
		refreshWaitCh := make(chan struct{})
		cli, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				ClusterOption: ClusterOption{
					ShardsRefreshInterval: time.Second,
				},
			},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						if c := atomic.AddInt64(&callCount, 1); c >= 6 {
							defer func() { recover() }()
							defer close(refreshWaitCh)
							return slotsResp
						} else if c >= 3 {
							return slotsResp
						}
						return singleSlotResp
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		select {
		case <-refreshWaitCh:
			cli.Close()

			cli.mu.Lock()
			conns := cli.conns
			cli.mu.Unlock()
			if len(conns) != 2 {
				t.Fatalf("unexpected conns %v", conns)
			}
			if _, ok := conns["127.0.0.1:0"]; !ok {
				t.Fatalf("unexpected conns %v", conns)
			}
			if _, ok := conns["127.0.1.1:1"]; !ok {
				t.Fatalf("unexpected conns %v", conns)
			}
		}
	})

	t.Run("shards are changed", func(t *testing.T) {
		var callCount int64
		refreshWaitCh := make(chan struct{})
		cli, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{"127.0.0.1:0"},
				ClusterOption: ClusterOption{
					ShardsRefreshInterval: time.Second,
				},
			},
			func(dst string, opt *ClientOption) conn {
				return &mockConn{
					DoFn: func(cmd Completed) RedisResult {
						if c := atomic.AddInt64(&callCount, 1); c >= 6 {
							defer func() { recover() }()
							defer close(refreshWaitCh)
							return slotsMultiRespWithoutReplicas
						} else if c >= 3 {
							return slotsMultiRespWithoutReplicas
						}
						return singleSlotResp
					},
				}
			},
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		select {
		case <-refreshWaitCh:
			cli.Close()

			cli.mu.Lock()
			conns := cli.conns
			cli.mu.Unlock()
			if len(conns) != 2 {
				t.Fatalf("unexpected conns %v", conns)
			}
			if _, ok := conns["127.0.0.1:0"]; !ok {
				t.Fatalf("unexpected conns %v", conns)
			}
			if _, ok := conns["127.0.1.1:0"]; !ok {
				t.Fatalf("unexpected conns %v", conns)
			}
		}
	})
}

func TestClusterClientLoadingRetry(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	setup := func() (*clusterClient, *mockConn) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
		}
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		return client, m
	}

	t.Run("Do Retry on Loading", func(t *testing.T) {
		client, m := setup()
		attempts := 0
		m.DoFn = func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			attempts++
			if attempts == 1 {
				return NewResult(strmsg('-', "LOADING Redis is loading the dataset in memory"), nil)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}

		if v, err := client.Do(context.Background(), client.B().Get().Key("test").Build()).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if attempts != 2 {
			t.Fatalf("expected 2 attempts, got %v", attempts)
		}
	})

	t.Run("Do not retry on non-loading errors", func(t *testing.T) {
		client, m := setup()
		attempts := 0
		m.DoFn = func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			attempts++
			if attempts == 1 {
				return NewResult(strmsg('-', "ERR some other error"), nil)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}

		if err := client.Do(context.Background(), client.B().Get().Key("test").Build()).Error(); err == nil {
			t.Fatal("expected error but got nil")
		}
		if attempts != 1 {
			t.Fatalf("unexpected attempts %v, expected no retry", attempts)
		}
	})

	t.Run("DoMulti Retry on Loading", func(t *testing.T) {
		client, m := setup()
		attempts := 0
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			attempts++
			if attempts == 1 {
				return &redisresults{s: []RedisResult{NewResult(strmsg('-', "LOADING Redis is loading the dataset in memory"), nil)}}
			}
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil)}}
		}

		cmd := client.B().Get().Key("test").Build()
		resps := client.DoMulti(context.Background(), cmd)
		if len(resps) != 1 {
			t.Fatalf("unexpected response length %v", len(resps))
		}
		if v, err := resps[0].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoCache Retry on Loading", func(t *testing.T) {
		client, m := setup()
		attempts := 0
		m.DoCacheFn = func(cmd Cacheable, ttl time.Duration) RedisResult {
			attempts++
			if attempts == 1 {
				return NewResult(strmsg('-', "LOADING Redis is loading the dataset in memory"), nil)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}

		cmd := client.B().Get().Key("test").Cache()
		if v, err := client.DoCache(context.Background(), cmd, time.Minute).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Retry on Loading", func(t *testing.T) {
		client, m := setup()
		attempts := 0
		m.DoMultiCacheFn = func(multi ...CacheableTTL) *redisresults {
			attempts++
			if attempts == 1 {
				return &redisresults{s: []RedisResult{NewResult(strmsg('-', "LOADING Redis is loading the dataset in memory"), nil)}}
			}
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil)}}
		}

		cmd := client.B().Get().Key("test").Cache()
		resps := client.DoMultiCache(context.Background(), CT(cmd, time.Minute))
		if len(resps) != 1 {
			t.Fatalf("unexpected response length %v", len(resps))
		}
		if v, err := resps[0].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Dedicated Do Retry on Loading", func(t *testing.T) {
		client, m := setup()
		attempts := 0
		m.DoFn = func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			attempts++
			if attempts == 1 {
				return NewResult(strmsg('-', "LOADING Redis is loading the dataset in memory"), nil)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}
		m.AcquireFn = func() wire { return &mockWire{DoFn: m.DoFn} }

		err := client.Dedicated(func(c DedicatedClient) error {
			if v, err := c.Do(context.Background(), c.B().Get().Key("test").Build()).ToString(); err != nil || v != "OK" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated DoMulti Retry on Loading", func(t *testing.T) {
		client, m := setup()
		attempts := 0
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			attempts++
			if attempts == 1 {
				return &redisresults{s: []RedisResult{NewResult(strmsg('-', "LOADING Redis is loading the dataset in memory"), nil)}}
			}
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil)}}
		}
		m.AcquireFn = func() wire { return &mockWire{DoMultiFn: m.DoMultiFn} }

		err := client.Dedicated(func(c DedicatedClient) error {
			resps := c.DoMulti(context.Background(), c.B().Get().Key("test").Build())
			if len(resps) != 1 {
				t.Fatalf("unexpected response length %v", len(resps))
			}
			if v, err := resps[0].ToString(); err != nil || v != "OK" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
	})
}

func TestClusterClientMovedRetry(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	setup := func() (*clusterClient, *mockConn) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
		}
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		return client, m
	}

	t.Run("DoMulti Retry on MOVED", func(t *testing.T) {
		client, m := setup()

		attempts := 0
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			attempts++
			if attempts == 1 {
				return &redisresults{s: []RedisResult{NewResult(strmsg('-', "MOVED 0 127.0.0.1"), nil)}}
			}
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil)}}
		}

		cmd := client.B().Set().Key("test").Value(`test`).Build()
		resps := client.DoMulti(context.Background(), cmd)
		if len(resps) != 1 {
			t.Fatalf("unexpected response length %v", len(resps))
		}
		if v, err := resps[0].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Retry on MOVED for EXEC", func(t *testing.T) {
		client, m := setup()

		attempts := 0
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			attempts++

			results := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				cmdName := cmd.Commands()[0]
				if cmdName == "MULTI" {
					results[i] = NewResult(strmsg('+', "OK"), nil)
				} else if cmdName == "EXEC" {
					if attempts == 1 {
						// return MOVED error only for EXEC on first attempt
						// making sure we do not panic on wslots connection reassignment because EXEC's "slot" is 16384 (InitSlot)
						results[i] = NewResult(strmsg('-', "MOVED 1 127.0.0.1"), nil)
					} else {
						// return a successful transaction result for the retry
						results[i] = NewResult(slicemsg('*', []RedisMessage{strmsg('+', "some_value")}), nil)
					}
				} else {
					results[i] = NewResult(strmsg('+', "QUEUED"), nil)
				}
			}
			return &redisresults{s: results}
		}

		cmds := []Completed{
			client.B().Multi().Build(),
			client.B().Get().Key("some_key").Build(),
			client.B().Exec().Build(),
		}
		resps := client.DoMulti(context.Background(), cmds...)

		if attempts != 2 {
			t.Fatalf("expected 2 attempts, got %d", attempts)
		}

		if len(resps) != 3 {
			t.Fatalf("unexpected response length %v", len(resps))
		}

		if vs, err := resps[2].AsStrSlice(); err != nil || vs[0] != "some_value" {
			t.Fatalf("unexpected response %v %v", vs, err)
		}
	})

	t.Run("DoMulti Retry on ASK", func(t *testing.T) {
		client, m := setup()

		attempts := 0
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			attempts++
			if attempts == 1 {
				return &redisresults{s: []RedisResult{NewResult(strmsg('-', "ASK 0 127.0.0.1"), nil)}}
			}
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil), NewResult(strmsg('+', "OK"), nil)}}
		}

		cmd := client.B().Set().Key("test").Value(`test`).Build()
		resps := client.DoMulti(context.Background(), cmd)
		if len(resps) != 1 {
			t.Fatalf("unexpected response length %v", len(resps))
		}
		if v, err := resps[0].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})
}

func TestClusterClientRedirectWhileClosing(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	for _, redirect := range []string{"MOVED 0 :1", "ASK 0 :1"} {
		var client *clusterClient
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				client.Close()
				return NewResult(strmsg('-', redirect), nil)
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				client.Close()
				return &redisresults{s: []RedisResult{NewResult(strmsg('-', redirect), nil)}}
			},
			DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
				client.Close()
				return NewResult(strmsg('-', redirect), nil)
			},
			DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
				client.Close()
				return &redisresults{s: []RedisResult{NewResult(strmsg('-', redirect), nil)}}
			},
		}
		setup := func() {
			var err error
			client, err = newClusterClient(
				&ClientOption{InitAddress: []string{":0"}},
				func(dst string, opt *ClientOption) conn { return m },
				newRetryer(defaultRetryDelayFn),
			)
			if err != nil {
				t.Fatalf("unexpected err %v", err)
			}
		}

		t.Run("Do "+redirect, func(t *testing.T) {
			setup()
			if err := client.Do(context.Background(), client.B().Get().Key("a").Build()).Error(); err != ErrClosing {
				t.Fatalf("unexpected err %v", err)
			}
		})
		t.Run("DoMulti "+redirect, func(t *testing.T) {
			setup()
			if err := client.DoMulti(context.Background(), client.B().Get().Key("a").Build())[0].Error(); err != ErrClosing {
				t.Fatalf("unexpected err %v", err)
			}
		})
		t.Run("DoCache "+redirect, func(t *testing.T) {
			setup()
			if err := client.DoCache(context.Background(), client.B().Get().Key("a").Cache(), 100).Error(); err != ErrClosing {
				t.Fatalf("unexpected err %v", err)
			}
		})
		t.Run("DoMultiCache "+redirect, func(t *testing.T) {
			setup()
			if err := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a").Cache(), 100))[0].Error(); err != ErrClosing {
				t.Fatalf("unexpected err %v", err)
			}
		})
	}
}

func TestClusterClientMaxMovedRedirections(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	t.Run("Do exceeds max MOVED retries", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				// Always return MOVED to simulate infinite redirect loop
				return NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 3,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resp := client.Do(context.Background(), cmd)
		if vErr, ok := resp.Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resp.Error(), resp.Error())
		} else if _, moved := vErr.IsMoved(); !moved {
			t.Fatalf("expected MOVED error, got %v", vErr)
		}
	})

	t.Run("DoCache exceeds max MOVED retries", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
				// Always return MOVED to simulate infinite redirect loop
				return NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 2,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Cache()
		resp := client.DoCache(context.Background(), cmd, time.Second)
		if vErr, ok := resp.Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resp.Error(), resp.Error())
		} else if _, moved := vErr.IsMoved(); !moved {
			t.Fatalf("expected MOVED error, got %v", vErr)
		}
	})

	t.Run("DoMulti exceeds max MOVED retries", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				// Always return MOVED to simulate infinite redirect loop
				return &redisresults{s: []RedisResult{NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)}}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 5,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resps := client.DoMulti(context.Background(), cmd)
		if len(resps) != 1 {
			t.Fatalf("expected 1 response, got %d", len(resps))
		}
		if vErr, ok := resps[0].Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resps[0].Error(), resps[0].Error())
		} else if _, moved := vErr.IsMoved(); !moved {
			t.Fatalf("expected MOVED error, got %v", vErr)
		}
	})

	t.Run("DoMultiCache exceeds max MOVED retries", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
				// Always return MOVED to simulate infinite redirect loop
				return &redisresults{s: []RedisResult{NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)}}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 4,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Cache()
		resps := client.DoMultiCache(context.Background(), CT(cmd, time.Second))
		if len(resps) != 1 {
			t.Fatalf("expected 1 response, got %d", len(resps))
		}
		if vErr, ok := resps[0].Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resps[0].Error(), resps[0].Error())
		} else if _, moved := vErr.IsMoved(); !moved {
			t.Fatalf("expected MOVED error, got %v", vErr)
		}
	})

	t.Run("Do succeeds within max MOVED retries", func(t *testing.T) {
		attempts := 0
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				attempts++
				// Return MOVED twice, then success
				if attempts <= 2 {
					return NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
				}
				return NewResult(strmsg('+', "OK"), nil)
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 3,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resp := client.Do(context.Background(), cmd)
		if v, err := resp.ToString(); err != nil || v != "OK" {
			t.Fatalf("expected OK, got %v %v", v, err)
		}
		if attempts != 3 {
			t.Fatalf("expected 3 attempts, got %d", attempts)
		}
	})

	t.Run("Do with MaxMovedRedirections=0 allows unlimited retries", func(t *testing.T) {
		attempts := 0
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				attempts++
				// Return MOVED 10 times, then success
				if attempts <= 10 {
					return NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
				}
				return NewResult(strmsg('+', "OK"), nil)
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 0, // 0 means unlimited
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resp := client.Do(context.Background(), cmd)
		if v, err := resp.ToString(); err != nil || v != "OK" {
			t.Fatalf("expected OK, got %v %v", v, err)
		}
		if attempts != 11 {
			t.Fatalf("expected 11 attempts, got %d", attempts)
		}
	})

	t.Run("DoMulti with multiple commands exceeds max MOVED retries", func(t *testing.T) {
		movedCount := 0
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				// Each command returns MOVED, incrementing the counter
				movedCount++
				results := make([]RedisResult, len(multi))
				for i := range results {
					results[i] = NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
				}
				return &redisresults{s: results}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 3,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd1 := client.B().Get().Key("key1").Build()
		cmd2 := client.B().Get().Key("key2").Build()
		resps := client.DoMulti(context.Background(), cmd1, cmd2)
		if len(resps) != 2 {
			t.Fatalf("expected 2 responses, got %d", len(resps))
		}
		// Both commands should have MOVED error
		for i, resp := range resps {
			if vErr, ok := resp.Error().(*RedisError); !ok {
				t.Fatalf("response %d: expected RedisError, got %T %v", i, resp.Error(), resp.Error())
			} else if _, moved := vErr.IsMoved(); !moved {
				t.Fatalf("response %d: expected MOVED error, got %v", i, vErr)
			}
		}
	})

	t.Run("DoMulti with MaxMovedRedirections=1 fails immediately", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				// Always return MOVED
				results := make([]RedisResult, len(multi))
				for i := range results {
					results[i] = NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
				}
				return &redisresults{s: results}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 1, // Minimum non-zero value
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resps := client.DoMulti(context.Background(), cmd)
		if len(resps) != 1 {
			t.Fatalf("expected 1 response, got %d", len(resps))
		}
		if vErr, ok := resps[0].Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resps[0].Error(), resps[0].Error())
		} else if _, moved := vErr.IsMoved(); !moved {
			t.Fatalf("expected MOVED error, got %v", vErr)
		}
	})

	t.Run("DoMulti MovedRetries counter resets between retry loops", func(t *testing.T) {
		loopCount := 0
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				loopCount++
				// First loop: return MOVED (will be retried)
				// Second loop: return success (counter should have reset, allowing this)
				if loopCount == 1 {
					results := make([]RedisResult, len(multi))
					for i := range results {
						results[i] = NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
					}
					return &redisresults{s: results}
				}
				// Second loop: return success
				results := make([]RedisResult, len(multi))
				for i := range results {
					results[i] = NewResult(strmsg('+', "OK"), nil)
				}
				return &redisresults{s: results}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 1, // Limit is 1, but counter resets between loops
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resps := client.DoMulti(context.Background(), cmd)
		if len(resps) != 1 {
			t.Fatalf("expected 1 response, got %d", len(resps))
		}
		// Should succeed because counter resets between retry loops
		if v, err := resps[0].ToString(); err != nil || v != "OK" {
			t.Fatalf("expected OK, got %v %v", v, err)
		}
		if loopCount != 2 {
			t.Fatalf("expected 2 loops, got %d", loopCount)
		}
	})

	t.Run("DoMultiCache with multiple commands exceeds max MOVED retries", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
				// Always return MOVED
				results := make([]RedisResult, len(multi))
				for i := range results {
					results[i] = NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
				}
				return &redisresults{s: results}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 2,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd1 := client.B().Get().Key("key1").Cache()
		cmd2 := client.B().Get().Key("key2").Cache()
		resps := client.DoMultiCache(context.Background(), CT(cmd1, time.Second), CT(cmd2, time.Second))
		if len(resps) != 2 {
			t.Fatalf("expected 2 responses, got %d", len(resps))
		}
		// Both commands should have MOVED error
		for i, resp := range resps {
			if vErr, ok := resp.Error().(*RedisError); !ok {
				t.Fatalf("response %d: expected RedisError, got %T %v", i, resp.Error(), resp.Error())
			} else if _, moved := vErr.IsMoved(); !moved {
				t.Fatalf("response %d: expected MOVED error, got %v", i, vErr)
			}
		}
	})

	t.Run("Do with MaxMovedRedirections=1 fails immediately", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				// Always return MOVED
				return NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 1,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resp := client.Do(context.Background(), cmd)
		if vErr, ok := resp.Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resp.Error(), resp.Error())
		} else if _, moved := vErr.IsMoved(); !moved {
			t.Fatalf("expected MOVED error, got %v", vErr)
		}
	})

	t.Run("Do exceeds max ASK retries", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				// Return ASK error
				return NewResult(strmsg('-', "ASK 0 127.0.0.1:7001"), nil)
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				// Return OK for ASKING, and ASK error for the command to simulate infinite loop
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('-', "ASK 0 127.0.0.1:7001"), nil),
				}}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 3,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resp := client.Do(context.Background(), cmd)
		if vErr, ok := resp.Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resp.Error(), resp.Error())
		} else if _, ask := vErr.IsAsk(); !ask {
			t.Fatalf("expected ASK error, got %v", vErr)
		}
	})

	t.Run("DoCache exceeds max ASK retries", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
				// Return ASK error
				return NewResult(strmsg('-', "ASK 0 127.0.0.1:7001"), nil)
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				// DoCache with ASK uses askingMultiCache which uses DoMulti
				// The sequence is: CLIENT OPTIN, ASKING, MULTI, PTTL, CMD, EXEC
				// The response should correspond to this.

				execResp := []RedisMessage{
					strmsg('+', "OK"),                   // PTTL result (dummy)
					strmsg('-', "ASK 0 127.0.0.1:7001"), // CMD result (ASK)
				}

				return &redisresults{s: []RedisResult{
					{}, {}, {}, {}, {}, // First 5 results (ignored/checked for errors)
					NewResult(slicemsg('*', execResp), nil), // EXEC result
				}}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 2,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Cache()
		resp := client.DoCache(context.Background(), cmd, time.Second)
		if vErr, ok := resp.Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resp.Error(), resp.Error())
		} else if _, ask := vErr.IsAsk(); !ask {
			t.Fatalf("expected ASK error, got %v", vErr)
		}
	})

	t.Run("DoMulti exceeds max ASK retries", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				// Check if it's ASKING retry
				isAsking := false
				for _, cmd := range multi {
					if strings.Join(cmd.Commands(), " ") == "ASKING" {
						isAsking = true
						break
					}
				}

				if isAsking {
					// If ASKING is present, it's a retry.
					// We need to return [OK, ASK] for each command pair (ASKING, CMD)
					results := make([]RedisResult, len(multi))
					for i := 0; i < len(multi); i += 2 {
						results[i] = NewResult(strmsg('+', "OK"), nil)                     // ASKING
						results[i+1] = NewResult(strmsg('-', "ASK 0 127.0.0.1:7001"), nil) // CMD
					}
					return &redisresults{s: results}
				}

				// Initial call (no ASKING)
				results := make([]RedisResult, len(multi))
				for i := range results {
					results[i] = NewResult(strmsg('-', "ASK 0 127.0.0.1:7001"), nil)
				}
				return &redisresults{s: results}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 5,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resps := client.DoMulti(context.Background(), cmd)
		if len(resps) != 1 {
			t.Fatalf("expected 1 response, got %d", len(resps))
		}
		if vErr, ok := resps[0].Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resps[0].Error(), resps[0].Error())
		} else if _, ask := vErr.IsAsk(); !ask {
			t.Fatalf("expected ASK error, got %v", vErr)
		}
	})

	t.Run("DoMultiCache exceeds max ASK retries", func(t *testing.T) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
			DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
				// Return ASK error
				results := make([]RedisResult, len(multi))
				for i := range results {
					results[i] = NewResult(strmsg('-', "ASK 0 127.0.0.1:7001"), nil)
				}
				return &redisresults{s: results}
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				// Handle ASKING retry for Cache
				results := make([]RedisResult, len(multi))
				for i := 0; i < len(multi); i += 6 {
					// Fill dummies for first 5
					results[i] = NewResult(strmsg('+', "OK"), nil)
					results[i+1] = NewResult(strmsg('+', "OK"), nil)
					results[i+2] = NewResult(strmsg('+', "OK"), nil)
					results[i+3] = NewResult(strmsg('+', "OK"), nil)
					results[i+4] = NewResult(strmsg('+', "OK"), nil)

					// EXEC result at index 5
					execResp := []RedisMessage{
						strmsg('+', "OK"),                   // PTTL result
						strmsg('-', "ASK 0 127.0.0.1:7001"), // CMD result (ASK)
					}
					results[i+5] = NewResult(slicemsg('*', execResp), nil)
				}
				return &redisresults{s: results}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 4,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Cache()
		resps := client.DoMultiCache(context.Background(), CT(cmd, time.Second))
		if len(resps) != 1 {
			t.Fatalf("expected 1 response, got %d", len(resps))
		}
		if vErr, ok := resps[0].Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resps[0].Error(), resps[0].Error())
		} else if _, ask := vErr.IsAsk(); !ask {
			t.Fatalf("expected ASK error, got %v", vErr)
		}
	})

	t.Run("Do mixed MOVED and ASK exceeds max retries", func(t *testing.T) {
		attempts := 0
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				attempts++
				// 1. MOVED
				// 2. ASK
				// 3. (DoMulti handles this step, returning MOVED)
				// 4. ASK (Limit reached)
				if attempts == 1 {
					return NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil)
				}
				return NewResult(strmsg('-', "ASK 0 127.0.0.1:7001"), nil)
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				// Used when ASK is handled
				// Return OK for ASKING, and MOVED for the command
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('-', "MOVED 0 127.0.0.1:7001"), nil),
				}}
			},
		}
		client, err := newClusterClient(
			&ClientOption{
				InitAddress: []string{":0"},
				ClusterOption: ClusterOption{
					MaxMovedRedirections: 3,
				},
			},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		cmd := client.B().Get().Key("test").Build()
		resp := client.Do(context.Background(), cmd)
		if vErr, ok := resp.Error().(*RedisError); !ok {
			t.Fatalf("expected RedisError, got %T %v", resp.Error(), resp.Error())
		} else if _, ask := vErr.IsAsk(); !ask {
			t.Fatalf("expected ASK error, got %v", vErr)
		}
	})
}

func TestClusterClientCacheASKRetry(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	setup := func() (*clusterClient, *mockConn) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return RedisResult{}
			},
		}
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		return client, m
	}

	t.Run("DoCache Retry on ASK", func(t *testing.T) {
		client, m := setup()
		attempts := 0
		m.DoCacheFn = func(cmd Cacheable, ttl time.Duration) RedisResult {
			return NewResult(strmsg('-', "ASK 0 :0"), nil)
		}
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			attempts++
			if attempts == 1 {
				return &redisresults{s: []RedisResult{{}, {}, {}, {}, NewResult(strmsg('-', "ASK 0 :0"), nil), NewResult(RedisMessage{typ: '_'}, nil)}}
			}
			return &redisresults{s: []RedisResult{{}, {}, {}, {}, {}, NewResult(slicemsg('*', []RedisMessage{{}, {}, {}, {}, {}, strmsg('+', "OK")}), nil)}}
		}
		resp := client.DoCache(context.Background(), client.B().Get().Key("a1").Cache(), 10*time.Second)
		if v, err := resp.ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if attempts != 2 {
			t.Fatalf("expected 2 attempts, got %v", attempts)
		}
	})

	t.Run("DoMultiCache Retry on ASK", func(t *testing.T) {
		client, m := setup()

		attempts := 0
		m.DoMultiCacheFn = func(multi ...CacheableTTL) *redisresults {
			return &redisresults{s: []RedisResult{NewResult(strmsg('-', "ASK 0 :0"), nil)}}
		}
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			attempts++
			if attempts == 1 {
				return &redisresults{s: []RedisResult{{}, {}, {}, {}, NewResult(strmsg('-', "ASK 0 :0"), nil), NewResult(RedisMessage{typ: '_'}, nil)}}
			}
			return &redisresults{s: []RedisResult{{}, {}, {}, {}, {}, NewResult(slicemsg('*', []RedisMessage{{}, {}, {}, {}, {}, strmsg('+', "OK")}), nil)}}
		}
		resps := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a1").Cache(), 10*time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if attempts != 2 {
			t.Fatalf("expected 2 attempts, got %v", attempts)
		}
	})

	t.Run("DoCache Retry on ASK with StaticClientTTL", func(t *testing.T) {
		client, m := setup()
		askDone := false
		m.DoCacheFn = func(cmd Cacheable, ttl time.Duration) RedisResult {
			return NewResult(strmsg('-', "ASK 0 :0"), nil)
		}
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			askDone = true
			// askingMultiCache under .ToStaticTTL() must emit a stride-3
			// packet per key: [OPT_IN, ASKING, cmd]. The full stride-6
			// standard wire would be 6 cmds for one key.
			if len(multi) != 3 {
				t.Errorf("expected 3 cmds on ASK wire under .ToStaticTTL(), got %d", len(multi))
			}
			// Reply at offset 2 is the cmd reply directly (no EXEC unwrap).
			return &redisresults{s: []RedisResult{{}, {}, NewResult(strmsg('+', "OK"), nil)}}
		}
		resp := client.DoCache(context.Background(), client.B().Get().Key("a1").Cache().ToStaticTTL(), 10*time.Second)
		if v, err := resp.ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if !askDone {
			t.Fatalf("ASK redirect path never fired")
		}
	})

	t.Run("DoMultiCache Retry on ASK with StaticClientTTL", func(t *testing.T) {
		client, m := setup()
		askDone := false
		m.DoMultiCacheFn = func(multi ...CacheableTTL) *redisresults {
			return &redisresults{s: []RedisResult{NewResult(strmsg('-', "ASK 0 :0"), nil)}}
		}
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			askDone = true
			if len(multi) != 3 {
				t.Errorf("expected 3 cmds on ASK wire under .ToStaticTTL() (1 key × stride 3), got %d", len(multi))
			}
			return &redisresults{s: []RedisResult{{}, {}, NewResult(strmsg('+', "OK"), nil)}}
		}
		resps := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("a1").Cache().ToStaticTTL(), 10*time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if !askDone {
			t.Fatalf("ASK redirect path never fired")
		}
	})

	t.Run("DoCache Retry on ASK with StaticClientTTL transport error", func(t *testing.T) {
		client, m := setup()
		askDone := false
		errInjected := false
		m.DoCacheFn = func(cmd Cacheable, ttl time.Duration) RedisResult {
			return NewResult(strmsg('-', "ASK 0 :0"), nil)
		}
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			askDone = true
			if !errInjected {
				// First askingMultiCache call: inject a transport error on the
				// cmd offset (stride-3, offset 2) to exercise the .ToStaticTTL()
				// ASK-redirect error-propagation branch.
				errInjected = true
				return &redisresults{s: []RedisResult{
					{}, {},
					NewErrorResult(errors.New("transport: connection closed")),
				}}
			}
			// shouldRefreshRetry treats non-RedisError as RedirectRetry, so
			// the cluster client loops back through pick → DoCache → ASK →
			// askingMultiCache. On the second pass, succeed so the test
			// terminates instead of retrying forever.
			return &redisresults{s: []RedisResult{{}, {}, NewResult(strmsg('+', "OK"), nil)}}
		}
		resp := client.DoCache(context.Background(), client.B().Get().Key("a1").Cache().ToStaticTTL(), 10*time.Second)
		if v, err := resp.ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected final response %v %v", v, err)
		}
		if !askDone || !errInjected {
			t.Fatalf("ASK redirect transport-error path never fired (askDone=%v errInjected=%v)", askDone, errInjected)
		}
	})

	t.Run("DoCache Retry on MOVED with StaticClientTTL", func(t *testing.T) {
		client, m := setup()
		attempts := 0
		var taggedOnRetry bool
		m.DoCacheFn = func(cmd Cacheable, ttl time.Duration) RedisResult {
			attempts++
			if attempts == 1 {
				return NewResult(strmsg('-', "MOVED 0 127.0.0.1:0"), nil)
			}
			// Second call runs on the new owner (ncc.DoCache); cluster
			// passes the original Cacheable, so the static-TTL tag must
			// still be set on the retry.
			taggedOnRetry = cmds.IsStaticTTL(Completed(cmd))
			return NewResult(strmsg('+', "OK"), nil)
		}
		resp := client.DoCache(context.Background(), client.B().Get().Key("a1").Cache().ToStaticTTL(), 10*time.Second)
		if v, err := resp.ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if attempts != 2 {
			t.Fatalf("expected 2 DoCache attempts (initial + MOVED retry), got %d", attempts)
		}
		if !taggedOnRetry {
			t.Fatalf("staticTTLTag should still be set on the cmd when the cluster retries via ncc.DoCache")
		}
	})

	t.Run("DoMultiCache Retry on ASK with mixed StaticClientTTL strips tag", func(t *testing.T) {
		// All-or-nothing: a mixed batch (one tagged, one untagged) must take
		// the wrapped stride-6 ASK wire AND strip staticTTLTag from every
		// wire-side cmd. If the tag survives, the read loop on the ASK-target
		// would fire the static-TTL gate on the cmd's "QUEUED" reply inside
		// MULTI/EXEC and pollute the cache. We assert here that the wire
		// length matches stride-6 per key and the cmd at offset 4 has its
		// staticTTLTag cleared.
		client, m := setup()
		var seenStride int
		var taggedCmdsOnWire int
		m.DoMultiCacheFn = func(multi ...CacheableTTL) *redisresults {
			// Force ASK on both keys so askingMultiCache runs with the mixed batch.
			rs := make([]RedisResult, len(multi))
			for i := range multi {
				rs[i] = NewResult(strmsg('-', "ASK 0 :0"), nil)
			}
			return &redisresults{s: rs}
		}
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			seenStride = len(multi) / 2 // 2 keys
			for _, c := range multi {
				if cmds.IsStaticTTL(c) {
					taggedCmdsOnWire++
				}
			}
			// Stride-6 EXEC reply per key: array of [PTTL, value]; cmd reply
			// at offset 4 is "QUEUED" inside the transaction.
			rs := make([]RedisResult, len(multi))
			for i := range multi {
				switch (i + 1) % 6 {
				case 0: // EXEC reply
					rs[i] = NewResult(slicemsg('*', []RedisMessage{
						{typ: ':', intlen: 10000},
						strmsg('$', "v"),
					}), nil)
				default:
					rs[i] = NewResult(strmsg('+', "OK"), nil)
				}
			}
			return &redisresults{s: rs}
		}
		_ = client.DoMultiCache(context.Background(),
			CT(client.B().Get().Key("k1").Cache().ToStaticTTL(), 10*time.Second),
			CT(client.B().Get().Key("k2").Cache(), 10*time.Second),
		)
		if seenStride != 6 {
			t.Fatalf("expected stride-6 wrapped ASK wire for mixed batch, got stride %d", seenStride)
		}
		if taggedCmdsOnWire != 0 {
			t.Fatalf("expected staticTTLTag to be stripped from every wire-side cmd in mixed ASK batch, found %d tagged", taggedCmdsOnWire)
		}
	})

}

//gocyclo:ignore
func TestClusterClient_SendReadOperationToReplicaNodeWriteOperationToPrimaryNode(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
			"SET Do V": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "SET Do V"), nil)
			},
			"SET K2{a} V2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "SET K2{a} V2{a}"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "SET K1") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "SET K2") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "MULTI") {
					resps[i] = NewResult(strmsg('+', "MULTI"), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "EXEC") {
					resps[i] = NewResult(strmsg('+', "EXEC"), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
	}
	replicaNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "GET K1") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
			"GET K1{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Cmd.Commands(), " "), "GET K1") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return cmd.IsReadOnly()
			},
			ReplicaSelector: func(slot uint16, replicas []NodeInfo) int {
				return 0
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary node
				return primaryNodeConn
			} else { // replica node
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("Do read operation", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "GET Do" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Do write operation", func(t *testing.T) {
		c := client.B().Set().Key("Do").Value("V").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "SET Do V" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot All Read Operations", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot Read Operation And Write Operation", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Set().Key("K2{a}").Value("V2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "SET K2{a} V2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot Operations + Init Slot", func(t *testing.T) {
		c1 := client.B().Multi().Build()
		c2 := client.B().Set().Key("K1{a}").Value("V1{a}").Build()
		c3 := client.B().Set().Key("K2{a}").Value("V2{a}").Build()
		c4 := client.B().Exec().Build()
		resps := client.DoMulti(context.Background(), c1, c2, c3, c4)
		if v, err := resps[0].ToString(); err != nil || v != "MULTI" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "SET K1{a} V1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "SET K2{a} V2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "EXEC" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMixCxSlot {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMulti(context.Background(), c1, c2, c3)
	})

	t.Run("DoMulti Multi Slot All Read Operations", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})
	t.Run("DoMulti Multi Slot Read & Write Operations", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			if i%2 == 0 {
				multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
			} else {
				multi[i] = client.B().Set().Key(fmt.Sprintf("K2{%d}", i)).Value(fmt.Sprintf("V2{%d}", i)).Build()
			}
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if i%2 == 0 {
				if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			} else {
				if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("SET K2{%d} V2{%d}", i, i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
		}
	})

	t.Run("DoCache Operation", func(t *testing.T) {
		c := client.B().Get().Key("DoCache").Cache()
		if v, err := client.DoCache(context.Background(), c, 100).ToString(); err != nil || v != "GET DoCache" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{a}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		multi := make([]CacheableTTL, 500)
		for i := range multi {
			multi[i] = CT(client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Cache(), time.Second)
		}
		resps := client.DoMultiCache(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Receive", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Receive Redis Err", func(t *testing.T) {
		c := client.B().Ssubscribe().Channel("ch").Build()
		e := &RedisError{}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		if err := client.Receive(context.Background(), c, func(message PubSubMessage) {}); err != e {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Dedicated Cross Slot Err", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		client.Dedicated(func(c DedicatedClient) error {
			c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
			return c.Do(context.Background(), c.B().Get().Key("b").Build()).Error()
		})
	})

	t.Run("Dedicated Cross Slot Err Multi", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire {
			return &mockWire{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{strmsg('+', "a")}), nil),
					}}
				},
			}
		}
		client.Dedicated(func(c DedicatedClient) (err error) {
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("b").Build(),
				c.B().Exec().Build(),
			)
			return nil
		})
	})

	t.Run("Dedicated Multi Cross Slot Err", func(t *testing.T) {
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		err := client.Dedicated(func(c DedicatedClient) (err error) {
			defer func() {
				err = errors.New(recover().(string))
			}()
			c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("b").Build(),
			)
			return nil
		})
		if err == nil || err.Error() != panicMsgCxSlot {
			t.Errorf("Multi should panic if cross slots is used")
		}
	})

	t.Run("Dedicated Receive Redis Err", func(t *testing.T) {
		e := &RedisError{}
		w := &mockWire{
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return e
			},
		}
		primaryNodeConn.AcquireFn = func() wire { return w }
		replicaNodeConn.AcquireFn = func() wire { return w } // Subscribe can work on replicas
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Receive(context.Background(), c.B().Subscribe().Channel("a").Build(), func(msg PubSubMessage) {})
		}); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if v := c.DoMulti(context.Background()); len(v) != 0 {
				t.Fatalf("received unexpected response %v", v)
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Info().Build(),
				c.B().Info().Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)[3].val.values() {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-ch; err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			c.Close()
			return nil
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		c, cancel := client.Dedicate()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v := c.DoMulti(context.Background()); len(v) != 0 {
			t.Fatalf("received unexpected response %v", v)
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Info().Build(),
			c.B().Info().Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Multi().Build(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
			c.B().Exec().Build(),
		)[3].val.values() {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		c.Close()
		cancel()

		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})
}

//gocyclo:ignore
func TestClusterClient_SendToOnlyPrimaryNodeWhenPrimaryNodeSelected(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
			"GET K1{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
	}
	replicaNodeConn := &mockConn{}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return true
			},
			ReplicaSelector: func(slot uint16, replicas []NodeInfo) int {
				return -1
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary nodes
				return primaryNodeConn
			} else { // replica nodes
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("Do", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "GET Do" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot + Init Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Info().Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "INFO" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMixCxSlot {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMulti(context.Background(), c1, c2, c3)
	})

	t.Run("DoMulti Multi Slot", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("DoCache", func(t *testing.T) {
		c := client.B().Get().Key("DoCache").Cache()
		if v, err := client.DoCache(context.Background(), c, 100).ToString(); err != nil || v != "GET DoCache" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{a}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		multi := make([]CacheableTTL, 500)
		for i := range multi {
			multi[i] = CT(client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Cache(), time.Second)
		}
		resps := client.DoMultiCache(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Receive", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}

		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Receive Redis Err", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		e := &RedisError{}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		if err := client.Receive(context.Background(), c, func(message PubSubMessage) {}); err != e {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Dedicated Err", func(t *testing.T) {
		v := errors.New("fn err")
		if err := client.Dedicated(func(client DedicatedClient) error {
			return v
		}); err != v {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated Cross Slot Err", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		client.Dedicated(func(c DedicatedClient) error {
			c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
			return c.Do(context.Background(), c.B().Get().Key("b").Build()).Error()
		})
	})

	t.Run("Dedicated Cross Slot Err Multi", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire {
			return &mockWire{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{strmsg('+', "a")}), nil),
					}}
				},
			}
		}
		client.Dedicated(func(c DedicatedClient) (err error) {
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("b").Build(),
				c.B().Exec().Build(),
			)
			return nil
		})
	})

	t.Run("Dedicated Multi Cross Slot Err", func(t *testing.T) {
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		err := client.Dedicated(func(c DedicatedClient) (err error) {
			defer func() {
				err = errors.New(recover().(string))
			}()
			c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("b").Build(),
			)
			return nil
		})
		if err == nil || err.Error() != panicMsgCxSlot {
			t.Errorf("Multi should panic if cross slots is used")
		}
	})

	t.Run("Dedicated Receive Redis Err", func(t *testing.T) {
		e := &RedisError{}
		w := &mockWire{
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return e
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {})
		}); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if v := c.DoMulti(context.Background()); len(v) != 0 {
				t.Fatalf("received unexpected response %v", v)
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Info().Build(),
				c.B().Info().Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)[3].val.values() {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-ch; err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			c.Close()
			return nil
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		c, cancel := client.Dedicate()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v := c.DoMulti(context.Background()); len(v) != 0 {
			t.Fatalf("received unexpected response %v", v)
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Info().Build(),
			c.B().Info().Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Multi().Build(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
			c.B().Exec().Build(),
		)[3].val.values() {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		c.Close()
		cancel()

		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})
}

func TestClusterClientConnLifetime(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	setup := func() (*clusterClient, *mockConn) {
		m := &mockConn{
			DoFn: func(cmd Completed) RedisResult {
				if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
					return slotsMultiResp
				}
				return NewResult(strmsg('+', "OK"), nil)
			},
		}
		client, err := newClusterClient(
			&ClientOption{InitAddress: []string{":0"}, ConnLifetime: 5 * time.Second},
			func(dst string, opt *ClientOption) conn { return m },
			newRetryer(defaultRetryDelayFn),
		)
		if err != nil {
			t.Fatalf("unexpected error %v", err)
		}
		return client, m
	}

	t.Run("Do ConnLifetime", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoFn = func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			if atomic.AddInt64(&attempts, 1) == 1 {
				return NewErrorResult(errConnExpired)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Do ConnLifetime in MOVE", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoFn = func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			switch atomic.AddInt64(&attempts, 1) {
			case 1:
				return NewResult(strmsg('-', "MOVED 0 :1"), nil)
			case 2:
				return NewErrorResult(errConnExpired)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Do ConnLifetime in ASK", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoFn = func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			return NewResult(strmsg('-', "ASK 0 :0"), nil)
		}
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			if atomic.AddInt64(&attempts, 1) == 1 {
				return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil), NewErrorResult(errConnExpired)}}
			}
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil), NewResult(strmsg('+', "OK"), nil)}}
		}
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoCache ConnLifetime", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoFn = func(cmd Completed) RedisResult { return slotsMultiResp }
		m.DoCacheFn = func(cmd Cacheable, ttl time.Duration) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			if atomic.AddInt64(&attempts, 1) == 1 {
				return NewErrorResult(errConnExpired)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}
		if v, err := client.DoCache(context.Background(), client.B().Get().Key("Do").Cache(), 0).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoCache ConnLifetime in MOVE", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoFn = func(cmd Completed) RedisResult { return slotsMultiResp }
		m.DoCacheFn = func(cmd Cacheable, ttl time.Duration) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsMultiResp
			}
			switch atomic.AddInt64(&attempts, 1) {
			case 1:
				return NewResult(strmsg('-', "MOVED 0 :1"), nil)
			case 2:
				return NewErrorResult(errConnExpired)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}
		if v, err := client.DoCache(context.Background(), client.B().Get().Key("Do").Cache(), 0).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoCache ConnLifetime in ASK", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoFn = func(cmd Completed) RedisResult { return slotsMultiResp }
		m.DoCacheFn = func(cmd Cacheable, ttl time.Duration) RedisResult {
			return NewResult(strmsg('-', "ASK 0 :0"), nil)
		}
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			if atomic.AddInt64(&attempts, 1) == 1 {
				return &redisresults{s: []RedisResult{{}, NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired)}}
			}
			return &redisresults{s: []RedisResult{{}, {}, {}, {}, {}, NewResult(slicemsg('*', []RedisMessage{{}, strmsg('+', "OK")}), nil)}}
		}
		if v, err := client.DoCache(context.Background(), client.B().Get().Key("Do").Cache(), 0).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti ConnLifetime - at the head of processing", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoFn = func(cmd Completed) RedisResult { return slotsMultiResp }
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			if atomic.AddInt64(&attempts, 1) == 1 {
				return &redisresults{s: []RedisResult{NewErrorResult(errConnExpired)}}
			}
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil)}}
		}
		if v, err := client.DoMulti(context.Background(), client.B().Get().Key("Do").Build())[0].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti ConnLifetime - in the middle of processing", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoFn = func(cmd Completed) RedisResult { return slotsMultiResp }
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			if atomic.AddInt64(&attempts, 1) == 1 {
				return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil), NewErrorResult(errConnExpired)}}
			}
			// recover the failure of the first call
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil)}}
		}
		resps := client.DoMulti(context.Background(), client.B().Get().Key("Do").Build(), client.B().Get().Key("Do").Build())
		if len(resps) != 2 {
			t.Errorf("unexpected response length %v", len(resps))
		}
		for _, resp := range resps {
			if v, err := resp.ToString(); err != nil || v != "OK" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("DoMulti ConnLifetime Transaction Block", func(t *testing.T) {
		client, m := setup()
		var (
			attempts int64
			orgMulti []Completed
		)
		m.DoFn = func(cmd Completed) RedisResult { return slotsMultiResp }
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			switch atomic.AddInt64(&attempts, 1) {
			case 1: // errConnExpired at the head of processing
				orgMulti = multi
				return &redisresults{s: []RedisResult{NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired)}}
			case 2: // errConnExpired at Multi command
				if len(multi) != 6 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[0].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred at the head of processing, %v", multi)
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "1"), nil),
					NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired),
				}}
			case 3: // errConnExpired in the middle of transaction block
				if len(multi) != 5 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[1].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred at Multi Command, %v", multi)
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired),
				}}
			case 4: // errConnExpired at Exec Command
				if len(multi) != 5 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[1].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred in the middle of transaction block, %v", multi)
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewErrorResult(errConnExpired), NewErrorResult(errConnExpired),
				}}
			case 5: // errConnExpired at end of processing
				if len(multi) != 5 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[1].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred at at Exec Command, %v", multi)
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewResult(slicemsg('*', []RedisMessage{
						strmsg('+', "2"),
						strmsg('+', "3"),
					}), nil),
					NewErrorResult(errConnExpired),
				}}
			case 6:
				if len(multi) != 1 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[5].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred at end of processing, %v", multi)
				}
			}
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "4"), nil)}}
		}
		multi := []Completed{
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Incr().Key("2{t}").Build(),
			client.B().Incr().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
		}
		resps := client.DoMulti(context.Background(), multi...)
		if len(resps) != 6 {
			t.Fatalf("unexpected response length %v", len(resps))
		}
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "QUEUE" {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "QUEUE" {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[4].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"2", "3"}) {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[5].ToString(); err != nil || v != "4" {
			t.Errorf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti ConnLifetime in ASK - in the middle of processing", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoFn = func(cmd Completed) RedisResult { return slotsMultiResp }
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			ret := make([]RedisResult, len(multi))
			switch atomic.AddInt64(&attempts, 1) {
			case 1:
				for i := range ret {
					ret[i] = NewResult(strmsg('-', "ASK 0 :1"), nil)
				}
				return &redisresults{s: ret}
			case 2:
				return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired)}}
			}
			for i := 0; i < len(multi); i += 2 {
				ret[i] = NewResult(strmsg('+', "OK"), nil)
				ret[i+1] = NewResult(strmsg('+', multi[i+1].Commands()[1]), nil)
			}
			return &redisresults{s: ret}
		}
		resps := client.DoMulti(context.Background(), client.B().Get().Key("a").Build(), client.B().Get().Key("b").Build())
		if len(resps) != 2 {
			t.Errorf("unexpected response length %v", len(resps))
		}
		for i, resp := range resps {
			v, err := resp.ToString()
			if err != nil || i == 0 && v != "a" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if err != nil || i == 1 && v != "b" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("DoMulti ConnLifetime Transaction Block in ASK", func(t *testing.T) {
		client, m := setup()
		var (
			attempts int64
			orgMulti []Completed
		)
		m.DoFn = func(cmd Completed) RedisResult { return slotsMultiResp }
		m.DoMultiFn = func(multi ...Completed) *redisresults {
			switch atomic.AddInt64(&attempts, 1) {
			case 1:
				ret := make([]RedisResult, len(multi))
				for i := range ret {
					if isMulti(multi[i]) || isExec(multi[i]) {
						ret[i] = NewResult(strmsg('+', "OK"), nil)
						continue
					}
					ret[i] = NewResult(strmsg('-', "ASK 0 :1"), nil)
				}
				return &redisresults{s: ret}
			case 2: // errConnExpired at the head of processing
				orgMulti = multi
				return &redisresults{s: []RedisResult{NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired)}}
			case 3: // errConnExpired at Asking command before Multi command
				if len(multi) != 9 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[0].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred at the head of processing, %v", multi)
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('+', "1"), nil),
					NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired),
				}}
			case 4: // errConnExpired at Multi command
				if len(multi) != 7 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[2].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred at Asking command before Multi command, %v", multi)
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired),
				}}
			case 5: // errConnExpired in the middle of transaction block
				if len(multi) != 7 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[2].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred at Multi Command, %v", multi)
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired),
				}}
			case 6: // errConnExpired at Exec Command
				if len(multi) != 7 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[2].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred in the middle of transaction block, %v", multi)
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewErrorResult(errConnExpired), NewErrorResult(errConnExpired), NewErrorResult(errConnExpired),
				}}
			case 7: // errConnExpired at end of processing
				if len(multi) != 7 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[2].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred at at Exec Command, %v", multi)
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "OK"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewResult(strmsg('+', "QUEUE"), nil),
					NewResult(slicemsg('*', []RedisMessage{
						strmsg('+', "2"),
						strmsg('+', "3"),
					}), nil),
					NewResult(strmsg('+', "OK"), nil),
					NewErrorResult(errConnExpired),
				}}
			case 8:
				if len(multi) != 2 || !reflect.DeepEqual(multi[0].Commands(), orgMulti[7].Commands()) {
					t.Fatalf("unexpected multi when errConnExpired occurred at end of processing, %v", multi)
				}
			}
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "4"), nil)}}
		}
		multi := []Completed{
			client.B().Get().Key("1{t}").Build(),
			client.B().Multi().Build(),
			client.B().Incr().Key("2{t}").Build(),
			client.B().Incr().Key("3{t}").Build(),
			client.B().Exec().Build(),
			client.B().Get().Key("4{t}").Build(),
		}
		resps := client.DoMulti(context.Background(), multi...)
		if len(resps) != 6 {
			t.Fatalf("unexpected response length %v", len(resps))
		}
		if v, err := resps[0].ToString(); err != nil || v != "1" {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "OK" {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "QUEUE" {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "QUEUE" {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[4].AsStrSlice(); err != nil || !reflect.DeepEqual(v, []string{"2", "3"}) {
			t.Errorf("unexpected response %v %v", v, err)
		}
		if v, err := resps[5].ToString(); err != nil || v != "4" {
			t.Errorf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache ConnLifetime - at the head of processing", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoMultiCacheFn = func(multi ...CacheableTTL) *redisresults {
			if atomic.AddInt64(&attempts, 1) == 1 {
				return &redisresults{s: []RedisResult{NewErrorResult(errConnExpired)}}
			}
			// recover the failure of the first call
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil)}}
		}
		if v, err := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("Do").Cache(), 0))[0].ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache ConnLifetime in the middle of processing", func(t *testing.T) {
		client, m := setup()
		var attempts int64
		m.DoMultiCacheFn = func(multi ...CacheableTTL) *redisresults {
			if atomic.AddInt64(&attempts, 1) == 1 {
				return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil), NewErrorResult(errConnExpired)}}
			}
			// recover the failure of the first call
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil)}}
		}
		resps := client.DoMultiCache(context.Background(), CT(client.B().Get().Key("Do").Cache(), 0), CT(client.B().Get().Key("Do").Cache(), 0))
		if len(resps) != 2 {
			t.Errorf("unexpected response length %v", len(resps))
		}
		for _, resp := range resps {
			if v, err := resp.ToString(); err != nil || v != "OK" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Receive ConnLifetime", func(t *testing.T) {
		client, m := setup()
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		var attempts int64
		m.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if atomic.AddInt64(&attempts, 1) == 1 {
				return errConnExpired
			}
			return nil
		}
		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})
}

//gocyclo:ignore
func TestClusterClient_SendToAlternatePrimaryAndReplicaNodes(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{b}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{b}"), nil)
			},
		},
	}
	replicaNodeConn := &mockConn{
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{b}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{b}"), nil)
			},
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
		},
	}

	nextNode := -1
	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				nextNode++
				return (nextNode/2)%2 == 0
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary nodes
				return primaryNodeConn
			} else { // replica nodes
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("DoMulti Multi Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{b}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{b}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Multi Slot Large", func(t *testing.T) {
		var cmds []Completed
		for range 500 {
			cmds = append(cmds, client.B().Get().Key("K1{a}").Build())
		}
		resps := client.DoMulti(context.Background(), cmds...)
		for _, resp := range resps {
			if v, err := resp.ToString(); err != nil || v != "GET K1{a}" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{b}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{b}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot Large", func(t *testing.T) {
		var cmds []CacheableTTL
		for range 500 {
			cmds = append(cmds, CT(client.B().Get().Key("K1{a}").Cache(), time.Second))
		}
		resps := client.DoMultiCache(context.Background(), cmds...)
		for _, resp := range resps {
			if v, err := resp.ToString(); err != nil || v != "GET K1{a}" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})
}

func TestClusterClient_ReadNodeSelector_SendToOnlyPrimaryNodeWhenPrimaryNodeSelected(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
			"GET K1{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
	}
	replicaNodeConn := &mockConn{}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return true
			},
			ReadNodeSelector: func(slot uint16, nodes []NodeInfo) int {
				return 0
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary nodes
				return primaryNodeConn
			} else { // replica nodes
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("Do", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "GET Do" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot + Init Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Info().Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "INFO" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMixCxSlot {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMulti(context.Background(), c1, c2, c3)
	})

	t.Run("DoMulti Multi Slot", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("DoCache", func(t *testing.T) {
		c := client.B().Get().Key("DoCache").Cache()
		if v, err := client.DoCache(context.Background(), c, 100).ToString(); err != nil || v != "GET DoCache" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{a}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		multi := make([]CacheableTTL, 500)
		for i := range multi {
			multi[i] = CT(client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Cache(), time.Second)
		}
		resps := client.DoMultiCache(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Receive", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}

		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Receive Redis Err", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		e := &RedisError{}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		if err := client.Receive(context.Background(), c, func(message PubSubMessage) {}); err != e {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Dedicated Err", func(t *testing.T) {
		v := errors.New("fn err")
		if err := client.Dedicated(func(client DedicatedClient) error {
			return v
		}); err != v {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated Cross Slot Err", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		client.Dedicated(func(c DedicatedClient) error {
			c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
			return c.Do(context.Background(), c.B().Get().Key("b").Build()).Error()
		})
	})

	t.Run("Dedicated Cross Slot Err Multi", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire {
			return &mockWire{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{strmsg('+', "a")}), nil),
					}}
				},
			}
		}
		client.Dedicated(func(c DedicatedClient) (err error) {
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("b").Build(),
				c.B().Exec().Build(),
			)
			return nil
		})
	})

	t.Run("Dedicated Multi Cross Slot Err", func(t *testing.T) {
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		err := client.Dedicated(func(c DedicatedClient) (err error) {
			defer func() {
				err = errors.New(recover().(string))
			}()
			c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("b").Build(),
			)
			return nil
		})
		if err == nil || err.Error() != panicMsgCxSlot {
			t.Errorf("Multi should panic if cross slots is used")
		}
	})

	t.Run("Dedicated Receive Redis Err", func(t *testing.T) {
		e := &RedisError{}
		w := &mockWire{
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return e
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {})
		}); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if v := c.DoMulti(context.Background()); len(v) != 0 {
				t.Fatalf("received unexpected response %v", v)
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Info().Build(),
				c.B().Info().Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)[3].val.values() {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-ch; err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			c.Close()
			return nil
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		c, cancel := client.Dedicate()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v := c.DoMulti(context.Background()); len(v) != 0 {
			t.Fatalf("received unexpected response %v", v)
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Info().Build(),
			c.B().Info().Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Multi().Build(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
			c.B().Exec().Build(),
		)[3].val.values() {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		c.Close()
		cancel()

		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})
}

func TestClusterClient_ReadNodeSelector_SendToOnlyPrimaryNodeWhenIndexIsOutOfRange(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
			"GET K1{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
	}
	replicaNodeConn := &mockConn{}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return true
			},
			ReadNodeSelector: func(slot uint16, nodes []NodeInfo) int {
				return -1
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary nodes
				return primaryNodeConn
			} else { // replica nodes
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("Do", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "GET Do" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot + Init Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Info().Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "INFO" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMixCxSlot {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMulti(context.Background(), c1, c2, c3)
	})

	t.Run("DoMulti Multi Slot", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("DoCache", func(t *testing.T) {
		c := client.B().Get().Key("DoCache").Cache()
		if v, err := client.DoCache(context.Background(), c, 100).ToString(); err != nil || v != "GET DoCache" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{a}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		multi := make([]CacheableTTL, 500)
		for i := range multi {
			multi[i] = CT(client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Cache(), time.Second)
		}
		resps := client.DoMultiCache(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Receive", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}

		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Receive Redis Err", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		e := &RedisError{}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		if err := client.Receive(context.Background(), c, func(message PubSubMessage) {}); err != e {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Dedicated Err", func(t *testing.T) {
		v := errors.New("fn err")
		if err := client.Dedicated(func(client DedicatedClient) error {
			return v
		}); err != v {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated Cross Slot Err", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		client.Dedicated(func(c DedicatedClient) error {
			c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
			return c.Do(context.Background(), c.B().Get().Key("b").Build()).Error()
		})
	})

	t.Run("Dedicated Cross Slot Err Multi", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire {
			return &mockWire{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{strmsg('+', "a")}), nil),
					}}
				},
			}
		}
		client.Dedicated(func(c DedicatedClient) (err error) {
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("b").Build(),
				c.B().Exec().Build(),
			)
			return nil
		})
	})

	t.Run("Dedicated Multi Cross Slot Err", func(t *testing.T) {
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		err := client.Dedicated(func(c DedicatedClient) (err error) {
			defer func() {
				err = errors.New(recover().(string))
			}()
			c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("b").Build(),
			)
			return nil
		})
		if err == nil || err.Error() != panicMsgCxSlot {
			t.Errorf("Multi should panic if cross slots is used")
		}
	})

	t.Run("Dedicated Receive Redis Err", func(t *testing.T) {
		e := &RedisError{}
		w := &mockWire{
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return e
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {})
		}); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if v := c.DoMulti(context.Background()); len(v) != 0 {
				t.Fatalf("received unexpected response %v", v)
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Info().Build(),
				c.B().Info().Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)[3].val.values() {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-ch; err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			c.Close()
			return nil
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		c, cancel := client.Dedicate()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v := c.DoMulti(context.Background()); len(v) != 0 {
			t.Fatalf("received unexpected response %v", v)
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Info().Build(),
			c.B().Info().Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Multi().Build(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
			c.B().Exec().Build(),
		)[3].val.values() {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		c.Close()
		cancel()

		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})
}

func TestClusterClient_ReadNodeSelector_SendReadOperationToReplicaNodeWriteOperationToPrimaryNode(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
			"SET Do V": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "SET Do V"), nil)
			},
			"SET K2{a} V2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "SET K2{a} V2{a}"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "SET K1") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "SET K2") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "MULTI") {
					resps[i] = NewResult(strmsg('+', "MULTI"), nil)
					continue
				}
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "EXEC") {
					resps[i] = NewResult(strmsg('+', "EXEC"), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
	}
	replicaNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Commands(), " "), "GET K1") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
			"GET K1{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{a}": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET K2{a}"), nil)
			},
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if strings.HasPrefix(strings.Join(cmd.Cmd.Commands(), " "), "GET K1") {
					resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
					continue
				}

				return &redisresults{
					s: []RedisResult{},
				}
			}
			return &redisresults{s: resps}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return cmd.IsReadOnly()
			},
			ReadNodeSelector: func(slot uint16, nodes []NodeInfo) int {
				return 1
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary node
				return primaryNodeConn
			} else { // replica node
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("Do read operation", func(t *testing.T) {
		c := client.B().Get().Key("Do").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "GET Do" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("Do write operation", func(t *testing.T) {
		c := client.B().Set().Key("Do").Value("V").Build()
		if v, err := client.Do(context.Background(), c).ToString(); err != nil || v != "SET Do V" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot All Read Operations", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot Read Operation And Write Operation", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Set().Key("K2{a}").Value("V2{a}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "SET K2{a} V2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Single Slot Operations + Init Slot", func(t *testing.T) {
		c1 := client.B().Multi().Build()
		c2 := client.B().Set().Key("K1{a}").Value("V1{a}").Build()
		c3 := client.B().Set().Key("K2{a}").Value("V2{a}").Build()
		c4 := client.B().Exec().Build()
		resps := client.DoMulti(context.Background(), c1, c2, c3, c4)
		if v, err := resps[0].ToString(); err != nil || v != "MULTI" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "SET K1{a} V1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[2].ToString(); err != nil || v != "SET K2{a} V2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[3].ToString(); err != nil || v != "EXEC" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Cross Slot + Init Slot", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMixCxSlot {
				t.Errorf("DoMulti should panic if Cross Slot + Init Slot")
			}
		}()
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K1{b}").Build()
		c3 := client.B().Info().Build()
		client.DoMulti(context.Background(), c1, c2, c3)
	})

	t.Run("DoMulti Multi Slot All Read Operations", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})
	t.Run("DoMulti Multi Slot Read & Write Operations", func(t *testing.T) {
		multi := make([]Completed, 500)
		for i := range multi {
			if i%2 == 0 {
				multi[i] = client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Build()
			} else {
				multi[i] = client.B().Set().Key(fmt.Sprintf("K2{%d}", i)).Value(fmt.Sprintf("V2{%d}", i)).Build()
			}
		}
		resps := client.DoMulti(context.Background(), multi...)
		for i := range multi {
			if i%2 == 0 {
				if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			} else {
				if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("SET K2{%d} V2{%d}", i, i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
		}
	})

	t.Run("DoCache Operation", func(t *testing.T) {
		c := client.B().Get().Key("DoCache").Cache()
		if v, err := client.DoCache(context.Background(), c, 100).ToString(); err != nil || v != "GET DoCache" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Single Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{a}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		multi := make([]CacheableTTL, 500)
		for i := range multi {
			multi[i] = CT(client.B().Get().Key(fmt.Sprintf("K1{%d}", i)).Cache(), time.Second)
		}
		resps := client.DoMultiCache(context.Background(), multi...)
		for i := range multi {
			if v, err := resps[i].ToString(); err != nil || v != fmt.Sprintf("GET K1{%d}", i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("Receive", func(t *testing.T) {
		c := client.B().Subscribe().Channel("ch").Build()
		hdl := func(message PubSubMessage) {}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			if !reflect.DeepEqual(subscribe.Commands(), c.Commands()) {
				t.Fatalf("unexpected command %v", subscribe)
			}
			return nil
		}
		if err := client.Receive(context.Background(), c, hdl); err != nil {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Receive Redis Err", func(t *testing.T) {
		c := client.B().Ssubscribe().Channel("ch").Build()
		e := &RedisError{}
		primaryNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		replicaNodeConn.ReceiveFn = func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
			return e
		}
		if err := client.Receive(context.Background(), c, func(message PubSubMessage) {}); err != e {
			t.Fatalf("unexpected response %v", err)
		}
	})

	t.Run("Dedicated Cross Slot Err", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		client.Dedicated(func(c DedicatedClient) error {
			c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
			return c.Do(context.Background(), c.B().Get().Key("b").Build()).Error()
		})
	})

	t.Run("Dedicated Cross Slot Err Multi", func(t *testing.T) {
		defer func() {
			if err := recover(); err != panicMsgCxSlot {
				t.Errorf("Dedicated should panic if cross slots is used")
			}
		}()
		primaryNodeConn.AcquireFn = func() wire {
			return &mockWire{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{strmsg('+', "a")}), nil),
					}}
				},
			}
		}
		client.Dedicated(func(c DedicatedClient) (err error) {
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)
			c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("b").Build(),
				c.B().Exec().Build(),
			)
			return nil
		})
	})

	t.Run("Dedicated Multi Cross Slot Err", func(t *testing.T) {
		primaryNodeConn.AcquireFn = func() wire { return &mockWire{} }
		err := client.Dedicated(func(c DedicatedClient) (err error) {
			defer func() {
				err = errors.New(recover().(string))
			}()
			c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("b").Build(),
			)
			return nil
		})
		if err == nil || err.Error() != panicMsgCxSlot {
			t.Errorf("Multi should panic if cross slots is used")
		}
	})

	t.Run("Dedicated Receive Redis Err", func(t *testing.T) {
		e := &RedisError{}
		w := &mockWire{
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return e
			},
		}
		primaryNodeConn.AcquireFn = func() wire { return w }
		replicaNodeConn.AcquireFn = func() wire { return w } // Subscribe can work on replicas
		if err := client.Dedicated(func(c DedicatedClient) error {
			return c.Receive(context.Background(), c.B().Subscribe().Channel("a").Build(), func(msg PubSubMessage) {})
		}); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Dedicated", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		if err := client.Dedicated(func(c DedicatedClient) error {
			ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
			if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
			if v := c.DoMulti(context.Background()); len(v) != 0 {
				t.Fatalf("received unexpected response %v", v)
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Info().Build(),
				c.B().Info().Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
			) {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			for i, resp := range c.DoMulti(
				context.Background(),
				c.B().Multi().Build(),
				c.B().Get().Key("a").Build(),
				c.B().Get().Key("a").Build(),
				c.B().Exec().Build(),
			)[3].val.values() {
				if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
					t.Fatalf("unexpected response %v %v", v, err)
				}
			}
			if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-ch; err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
				t.Fatalf("unexpected ret %v", err)
			}
			c.Close()
			return nil
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})

	t.Run("Dedicate", func(t *testing.T) {
		closed := false
		w := &mockWire{
			DoFn: func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "Delegate"), nil)
			},
			DoMultiFn: func(cmd ...Completed) *redisresults {
				if len(cmd) == 4 {
					return &redisresults{s: []RedisResult{
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(strmsg('+', "OK"), nil),
						NewResult(slicemsg('*', []RedisMessage{
							strmsg('+', "Delegate0"),
							strmsg('+', "Delegate1"),
						}), nil),
					}}
				}
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "Delegate0"), nil),
					NewResult(strmsg('+', "Delegate1"), nil),
				}}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
				return ErrClosing
			},
			SetPubSubHooksFn: func(hooks PubSubHooks) <-chan error {
				ch := make(chan error, 1)
				ch <- ErrClosing
				close(ch)
				return ch
			},
			ErrorFn: func() error {
				return ErrClosing
			},
			CloseFn: func() {
				closed = true
			},
		}
		primaryNodeConn.AcquireFn = func() wire {
			return w
		}
		stored := false
		primaryNodeConn.StoreFn = func(ww wire) {
			if ww != w {
				t.Fatalf("received unexpected wire %v", ww)
			}
			stored = true
		}
		c, cancel := client.Dedicate()
		ch := c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}})
		if v, err := c.Do(context.Background(), c.B().Get().Key("a").Build()).ToString(); err != nil || v != "Delegate" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v := c.DoMulti(context.Background()); len(v) != 0 {
			t.Fatalf("received unexpected response %v", v)
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Info().Build(),
			c.B().Info().Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
		) {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		for i, resp := range c.DoMulti(
			context.Background(),
			c.B().Multi().Build(),
			c.B().Get().Key("a").Build(),
			c.B().Get().Key("a").Build(),
			c.B().Exec().Build(),
		)[3].val.values() {
			if v, err := resp.ToString(); err != nil || v != "Delegate"+strconv.Itoa(i) {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
		if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(msg PubSubMessage) {}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		if err := <-c.SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
			t.Fatalf("unexpected ret %v", err)
		}
		c.Close()
		cancel()

		if !stored {
			t.Fatalf("Dedicated doesn't put back the wire")
		}
		if !closed {
			t.Fatalf("Dedicated doesn't delegate Close")
		}
	})
}

func TestClusterClient_ReadNodeSelector_SendToAlternatePrimaryAndReplicaNodes(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	primaryNodeConn := &mockConn{
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				return slotsMultiResp
			},
			"INFO": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "INFO"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{b}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{b}"), nil)
			},
		},
	}
	replicaNodeConn := &mockConn{
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"GET Do": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET Do"), nil)
			},
			"GET K1{a}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{a}"), nil)
			},
			"GET K2{b}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K2{b}"), nil)
			},
		},
		DoCacheOverride: map[string]func(cmd Cacheable, ttl time.Duration) RedisResult{
			"GET DoCache": func(cmd Cacheable, ttl time.Duration) RedisResult {
				return NewResult(strmsg('+', "GET DoCache"), nil)
			},
		},
	}

	nextNode := -1
	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			ReadNodeSelector: func(_ uint16, _ []NodeInfo) int {
				nextNode++
				return (nextNode / 2) % 2
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" || dst == "127.0.2.1:0" { // primary nodes
				return primaryNodeConn
			} else { // replica nodes
				return replicaNodeConn
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	t.Run("DoMulti Multi Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Build()
		c2 := client.B().Get().Key("K2{b}").Build()
		resps := client.DoMulti(context.Background(), c1, c2)
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{b}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMulti Multi Slot Large", func(t *testing.T) {
		var cmds []Completed
		for range 500 {
			cmds = append(cmds, client.B().Get().Key("K1{a}").Build())
		}
		resps := client.DoMulti(context.Background(), cmds...)
		for _, resp := range resps {
			if v, err := resp.ToString(); err != nil || v != "GET K1{a}" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})

	t.Run("DoMultiCache Multi Slot", func(t *testing.T) {
		c1 := client.B().Get().Key("K1{a}").Cache()
		c2 := client.B().Get().Key("K2{b}").Cache()
		resps := client.DoMultiCache(context.Background(), CT(c1, time.Second), CT(c2, time.Second))
		if v, err := resps[0].ToString(); err != nil || v != "GET K1{a}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
		if v, err := resps[1].ToString(); err != nil || v != "GET K2{b}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	})

	t.Run("DoMultiCache Multi Slot Large", func(t *testing.T) {
		var cmds []CacheableTTL
		for range 500 {
			cmds = append(cmds, CT(client.B().Get().Key("K1{a}").Cache(), time.Second))
		}
		resps := client.DoMultiCache(context.Background(), cmds...)
		for _, resp := range resps {
			if v, err := resp.ToString(); err != nil || v != "GET K1{a}" {
				t.Fatalf("unexpected response %v %v", v, err)
			}
		}
	})
}

func TestClusterClient_Refresh_MissingSlotsForReplicas_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	var refresh int64
	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				if atomic.AddInt64(&refresh, 1) == 1 {
					return NewResult(slicemsg('*', slotsMultiResp.val.values()[:1]), nil)
				}
				return slotsMultiResp
			},
		},
	}
	replicaNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"GET K1{d}": func(cmd Completed) RedisResult {
				return NewResult(strmsg('+', "GET K1{d}"), nil)
			},
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return true
			},
			ReadNodeSelector: func(_ uint16, _ []NodeInfo) int {
				return 1
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" { // primary nodes
				return primaryNodeConn
			} else if dst == "127.0.3.1:1" { // replica nodes
				return replicaNodeConn
			}
			return &mockConn{}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	if v, err := client.Do(context.Background(), client.B().Get().Key("K1{d}").Build()).ToString(); err != nil || v != "GET K1{d}" {
		t.Fatalf("unexpected response %v %v", v, err)
	}
}

func TestClusterClient_Refresh_MissingSlotsForReplicas_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	var refresh int64
	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				if atomic.AddInt64(&refresh, 1) == 1 {
					return NewResult(slicemsg('*', slotsMultiResp.val.values()[:1]), nil)
				}
				return slotsMultiResp
			},
		},
	}
	replicaNodeConn := &mockConn{
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return true
			},
			ReadNodeSelector: func(_ uint16, _ []NodeInfo) int {
				return 1
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" { // primary nodes
				return primaryNodeConn
			} else if dst == "127.0.3.1:1" { // replica nodes
				return replicaNodeConn
			}
			return &mockConn{}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	for _, resp := range client.DoMulti(context.Background(), client.B().Get().Key("K1{d}").Build()) {
		if v, err := resp.ToString(); err != nil || v != "GET K1{d}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	}
}

func TestClusterClient_Refresh_MissingSlotsForReplicas_DoMultiCache(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	var refresh int64
	primaryNodeConn := &mockConn{
		DoOverride: map[string]func(cmd Completed) RedisResult{
			"CLUSTER SLOTS": func(cmd Completed) RedisResult {
				if atomic.AddInt64(&refresh, 1) == 1 {
					return NewResult(slicemsg('*', slotsMultiResp.val.values()[:1]), nil)
				}
				return slotsMultiResp
			},
		},
	}
	replicaNodeConn := &mockConn{
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = NewResult(strmsg('+', strings.Join(cmd.Cmd.Commands(), " ")), nil)
			}
			return &redisresults{s: resps}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress: []string{"127.0.0.1:0"},
			SendToReplicas: func(cmd Completed) bool {
				return true
			},
			ReadNodeSelector: func(_ uint16, _ []NodeInfo) int {
				return 1
			},
		},
		func(dst string, opt *ClientOption) conn {
			if dst == "127.0.0.1:0" { // primary nodes
				return primaryNodeConn
			} else if dst == "127.0.3.1:1" { // replica nodes
				return replicaNodeConn
			}
			return &mockConn{}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	for _, resp := range client.DoMultiCache(context.Background(), CT(client.B().Get().Key("K1{d}").Cache(), time.Second)) {
		if v, err := resp.ToString(); err != nil || v != "GET K1{d}" {
			t.Fatalf("unexpected response %v %v", v, err)
		}
	}
}

func TestClusterRefreshAutoMaxDelay(t *testing.T) {
	tests := []struct {
		conns int
		want  time.Duration
	}{
		{conns: 1, want: time.Second},
		{conns: 99, want: time.Second},
		{conns: 100, want: time.Second},
		{conns: 550, want: 15500 * time.Millisecond},
		{conns: 1000, want: 30 * time.Second},
		{conns: 1200, want: 30 * time.Second},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d", tt.conns), func(t *testing.T) {
			if got := clusterRefreshAutoMaxDelay(tt.conns); got != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestClusterRefreshBatchDelayFromMaxDelay(t *testing.T) {
	tests := []struct {
		maxDelay time.Duration
		want     time.Duration
	}{
		{maxDelay: time.Second, want: 0},
		{maxDelay: 15500 * time.Millisecond, want: 50 * time.Millisecond},
		{maxDelay: 30 * time.Second, want: 100 * time.Millisecond},
		{maxDelay: 60 * time.Second, want: 100 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.maxDelay.String(), func(t *testing.T) {
			if got := clusterRefreshBatchDelayFromMaxDelay(tt.maxDelay); got != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestClusterRefreshStartDelayWithinBound(t *testing.T) {
	maxDelay := 30 * time.Second
	c := clusterClientWithConnCount(1000)
	for i := 0; i < 1000; i++ {
		d := c.clusterRefreshStartDelay()
		if d < 0 || d >= maxDelay {
			t.Fatalf("iteration %d: start delay %v out of [0, %v)", i, d, maxDelay)
		}
	}
}

func TestClusterRefreshStartDelayDistributesOverWindow(t *testing.T) {
	maxDelay := 30 * time.Second
	c := clusterClientWithConnCount(1000)
	const N = 10000
	var sum, min, max time.Duration
	min = maxDelay
	for i := 0; i < N; i++ {
		d := c.clusterRefreshStartDelay()
		sum += d
		if d < min {
			min = d
		}
		if d > max {
			max = d
		}
	}
	avg := sum / N
	expectedAvg := maxDelay / 2
	lo := time.Duration(float64(expectedAvg) * 0.9)
	hi := time.Duration(float64(expectedAvg) * 1.1)
	if avg < lo || avg > hi {
		t.Fatalf("avg %v outside expected [%v, %v]", avg, lo, hi)
	}
	if min > maxDelay/100 {
		t.Fatalf("min %v too high, expected near 0", min)
	}
	if max < maxDelay*9/10 {
		t.Fatalf("max %v too low, expected near %v", max, maxDelay)
	}
}

func clusterClientWithConnCount(n int) *clusterClient {
	conns := make(map[string]connrole, n)
	for i := 0; i < n; i++ {
		conns[fmt.Sprintf("%d", i)] = connrole{}
	}
	return &clusterClient{conns: conns, opt: &ClientOption{}}
}

func TestClusterClientRefreshClosesConnAddedWhileUnlocked(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	// A MOVED redirection can insert a conn into c.conns while _refresh has
	// released the read lock. _refresh must close it instead of just dropping it.
	const redirected = "127.0.0.9:9"

	var clientp atomic.Pointer[clusterClient]
	var once sync.Once
	closedCh := make(chan string, 8)

	client, err := newClusterClient(
		&ClientOption{
			InitAddress:         []string{"127.0.0.1:0"},
			SendToReplicas:      func(cmd Completed) bool { return false },
			EnableReplicaAZInfo: true,
		},
		func(dst string, opt *ClientOption) conn {
			return &mockConn{
				DoFn:   func(cmd Completed) RedisResult { return slotsResp },
				AddrFn: func() string { return dst },
				AZFn: func() string {
					// AZ() is called after _refresh released the read lock and
					// before it takes the write lock, so redirect here.
					if c := clientp.Load(); c != nil {
						once.Do(func() { c.redirectOrNew(redirected, nil, 0, RedirectMove) })
					}
					return "us-west-1a"
				},
				CloseFn: func() { closedCh <- dst },
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	defer client.Close()

	clientp.Store(client)

	if err := client.refresh(context.Background()); err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	client.mu.RLock()
	_, ok := client.conns[redirected]
	client.mu.RUnlock()
	if ok {
		t.Fatalf("%s should have been dropped from conns", redirected)
	}

	// removes are closed after a 5s delay
	timeout := time.After(10 * time.Second)
	for {
		select {
		case dst := <-closedCh:
			if dst == redirected {
				return
			}
		case <-timeout:
			t.Fatalf("%s was dropped from conns without being closed", redirected)
		}
	}
}

func TestClusterClientRefreshKeepsConnReplacedWhileUnlocked(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	// redirectOrNew can also replace the conn at an unchanged addr while _refresh
	// has released the read lock. It schedules the conn it replaced for closing,
	// so the replacement has to survive the refresh.
	const master = "127.0.0.1:0"

	var clientp atomic.Pointer[clusterClient]
	var replacement atomic.Value
	var once sync.Once

	client, err := newClusterClient(
		&ClientOption{
			InitAddress:         []string{master},
			SendToReplicas:      func(cmd Completed) bool { return false },
			EnableReplicaAZInfo: true,
		},
		func(dst string, opt *ClientOption) conn {
			return &mockConn{
				DoFn:   func(cmd Completed) RedisResult { return slotsResp },
				AddrFn: func() string { return dst },
				AZFn: func() string {
					if c := clientp.Load(); c != nil {
						once.Do(func() {
							replacement.Store(c.redirectOrNew(master, c._pick(0, false), 0, RedirectMove))
						})
					}
					return "us-west-1a"
				},
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	defer client.Close()

	clientp.Store(client)

	if err := client.refresh(context.Background()); err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	want, _ := replacement.Load().(conn)
	if want == nil {
		t.Fatal("redirectOrNew was not called")
	}

	client.mu.RLock()
	got := client.conns[master].conn
	slot := client.wslots[0]
	client.mu.RUnlock()

	if got != want {
		t.Fatalf("conns[%s] should hold the replacement conn", master)
	}
	if slot != want {
		t.Fatal("wslots should point at the replacement conn")
	}
}

var slotsRespWithExtraReplica = NewResult(slicemsg('*', []RedisMessage{
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 16383},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.0.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica
			strmsg('+', "127.0.1.1"),
			{typ: ':', intlen: 1},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica that only appears on the second refresh
			strmsg('+', "127.0.0.2"),
			{typ: ':', intlen: 2},
			strmsg('+', ""),
		}),
	}),
}), nil)

func TestClusterClientRefreshClosesConnConnectedByAZ(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	// For a node that only appears in the refreshed topology, _refresh carries a conn of
	// its own and AZ() connects it. If redirectOrNew installs another conn at that addr
	// while the lock is released, the connected one has to be closed, not just dropped.
	const added = "127.0.0.2:2"

	var clientp atomic.Pointer[clusterClient]
	var once sync.Once
	var extra atomic.Bool

	var mu sync.Mutex
	var madeForAdded []conn
	closed := make(map[conn]bool)

	client, err := newClusterClient(
		&ClientOption{
			InitAddress:         []string{"127.0.0.1:0"},
			SendToReplicas:      func(cmd Completed) bool { return false },
			EnableReplicaAZInfo: true,
		},
		func(dst string, opt *ClientOption) conn {
			m := &mockConn{AddrFn: func() string { return dst }}
			m.DoFn = func(cmd Completed) RedisResult {
				if extra.Load() {
					return slotsRespWithExtraReplica
				}
				return slotsResp
			}
			m.AZFn = func() string {
				if dst == added {
					if c := clientp.Load(); c != nil {
						once.Do(func() { c.redirectOrNew(added, nil, 0, RedirectMove) })
					}
				}
				return "us-west-1a"
			}
			m.CloseFn = func() {
				mu.Lock()
				closed[conn(m)] = true
				mu.Unlock()
			}
			if dst == added {
				mu.Lock()
				madeForAdded = append(madeForAdded, conn(m))
				mu.Unlock()
			}
			return m
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	defer client.Close()

	clientp.Store(client)
	extra.Store(true)

	if err := client.refresh(context.Background()); err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	mu.Lock()
	made := append([]conn(nil), madeForAdded...)
	mu.Unlock()
	if len(made) < 2 {
		t.Fatalf("expected _refresh and redirectOrNew to make a conn each for %s, got %d", added, len(made))
	}

	client.mu.RLock()
	got := client.conns[added].conn
	client.mu.RUnlock()
	if got != made[len(made)-1] {
		t.Fatalf("conns[%s] should hold the conn redirectOrNew installed", added)
	}

	// removes are closed after a 5s delay
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := closed[made[0]]
		mu.Unlock()
		if done {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the conn AZ() connected was dropped without being closed")
}

// Tests below cover the fix for valkey-io/valkey-go#59: DoMulti / DoMultiCache
// must re-pick unfinished commands against the current slot map between retry
// iterations. Before the fix, a network error on a removed replica caused an
// unbounded retry loop because retries.m re-buckets under the same dead conn.

func TestClusterDoMultiRepicksAfterReplicaRemoval(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	var primaryCalls, replicaCalls, initCalls int64

	initConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			atomic.AddInt64(&initCalls, 1)
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsResp
			}
			return RedisResult{}
		},
	}
	primaryConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsResp
			}
			return RedisResult{}
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			atomic.AddInt64(&primaryCalls, 1)
			out := make([]RedisResult, len(multi))
			for i := range multi {
				out[i] = NewResult(strmsg('+', "OK"), nil)
			}
			return &redisresults{s: out}
		},
	}
	replicaConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsResp
			}
			return RedisResult{}
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			atomic.AddInt64(&replicaCalls, 1)
			out := make([]RedisResult, len(multi))
			for i := range multi {
				out[i] = NewErrorResult(errors.New("read: connection reset by peer"))
			}
			return &redisresults{s: out}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress:    []string{":0"},
			SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() },
		},
		func(dst string, opt *ClientOption) conn {
			switch dst {
			case "127.0.0.1:0":
				return primaryConn
			case "127.0.1.1:1":
				return replicaConn
			}
			return initConn
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	defer client.Close()

	var handlerCalls int64
	client.retryHandler = &mockRetryHandler{
		RetryDelayFn: func(int, Completed, error) time.Duration { return time.Microsecond },
		WaitForRetryFn: func(ctx context.Context, d time.Duration) {
			atomic.AddInt64(&handlerCalls, 1)
			// Simulate lazyRefresh convergence: replica is now unreachable in
			// topology, so rslots for its slots now point at the primary.
			client.mu.Lock()
			for i := range client.rslots {
				if client.rslots[i] != nil {
					client.rslots[i] = []NodeInfo{{conn: primaryConn, Addr: "127.0.0.1:0"}}
				}
			}
			client.mu.Unlock()
		},
	}

	cmd := client.B().Get().Key("test").Build()
	resps := client.DoMulti(context.Background(), cmd)
	if len(resps) != 1 {
		t.Fatalf("unexpected response length %v", len(resps))
	}
	if v, err := resps[0].ToString(); err != nil || v != "OK" {
		t.Fatalf("unexpected response %v %v", v, err)
	}
	if got := atomic.LoadInt64(&replicaCalls); got != 1 {
		t.Fatalf("replica DoMulti calls = %d; want 1", got)
	}
	if got := atomic.LoadInt64(&primaryCalls); got != 1 {
		t.Fatalf("primary DoMulti calls = %d; want 1", got)
	}
	if got := atomic.LoadInt64(&handlerCalls); got != 1 {
		t.Fatalf("retry handler calls = %d; want 1", got)
	}
}

func TestClusterDoMultiPreservesAskingBucketing(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	var replicaCalls, primaryCalls, targetCalls int64
	var targetBatch []string
	var targetMu sync.Mutex

	primaryConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsResp
			}
			return RedisResult{}
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			atomic.AddInt64(&primaryCalls, 1)
			out := make([]RedisResult, len(multi))
			for i := range multi {
				out[i] = NewResult(strmsg('+', "primary-ok"), nil)
			}
			return &redisresults{s: out}
		},
	}
	replicaConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsResp
			}
			return RedisResult{}
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			atomic.AddInt64(&replicaCalls, 1)
			out := make([]RedisResult, len(multi))
			for i, cm := range multi {
				if cm.Commands()[0] == "GET" && cm.Commands()[1] == "{t}k1" {
					out[i] = NewResult(strmsg('-', "ASK 0 127.0.0.99:0"), nil)
				} else {
					out[i] = NewErrorResult(errors.New("read: connection reset by peer"))
				}
			}
			return &redisresults{s: out}
		},
	}
	targetConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult { return RedisResult{} },
		DoMultiFn: func(multi ...Completed) *redisresults {
			atomic.AddInt64(&targetCalls, 1)
			targetMu.Lock()
			for _, cm := range multi {
				targetBatch = append(targetBatch, strings.Join(cm.Commands(), " "))
			}
			targetMu.Unlock()
			out := make([]RedisResult, len(multi))
			for i := range multi {
				out[i] = NewResult(strmsg('+', "target-ok"), nil)
			}
			return &redisresults{s: out}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress:    []string{":0"},
			SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() },
		},
		func(dst string, opt *ClientOption) conn {
			switch dst {
			case "127.0.0.1:0":
				return primaryConn
			case "127.0.1.1:1":
				return replicaConn
			case "127.0.0.99:0":
				return targetConn
			}
			return &mockConn{
				DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						return slotsResp
					}
					return RedisResult{}
				},
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	defer client.Close()

	client.retryHandler = &mockRetryHandler{
		RetryDelayFn: func(int, Completed, error) time.Duration { return time.Microsecond },
		WaitForRetryFn: func(ctx context.Context, d time.Duration) {
			client.mu.Lock()
			for i := range client.rslots {
				if client.rslots[i] != nil {
					client.rslots[i] = []NodeInfo{{conn: primaryConn, Addr: "127.0.0.1:0"}}
				}
			}
			client.mu.Unlock()
		},
	}

	// Same hash tag keeps both keys in the same slot so they initially bucket
	// under the same replica conn.
	cmd1 := client.B().Get().Key("{t}k1").Build()
	cmd2 := client.B().Get().Key("{t}k2").Build()
	resps := client.DoMulti(context.Background(), cmd1, cmd2)
	if len(resps) != 2 {
		t.Fatalf("unexpected response length %v", len(resps))
	}
	if v, err := resps[0].ToString(); err != nil || v != "target-ok" {
		t.Fatalf("cmd1 unexpected response %v %v", v, err)
	}
	if v, err := resps[1].ToString(); err != nil || v != "primary-ok" {
		t.Fatalf("cmd2 unexpected response %v %v", v, err)
	}
	// The ASK bucket must reach the target conn correctly (its routing is not
	// touched by rebucketRetries). The net-error cmd must eventually reach
	// the fresh primary via _pick after rebucketRetries.
	if got := atomic.LoadInt64(&targetCalls); got != 1 {
		t.Fatalf("target DoMulti calls = %d; want 1 (ASK bucket must reach target once)", got)
	}
	if got := atomic.LoadInt64(&primaryCalls); got == 0 {
		t.Fatalf("primary DoMulti calls = 0; want > 0 (cmd2 must rebucket to fresh conn)")
	}
	if got := atomic.LoadInt64(&replicaCalls); got == 0 {
		t.Fatalf("replica DoMulti calls = 0; want > 0 (initial batch must reach replica)")
	}
	targetMu.Lock()
	defer targetMu.Unlock()
	if len(targetBatch) < 2 || targetBatch[0] != "ASKING" || targetBatch[1] != "GET {t}k1" {
		t.Fatalf("target batch = %v; want [ASKING GET {t}k1 ...]", targetBatch)
	}
}

func TestClusterDoMultiCacheRepicksAfterReplicaRemoval(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	var primaryCalls, replicaCalls int64

	primaryConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsResp
			}
			return RedisResult{}
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			atomic.AddInt64(&primaryCalls, 1)
			out := make([]RedisResult, len(multi))
			for i := range multi {
				out[i] = NewResult(strmsg('+', "OK"), nil)
			}
			return &redisresults{s: out}
		},
	}
	replicaConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsResp
			}
			return RedisResult{}
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			atomic.AddInt64(&replicaCalls, 1)
			out := make([]RedisResult, len(multi))
			for i := range multi {
				out[i] = NewErrorResult(errors.New("read: connection reset by peer"))
			}
			return &redisresults{s: out}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress:    []string{":0"},
			SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() },
		},
		func(dst string, opt *ClientOption) conn {
			switch dst {
			case "127.0.0.1:0":
				return primaryConn
			case "127.0.1.1:1":
				return replicaConn
			}
			return &mockConn{
				DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						return slotsResp
					}
					return RedisResult{}
				},
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	defer client.Close()

	client.retryHandler = &mockRetryHandler{
		RetryDelayFn: func(int, Completed, error) time.Duration { return time.Microsecond },
		WaitForRetryFn: func(ctx context.Context, d time.Duration) {
			client.mu.Lock()
			for i := range client.rslots {
				if client.rslots[i] != nil {
					client.rslots[i] = []NodeInfo{{conn: primaryConn, Addr: "127.0.0.1:0"}}
				}
			}
			client.mu.Unlock()
		},
	}

	cmd := client.B().Get().Key("test").Cache()
	resps := client.DoMultiCache(context.Background(), CT(cmd, time.Second))
	if len(resps) != 1 {
		t.Fatalf("unexpected response length %v", len(resps))
	}
	if v, err := resps[0].ToString(); err != nil || v != "OK" {
		t.Fatalf("unexpected response %v %v", v, err)
	}
	if got := atomic.LoadInt64(&replicaCalls); got != 1 {
		t.Fatalf("replica DoMultiCache calls = %d; want 1", got)
	}
	if got := atomic.LoadInt64(&primaryCalls); got != 1 {
		t.Fatalf("primary DoMultiCache calls = %d; want 1", got)
	}
}

// TestClusterDoMultiTransactionNeverGoesToReplica guards against a tempting
// but wrong simplification: picking a retrying command's new conn with
// c._pick(cm.Slot(), c.toReplica(cm)) directly in doresultfn, using the
// failing command's own replica-routing flag, instead of keeping the conn
// the transaction was already on. _pickMulti always sends a batch
// containing MULTI/EXEC to the primary (wslots), never a replica, because a
// transaction cannot reliably run on a replica. If a retryable read inside
// the transaction fails and is eligible for replica routing, re-picking the
// whole MULTI..EXEC span with that command's own toReplica flag would send
// the entire transaction to a replica on retry. doresultfn keeps nc == cc
// (the conn already in use) for RedirectRetry precisely to avoid this.
func TestClusterDoMultiTransactionNeverGoesToReplica(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	var primaryCalls, replicaCalls int64

	primaryConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsResp
			}
			return RedisResult{}
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			n := atomic.AddInt64(&primaryCalls, 1)
			out := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				if n == 1 && strings.Join(cmd.Commands(), " ") == "GET {t}k" {
					out[i] = NewErrorResult(errors.New("read: connection reset by peer"))
				} else {
					out[i] = NewResult(strmsg('+', "OK"), nil)
				}
			}
			return &redisresults{s: out}
		},
	}
	replicaConn := &mockConn{
		DoFn: func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return slotsResp
			}
			return RedisResult{}
		},
		DoMultiFn: func(multi ...Completed) *redisresults {
			atomic.AddInt64(&replicaCalls, 1)
			out := make([]RedisResult, len(multi))
			for i := range multi {
				out[i] = NewResult(strmsg('+', "OK"), nil)
			}
			return &redisresults{s: out}
		},
	}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress:    []string{":0"},
			SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() },
		},
		func(dst string, opt *ClientOption) conn {
			switch dst {
			case "127.0.0.1:0":
				return primaryConn
			case "127.0.1.1:1":
				return replicaConn
			}
			return primaryConn
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	defer client.Close()

	multiCmd := client.B().Multi().Build()
	getCmd := client.B().Get().Key("{t}k").Build()
	execCmd := client.B().Exec().Build()

	resps := client.DoMulti(context.Background(), multiCmd, getCmd, execCmd)
	for i, resp := range resps {
		if v, err := resp.ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected response[%d] %v %v", i, v, err)
		}
	}
	if got := atomic.LoadInt64(&replicaCalls); got != 0 {
		t.Fatalf("replica DoMulti calls = %d; want 0, transaction must never be sent to a replica", got)
	}
	if got := atomic.LoadInt64(&primaryCalls); got != 2 {
		t.Fatalf("primary DoMulti calls = %d; want 2 (initial send + retry)", got)
	}
}

// TestClusterDoMultiTransactionStaysCoherent unit-tests rebucketRetries
// directly. The DoMulti retry envelope's Redirects branch pre-empts the
// RetryDelay branch whenever a transaction is detected in retries.m (see the
// retries.Redirects++ inside doresultfn's transaction insertion), so a
// natural DoMulti call with a transaction can never reach rebucketRetries.
// The guard we care about is: if rebucketRetries were ever handed a bucket
// containing a MULTI..EXEC span, the span moves as a single unit and never
// splits across two conns.
func TestClusterDoMultiTransactionStaysCoherent(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	oldConn := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}
	newConn := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}

	client := newRebucketTestClient(t)
	defer client.Close()

	// Simulate lazyRefresh convergence: every slot now routes to newConn.
	client.mu.Lock()
	for i := range client.wslots {
		client.wslots[i] = newConn
	}
	client.mu.Unlock()

	multiCmd := client.B().Multi().Build()
	setCmd := client.B().Set().Key("{t}k").Value("v").Build()
	execCmd := client.B().Exec().Build()
	hgetCmd := client.B().Hget().Key("{t}k").Field("f").Build()

	retries := connretryp.Get(1, 1)
	defer connretryp.Put(retries)
	nr := retryp.Get(0, 4)
	nr.cIndexes = append(nr.cIndexes, 0, 1, 2, 3)
	nr.commands = append(nr.commands, multiCmd, setCmd, execCmd, hgetCmd)
	retries.m[oldConn] = nr

	client.rebucketRetries(retries)

	if _, still := retries.m[oldConn]; still {
		t.Fatalf("oldConn bucket must be drained/removed after rebucket, got %+v", retries.m[oldConn])
	}
	moved := retries.m[newConn]
	if moved == nil {
		t.Fatalf("newConn bucket missing after rebucket")
	}
	if len(moved.commands) != 4 {
		t.Fatalf("expected 4 cmds on newConn bucket, got %d: %+v", len(moved.commands), moved.commands)
	}
	// MULTI, SET, EXEC must be present and contiguous in the moved bucket.
	mi, si, ei := -1, -1, -1
	for i, cm := range moved.commands {
		switch strings.Join(cm.Commands(), " ") {
		case "MULTI":
			mi = i
		case "SET {t}k v":
			si = i
		case "EXEC":
			ei = i
		}
	}
	if !(mi >= 0 && si == mi+1 && ei == si+1) {
		t.Fatalf("transaction span not contiguous MULTI/SET/EXEC in moved bucket: %+v", moved.commands)
	}
	// cIndexes must be preserved: MULTI kept its original batch index 0, SET 1, EXEC 2.
	if moved.cIndexes[mi] != 0 || moved.cIndexes[si] != 1 || moved.cIndexes[ei] != 2 {
		t.Fatalf("cIndexes not preserved for transaction span: %+v", moved.cIndexes)
	}
}

// newRebucketTestClient builds a cluster client whose slot map every test
// below can rewrite directly. Like TestClusterDoMultiTransactionStaysCoherent,
// these unit-test rebucketRetries / rebucketRetriesCache directly, since a
// natural DoMulti call with a transaction never reaches rebucketRetries.
func newRebucketTestClient(t *testing.T) *clusterClient {
	t.Helper()
	client, err := newClusterClient(
		&ClientOption{InitAddress: []string{":0"}},
		func(dst string, opt *ClientOption) conn {
			return &mockConn{
				DoFn: func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						return slotsResp
					}
					return RedisResult{}
				},
			}
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	return client
}

// TestClusterRebucketRetriesSpanStaysWhenSlotUnchanged covers the span branch
// where _pick returns the conn the span is already on, so it stays put.
func TestClusterRebucketRetriesSpanStaysWhenSlotUnchanged(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	client := newRebucketTestClient(t)
	defer client.Close()

	oldConn := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}
	// The span's slot still maps to oldConn: _pick(spanSlot, false) == oldConn.
	client.mu.Lock()
	for i := range client.wslots {
		client.wslots[i] = oldConn
	}
	client.mu.Unlock()

	retries := connretryp.Get(1, 1)
	defer connretryp.Put(retries)
	nr := retryp.Get(0, 3)
	nr.cIndexes = append(nr.cIndexes, 0, 1, 2)
	nr.commands = append(nr.commands, client.B().Multi().Build(), client.B().Set().Key("{t}k").Value("v").Build(), client.B().Exec().Build())
	retries.m[oldConn] = nr

	client.rebucketRetries(retries)

	kept := retries.m[oldConn]
	if kept == nil || len(kept.commands) != 3 {
		t.Fatalf("span should stay on oldConn intact, got %+v", retries.m)
	}
	if len(retries.m) != 1 {
		t.Fatalf("no new bucket expected, got %d buckets", len(retries.m))
	}
}

// TestClusterRebucketRetriesSpanStaysWhenSlotUnmapped covers the span branch
// where _pick returns nil (slot has no primary conn) and the span falls back
// to oldConn.
func TestClusterRebucketRetriesSpanStaysWhenSlotUnmapped(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	client := newRebucketTestClient(t)
	defer client.Close()

	oldConn := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}
	// Every slot is unmapped: _pick(spanSlot, false) == nil.
	client.mu.Lock()
	for i := range client.wslots {
		client.wslots[i] = nil
	}
	client.mu.Unlock()

	retries := connretryp.Get(1, 1)
	defer connretryp.Put(retries)
	nr := retryp.Get(0, 3)
	nr.cIndexes = append(nr.cIndexes, 0, 1, 2)
	nr.commands = append(nr.commands, client.B().Multi().Build(), client.B().Set().Key("{t}k").Value("v").Build(), client.B().Exec().Build())
	retries.m[oldConn] = nr

	client.rebucketRetries(retries)

	kept := retries.m[oldConn]
	if kept == nil || len(kept.commands) != 3 {
		t.Fatalf("span should stay on oldConn when slot is unmapped, got %+v", retries.m)
	}
	if len(retries.m) != 1 {
		t.Fatalf("no new bucket expected, got %d buckets", len(retries.m))
	}
}

// TestClusterRebucketRetriesPartialSpanWithoutExec covers the j == n fallback:
// a MULTI with no matching EXEC (a partial span) runs to the end of the bucket
// and still moves as a single unit.
func TestClusterRebucketRetriesPartialSpanWithoutExec(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	client := newRebucketTestClient(t)
	defer client.Close()

	oldConn := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}
	newConn := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}
	client.mu.Lock()
	for i := range client.wslots {
		client.wslots[i] = newConn
	}
	client.mu.Unlock()

	// MULTI + SET, no EXEC: the span has no matching EXEC and runs to the end.
	retries := connretryp.Get(1, 1)
	defer connretryp.Put(retries)
	nr := retryp.Get(0, 2)
	nr.cIndexes = append(nr.cIndexes, 0, 1)
	nr.commands = append(nr.commands, client.B().Multi().Build(), client.B().Set().Key("{t}k").Value("v").Build())
	retries.m[oldConn] = nr

	client.rebucketRetries(retries)

	if _, still := retries.m[oldConn]; still {
		t.Fatalf("oldConn bucket must be drained, got %+v", retries.m[oldConn])
	}
	moved := retries.m[newConn]
	if moved == nil || len(moved.commands) != 2 {
		t.Fatalf("partial span should move to newConn intact, got %+v", retries.m)
	}
	if strings.Join(moved.commands[0].Commands(), " ") != "MULTI" || moved.cIndexes[0] != 0 || moved.cIndexes[1] != 1 {
		t.Fatalf("partial span not preserved contiguously: %+v", moved.commands)
	}
}

// TestClusterRebucketRetriesAskOnlyBucket covers the len(nr.commands) == 0
// continue: a bucket that holds only ASK-redirected commands is skipped and
// left untouched.
func TestClusterRebucketRetriesAskOnlyBucket(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	client := newRebucketTestClient(t)
	defer client.Close()

	askConn := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}

	retries := connretryp.Get(1, 1)
	defer connretryp.Put(retries)
	nr := retryp.Get(0, 1)
	// Only ASK entries, no normal commands.
	nr.aIndexes = append(nr.aIndexes, 0)
	nr.cAskings = append(nr.cAskings, client.B().Get().Key("{t}k").Build())
	retries.m[askConn] = nr

	client.rebucketRetries(retries)

	kept := retries.m[askConn]
	if kept == nil || len(kept.cAskings) != 1 {
		t.Fatalf("ASK-only bucket must be left untouched, got %+v", retries.m)
	}
}

// TestClusterRebucketRetriesCacheAskOnlyBucket covers the same
// len(nr.commands) == 0 continue in the DoMultiCache path.
func TestClusterRebucketRetriesCacheAskOnlyBucket(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	client := newRebucketTestClient(t)
	defer client.Close()

	askConn := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}

	retries := connretrycachep.Get(1, 1)
	defer connretrycachep.Put(retries)
	nr := retrycachep.Get(0, 1)
	nr.aIndexes = append(nr.aIndexes, 0)
	nr.cAskings = append(nr.cAskings, CT(client.B().Get().Key("{t}k").Cache(), time.Second))
	retries.m[askConn] = nr

	client.rebucketRetriesCache(retries)

	kept := retries.m[askConn]
	if kept == nil || len(kept.cAskings) != 1 {
		t.Fatalf("ASK-only cache bucket must be left untouched, got %+v", retries.m)
	}
}

// TestClusterRebucketRetriesKeylessConsolidates verifies that several keyless
// commands in one bucket re-pick onto a single conn instead of fanning out
// across the arbitrary conns _pick(InitSlot) would otherwise return.
func TestClusterRebucketRetriesKeylessConsolidates(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	client := newRebucketTestClient(t)
	defer client.Close()

	// Three live conns to choose from; oldConn is not among them, so the
	// keyless commands must move. Without consolidation each could land on a
	// different one of the three.
	cA := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}
	cB := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}
	cC := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}
	client.mu.Lock()
	client.conns = map[string]connrole{"a": {conn: cA}, "b": {conn: cB}, "c": {conn: cC}}
	client.mu.Unlock()

	oldConn := &mockConn{DoFn: func(cmd Completed) RedisResult { return RedisResult{} }}
	retries := connretryp.Get(1, 1)
	defer connretryp.Put(retries)
	nr := retryp.Get(0, 3)
	nr.cIndexes = append(nr.cIndexes, 0, 1, 2)
	nr.commands = append(nr.commands, client.B().Ping().Build(), client.B().Ping().Build(), client.B().Ping().Build())
	retries.m[oldConn] = nr

	client.rebucketRetries(retries)

	if _, still := retries.m[oldConn]; still {
		t.Fatalf("oldConn bucket must be drained, got %+v", retries.m[oldConn])
	}
	if len(retries.m) != 1 {
		t.Fatalf("keyless commands must consolidate onto one conn, got %d buckets", len(retries.m))
	}
	for _, bucket := range retries.m {
		if len(bucket.commands) != 3 {
			t.Fatalf("expected all 3 keyless commands on one conn, got %d", len(bucket.commands))
		}
	}
}

// slotsRespFailedOver is slotsResp after a failover: the two nodes swap roles.
var slotsRespFailedOver = NewResult(slicemsg('*', []RedisMessage{
	slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0},
		{typ: ':', intlen: 16383},
		slicemsg('*', []RedisMessage{ // master
			strmsg('+', "127.0.1.1"),
			{typ: ':', intlen: 1},
			strmsg('+', ""),
		}),
		slicemsg('*', []RedisMessage{ // replica
			strmsg('+', "127.0.0.1"),
			{typ: ':', intlen: 0},
			strmsg('+', ""),
		}),
	}),
}), nil)

func TestClusterClientSendToReplicasConnsSurviveFailover(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	// Refresh reuses conns across topology changes, so after a failover the demoted primary is reached as a replica
	// over the conn it was dialed with as a primary. That conn must have issued READONLY, or the replica answers every
	// read with MOVED and, since refresh keeps reusing it, the client never recovers. Conns that redirectOrNew dials
	// are reused the same way.
	const oldPrimary, oldReplica, redirected = "127.0.0.1:0", "127.0.1.1:1", "127.0.9.1:0"

	var failedOver atomic.Bool
	var mu sync.Mutex
	readonly := map[conn]bool{}

	client, err := newClusterClient(
		&ClientOption{
			InitAddress:    []string{oldPrimary},
			SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() },
		},
		func(dst string, opt *ClientOption) conn {
			m := &mockConn{
				DoFn: func(cmd Completed) RedisResult {
					if failedOver.Load() {
						return slotsRespFailedOver
					}
					return slotsResp
				},
				AddrFn: func() string { return dst },
			}
			mu.Lock()
			readonly[m] = opt.ReplicaOnly
			mu.Unlock()
			return m
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	defer client.Close()

	client.mu.RLock()
	demoted := client.conns[oldPrimary].conn
	promoted := client.conns[oldReplica].conn
	client.mu.RUnlock()

	failedOver.Store(true)
	if err := client.refresh(context.Background()); err != nil {
		t.Fatalf("unexpected err %v", err)
	}

	client.mu.RLock()
	write := client.wslots[0]
	reads := client.rslots[0]
	client.mu.RUnlock()
	if write != promoted {
		t.Fatal("writes should go to the promoted replica over its existing conn")
	}
	if len(reads) != 1 || reads[0].Addr != oldPrimary || reads[0].conn != demoted {
		t.Fatalf("reads should go to the demoted primary over its existing conn, got %v", reads)
	}

	redirect := client.redirectOrNew(redirected, nil, 0, RedirectMove)

	mu.Lock()
	defer mu.Unlock()
	if !readonly[demoted] {
		t.Fatal("the demoted primary's conn should have been dialed with READONLY")
	}
	if !readonly[redirect] {
		t.Fatal("a conn dialed by redirectOrNew should be dialed with READONLY")
	}
}

type testShardNode struct {
	endpoint string
	role     string
	health   string
	port     int64
}

func testShard(slotRanges [][2]int64, nodes ...testShardNode) RedisMessage {
	slots := make([]RedisMessage, 0, len(slotRanges)*2)
	for _, r := range slotRanges {
		slots = append(slots, RedisMessage{typ: typeInteger, intlen: r[0]}, RedisMessage{typ: typeInteger, intlen: r[1]})
	}
	shardNodes := make([]RedisMessage, 0, len(nodes))
	for _, n := range nodes {
		shardNodes = append(shardNodes, slicemsg(typeMap, []RedisMessage{
			strmsg(typeBlobString, "port"), {typ: typeInteger, intlen: n.port},
			strmsg(typeBlobString, "endpoint"), strmsg(typeBlobString, n.endpoint),
			strmsg(typeBlobString, "role"), strmsg(typeBlobString, n.role),
			strmsg(typeBlobString, "health"), strmsg(typeBlobString, n.health),
		}))
	}
	return slicemsg(typeMap, []RedisMessage{
		strmsg(typeBlobString, "slots"), slicemsg(typeArray, slots),
		strmsg(typeBlobString, "nodes"), slicemsg(typeArray, shardNodes),
	})
}

// noPrimaryCluster fakes a cluster whose CLUSTER SHARDS reply can be swapped mid-test.
type noPrimaryCluster struct {
	shards  atomic.Pointer[RedisResult]
	refresh atomic.Int32 // topology refreshes
	sent    sync.Map     // addr -> *atomic.Int32 of non-topology commands
}

func (f *noPrimaryCluster) set(shards ...RedisMessage) {
	r := NewResult(slicemsg(typeArray, shards), nil)
	f.shards.Store(&r)
}

func (f *noPrimaryCluster) sentTo(addr string) int32 {
	if v, ok := f.sent.Load(addr); ok {
		return v.(*atomic.Int32).Load()
	}
	return 0
}

func (f *noPrimaryCluster) client(t *testing.T, opt ClientOption) *clusterClient {
	t.Helper()
	opt.InitAddress = []string{"127.0.0.10:7010"}
	count := func(addr string, n int) {
		v, _ := f.sent.LoadOrStore(addr, new(atomic.Int32))
		v.(*atomic.Int32).Add(int32(n))
	}
	client, err := newClusterClient(&opt, func(dst string, _ *ClientOption) conn {
		return &mockConn{
			AddrFn:    func() string { return dst },
			VersionFn: func() int { return 8 },
			DoFn: func(cmd Completed) RedisResult {
				if cmd.Commands()[0] == "CLUSTER" {
					if dst == opt.InitAddress[0] { // every refresh probes the seed
						f.refresh.Add(1)
					}
					return *f.shards.Load()
				}
				count(dst, 1)
				return NewResult(strmsg('+', dst), nil)
			},
			DoCacheFn: func(Cacheable, time.Duration) RedisResult {
				count(dst, 1)
				return NewResult(strmsg('+', dst), nil)
			},
			DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
				count(dst, len(multi))
				resps := make([]RedisResult, len(multi))
				for i := range resps {
					resps[i] = NewResult(strmsg('+', dst), nil)
				}
				return &redisresults{s: resps}
			},
			DoMultiFn: func(multi ...Completed) *redisresults {
				count(dst, len(multi))
				resps := make([]RedisResult, len(multi))
				for i := range resps {
					resps[i] = NewResult(strmsg('+', dst), nil)
				}
				return &redisresults{s: resps}
			},
		}
	}, newRetryer(defaultRetryDelayFn))
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	t.Cleanup(client.Close)
	return client
}

func TestClusterClientShardWithoutPrimary(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	const (
		oldPrimary = "127.0.0.1:7001"
		newPrimary = "127.0.0.2:7002"
	)
	all := [][2]int64{{0, 16383}}
	// mid-failover: the old primary is down and the replica is not promoted yet
	noPrimary := testShard(all,
		testShardNode{endpoint: "127.0.0.1", role: "master", health: "fail", port: 7001},
		testShardNode{endpoint: "127.0.0.2", role: "replica", health: "online", port: 7002},
	)
	promoted := testShard(all,
		testShardNode{endpoint: "127.0.0.2", role: "master", health: "online", port: 7002},
	)
	ctx := context.Background()
	readOnly := func(cmd Completed) bool { return cmd.IsReadOnly() }

	t.Run("reads go to the online replica", func(t *testing.T) {
		for name, opt := range map[string]ClientOption{
			"ReplicaSelector":  {SendToReplicas: readOnly, DisableRetry: true},
			"ReadNodeSelector": {SendToReplicas: readOnly, DisableRetry: true, ReadNodeSelector: func(uint16, []NodeInfo) int { return 0 }},
		} {
			t.Run(name, func(t *testing.T) {
				f := &noPrimaryCluster{}
				f.set(noPrimary)
				c := f.client(t, opt)
				if v, err := c.Do(ctx, c.B().Get().Key("a").Build()).ToString(); err != nil || v != newPrimary {
					t.Fatalf("expected read from replica %s, got %v %v", newPrimary, v, err)
				}
				if err := c.Do(ctx, c.B().Set().Key("a").Value("1").Build()).Error(); err != ErrNoSlot {
					t.Fatalf("expected write to fail with ErrNoSlot, got %v", err)
				}
				if n := f.sentTo(newPrimary); n != 1 {
					t.Fatalf("expected only the read on the replica, got %d commands", n)
				}
			})
		}
	})

	operations := map[string]struct {
		do   func(context.Context, *clusterClient) error
		sent int32
	}{
		"Do": {do: func(ctx context.Context, c *clusterClient) error {
			return c.Do(ctx, c.B().Set().Key("a").Value("1").Build()).Error()
		}, sent: 1},
		"DoMulti": {do: func(ctx context.Context, c *clusterClient) error {
			for _, r := range c.DoMulti(ctx, c.B().Set().Key("a").Value("1").Build(), c.B().Set().Key("b").Value("1").Build()) {
				if err := r.Error(); err != nil {
					return err
				}
			}
			return nil
		}, sent: 2},
		"DoCache": {do: func(ctx context.Context, c *clusterClient) error {
			return c.DoCache(ctx, c.B().Get().Key("a").Cache(), time.Minute).Error()
		}, sent: 1},
		"DoMultiCache": {do: func(ctx context.Context, c *clusterClient) error {
			for _, r := range c.DoMultiCache(ctx,
				CT(c.B().Get().Key("a").Cache(), time.Minute), CT(c.B().Get().Key("b").Cache(), time.Minute)) {
				if err := r.Error(); err != nil {
					return err
				}
			}
			return nil
		}, sent: 2},
	}

	t.Run("waits end without sending commands", func(t *testing.T) {
		for name, op := range operations {
			t.Run(name, func(t *testing.T) {
				for _, tc := range []struct {
					name        string
					opt         ClientOption
					ctx         func() (context.Context, context.CancelFunc)
					advert      RedisMessage
					closeClient bool
					want        error
					minWait     time.Duration
					maxWait     time.Duration
				}{
					{name: "disabled with DisableRetry", opt: ClientOption{DisableRetry: true},
						advert: noPrimary, want: ErrNoSlot, maxWait: time.Second},
					{name: "unadvertised slot returns after one refresh",
						advert: testShard([][2]int64{{0, 8191}}, testShardNode{endpoint: "127.0.0.2", role: "master", health: "online", port: 7002}),
						want:   ErrNoSlot, maxWait: time.Second},
					{name: "mixed advertised and unadvertised slots return after one refresh",
						advert: testShard([][2]int64{{0, 8191}}, testShardNode{endpoint: "127.0.0.2", role: "replica", health: "online", port: 7002}),
						want:   ErrNoSlot, maxWait: time.Second},
					{name: "ctx deadline ends the wait",
						ctx:    func() (context.Context, context.CancelFunc) { return context.WithTimeout(ctx, 350*time.Millisecond) },
						advert: noPrimary, want: context.DeadlineExceeded, minWait: 350 * time.Millisecond, maxWait: time.Second},
					{name: "ctx cancel ends the wait",
						ctx: func() (context.Context, context.CancelFunc) {
							cctx, cancel := context.WithCancel(ctx)
							time.AfterFunc(150*time.Millisecond, cancel)
							return cctx, cancel
						},
						advert: noPrimary, want: context.Canceled, minWait: 100 * time.Millisecond, maxWait: time.Second},
					{name: "client close ends the wait", closeClient: true,
						advert: noPrimary, want: ErrClosing, minWait: 100 * time.Millisecond, maxWait: time.Second},
				} {
					t.Run(tc.name, func(t *testing.T) {
						f := &noPrimaryCluster{}
						f.set(tc.advert)
						c := f.client(t, tc.opt)
						start := time.Now()
						cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
						if tc.ctx != nil {
							cancel()
							cctx, cancel = tc.ctx()
						}
						defer cancel()
						if tc.closeClient {
							timer := time.AfterFunc(150*time.Millisecond, c.Close)
							defer timer.Stop()
						}
						before := f.refresh.Load()
						err := op.do(cctx, c)
						elapsed := time.Since(start)
						if err != tc.want {
							t.Fatalf("expected %v, got %v", tc.want, err)
						}
						if elapsed < tc.minWait || elapsed > tc.maxWait {
							t.Fatalf("expected to wait between %v and %v, waited %v", tc.minWait, tc.maxWait, elapsed)
						}
						if limit := int32(elapsed/noSlotRetryInterval) + 1; f.refresh.Load()-before > limit {
							t.Fatalf("expected at most %d refreshes, got %d", limit, f.refresh.Load()-before)
						}
						if f.sentTo(oldPrimary) != 0 || f.sentTo(newPrimary) != 0 {
							t.Fatalf("expected nothing sent, got old=%d new=%d", f.sentTo(oldPrimary), f.sentTo(newPrimary))
						}
					})
				}
			})
		}
	})

	t.Run("commands are sent once the primary appears", func(t *testing.T) {
		for name, op := range operations {
			t.Run(name, func(t *testing.T) {
				f := &noPrimaryCluster{}
				// The two keys are in separate ranges advertised by the same masterless shard.
				f.set(testShard([][2]int64{{0, 8191}, {12000, 16383}},
					testShardNode{endpoint: "127.0.0.2", role: "replica", health: "online", port: 7002}))
				c := f.client(t, ClientOption{})
				cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				timer := time.AfterFunc(250*time.Millisecond, func() { f.set(promoted) })
				defer timer.Stop()
				if err := op.do(cctx, c); err != nil {
					t.Fatalf("expected success after promotion, got %v", err)
				}
				if f.sentTo(oldPrimary) != 0 || f.sentTo(newPrimary) != op.sent {
					t.Fatalf("expected %d commands only on the new primary, got old=%d new=%d", op.sent, f.sentTo(oldPrimary), f.sentTo(newPrimary))
				}
			})
		}
	})
}

func TestClusterNoOnlineNodeFailsFast(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	operations := map[string]func(*clusterClient) error{
		"Do": func(c *clusterClient) error {
			return c.Do(context.Background(), c.B().Set().Key("a").Value("1").Build()).Error()
		},
		"DoMulti": func(c *clusterClient) error {
			return c.DoMulti(context.Background(), c.B().Set().Key("a").Value("1").Build())[0].Error()
		},
		"DoCache": func(c *clusterClient) error {
			return c.DoCache(context.Background(), c.B().Get().Key("a").Cache(), time.Minute).Error()
		},
		"DoMultiCache": func(c *clusterClient) error {
			return c.DoMultiCache(context.Background(), CT(c.B().Get().Key("a").Cache(), time.Minute))[0].Error()
		},
	}
	for _, health := range []string{"fail", "loading"} {
		t.Run(health, func(t *testing.T) {
			for name, do := range operations {
				t.Run(name, func(t *testing.T) {
					f := &noPrimaryCluster{}
					f.set(
						testShard([][2]int64{{0, 8191}}, testShardNode{endpoint: "127.0.0.10", role: "master", health: "online", port: 7010}),
						testShard([][2]int64{{8192, 16383}}, testShardNode{endpoint: "127.0.0.1", role: "master", health: health, port: 7001}),
					)
					c := f.client(t, ClientOption{ClusterOption: ClusterOption{PreferInitAddressRefresh: true}})
					defer c.Close()
					before := f.refresh.Load()
					done := make(chan error, 1)
					go func() { done <- do(c) }()
					select {
					case err := <-done:
						if err != ErrNoSlot {
							t.Fatalf("expected ErrNoSlot with no online node, got %v", err)
						}
					case <-time.After(time.Second):
						c.Close()
						<-done
						t.Fatal("request without a deadline kept waiting for a shard with no online node")
					}
					if n := f.refresh.Load() - before; n != 1 {
						t.Fatalf("expected one refresh before ErrNoSlot, got %d", n)
					}
					if f.sentTo("127.0.0.1:7001") != 0 || f.sentTo("127.0.0.10:7010") != 0 {
						t.Fatal("sent a command without a route to its shard")
					}
				})
			}
		})
	}
}

func TestClusterNoSlotRefreshReturnsError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}}))
	c := f.client(t, ClientOption{ClusterOption: ClusterOption{PreferInitAddressRefresh: true}})
	defer c.Close()
	want := errors.New("topology unavailable")
	failed := NewErrorResult(want)
	f.shards.Store(&failed)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.Do(ctx, c.B().Set().Key("a").Value("1").Build()).Error(); err != want {
		t.Fatalf("expected refresh error %v, got %v", want, err)
	}
}

func TestClusterWaitForPrimaryRepicksPublishedRoute(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	pickers := map[string]func(*clusterClient) bool{
		"single": func(c *clusterClient) bool {
			cmd := c.B().Set().Key("a").Value("1").Build()
			return c._pick(cmd.Slot(), false) != nil
		},
		"multi": func(c *clusterClient) bool {
			routes, _ := c._pickMulti([]Completed{c.B().Set().Key("a").Value("1").Build(), c.B().Ping().Build()})
			if routes == nil {
				return false
			}
			for _, re := range routes.m {
				retryp.Put(re)
			}
			connretryp.Put(routes)
			return true
		},
		"multi cache": func(c *clusterClient) bool {
			routes := c._pickMultiCache([]CacheableTTL{CT(c.B().Get().Key("a").Cache(), time.Minute)})
			if routes == nil {
				return false
			}
			for _, re := range routes.m {
				retrycachep.Put(re)
			}
			connretrycachep.Put(routes)
			return true
		},
	}
	for name, pick := range pickers {
		for _, publication := range []string{"refresh", "MOVED"} {
			t.Run(name+"/"+publication, func(t *testing.T) {
				f := &noPrimaryCluster{}
				f.set(testShard([][2]int64{{0, 16383}},
					testShardNode{endpoint: "127.0.0.2", role: "replica", health: "online", port: 7002}))
				c := f.client(t, ClientOption{})
				cmd := c.B().Set().Key("a").Value("1").Build()
				slot := cmd.Slot()
				if pick(c) {
					t.Fatal("expected the route lookup to miss before publication")
				}
				// Publish after the failed lookup, before the wait decision.
				if publication == "refresh" {
					f.set(testShard([][2]int64{{0, 16383}},
						testShardNode{endpoint: "127.0.0.2", role: "master", health: "online", port: 7002}))
					if err := c.refresh(context.Background()); err != nil {
						t.Fatal(err)
					}
				} else {
					c.redirectOrNew("127.0.0.3:7003", nil, slot, RedirectMove)
				}
				before, repicked := f.refresh.Load(), false
				if err := c.waitForPrimary(context.Background(), func() bool {
					repicked = pick(c)
					return repicked
				}, slot, cmds.InitSlot); err != nil || !repicked {
					t.Fatalf("discarded a published route after a stale miss: repicked=%t err=%v", repicked, err)
				}
				if n := f.refresh.Load() - before; n != 0 {
					t.Fatalf("refreshed %d times instead of using the published route", n)
				}
			})
		}
	}
}

func TestClusterWaitForPrimaryKeylessBatchHasNoRoute(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}},
		testShardNode{endpoint: "127.0.0.2", role: "replica", health: "online", port: 7002}))
	c := f.client(t, ClientOption{})
	for _, multi := range [][]Completed{nil, {c.B().Ping().Build()}} {
		var slots []uint16
		for _, cmd := range multi {
			slots = append(slots, cmd.Slot())
		}
		if err := c.waitForPrimary(context.Background(), func() bool {
			routes, _ := c._pickMulti(multi)
			return routes != nil
		}, slots...); err != ErrNoSlot {
			t.Fatalf("expected ErrNoSlot for keyless batch without a writable route, got %v", err)
		}
	}
}

// Tests for learning the new owner of a slot from MOVED replies.

// newMovedTestClient returns a client of the topology slotsMultiResp: slots 0-8192 on 127.0.0.1:0 with the replica
// 127.0.1.1:1, and slots 8193-16383 on 127.0.2.1:0 with the replica 127.0.3.1:1. conns gives the connection of each
// address; other addresses get one shared connection. With sendToReplicas, read-only commands go to replicas.
func newMovedTestClient(t *testing.T, conns map[string]*mockConn, sendToReplicas bool) *clusterClient {
	t.Helper()
	release := make(chan struct{})
	var refreshed int32
	topology := func(cmd Completed) RedisResult {
		// the first refresh builds the slot map; later (lazy) refreshes are held until the test
		// is done so they cannot overwrite the slot map while the test inspects it.
		if atomic.AddInt32(&refreshed, 1) > 1 {
			<-release
		}
		return slotsMultiResp
	}
	other := &mockConn{DoOverride: map[string]func(cmd Completed) RedisResult{"CLUSTER SLOTS": topology}}
	for _, n := range conns {
		n.DoOverride = other.DoOverride
	}
	opt := &ClientOption{InitAddress: []string{"127.0.0.1:0"}}
	if sendToReplicas {
		opt.SendToReplicas = func(cmd Completed) bool { return cmd.IsReadOnly() }
	}
	client, err := newClusterClient(
		opt,
		func(dst string, opt *ClientOption) conn {
			if n, ok := conns[dst]; ok {
				return n
			}
			return other
		},
		newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	t.Cleanup(func() {
		close(release)
		client.Close()
	})
	return client
}

// TestClusterClientRedirectToExistingConn checks slot learning when the connection to the node a redirect names
// already exists: MOVED routes the slot there, except with ReplicaOnly, and ASK never changes the route. It also
// checks the other two ways MOVED is followed: to a new connection, and to a reconnection to the same address.
func TestClusterClientRedirectToExistingConn(t *testing.T) {
	t.Run("MOVED", func(t *testing.T) {
		var ownerCalls, targetCalls int32
		owner := &mockConn{DoFn: func(cmd Completed) RedisResult {
			atomic.AddInt32(&ownerCalls, 1)
			return NewResult(strmsg('-', "MOVED 5061 127.0.2.1:0"), nil)
		}}
		target := &mockConn{DoFn: func(cmd Completed) RedisResult {
			atomic.AddInt32(&targetCalls, 1)
			return NewResult(strmsg('+', "OK"), nil)
		}}
		client := newMovedTestClient(t, map[string]*mockConn{"127.0.0.1:0": owner, "127.0.2.1:0": target}, false)

		get := client.B().Get().Key("bar").Build()
		if get.Slot() != 5061 {
			t.Fatalf("test key must hash to slot 5061, got %d", get.Slot())
		}
		if client._pick(5061, false) != owner {
			t.Fatal("slot 5061 should start on 127.0.0.1:0")
		}

		// the first command is redirected; the conn to the new owner already exists
		if v, err := client.Do(context.Background(), get).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected %v %v", v, err)
		}
		if client._pick(5061, false) != target {
			t.Fatal("MOVED to an existing conn should update the slot owner")
		}
		if client._pick(5062, false) != owner {
			t.Fatal("other slots must keep their owner")
		}
		if n := client.sc.suppressing(); n != 1 {
			t.Fatalf("MOVED should schedule a topology refresh, got %d pending", n)
		}

		// the following commands go to the new owner directly
		for i := 0; i < 10; i++ {
			if v, err := client.Do(context.Background(), client.B().Get().Key("bar").Build()).ToString(); err != nil || v != "OK" {
				t.Fatalf("unexpected %v %v", v, err)
			}
		}
		if n := atomic.LoadInt32(&ownerCalls); n != 1 {
			t.Fatalf("old owner should be asked once, got %d", n)
		}
		if n := atomic.LoadInt32(&targetCalls); n != 11 {
			t.Fatalf("new owner should serve all 11 commands, got %d", n)
		}

		// with ReplicaOnly the slot map points to replicas, so MOVED, which names the primary, must not replace them
		client.opt.ReplicaOnly = true
		client.mu.Lock()
		client.wslots[5061] = owner
		client.mu.Unlock()
		if v, err := client.Do(context.Background(), client.B().Get().Key("bar").Build()).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected %v %v", v, err)
		}
		if client._pick(5061, false) != owner {
			t.Fatal("with ReplicaOnly, MOVED must not replace the replica route of the slot")
		}
	})

	t.Run("ASK", func(t *testing.T) {
		owner := &mockConn{DoFn: func(cmd Completed) RedisResult {
			return NewResult(strmsg('-', "ASK 5061 127.0.2.1:0"), nil)
		}}
		target := &mockConn{DoMultiFn: func(multi ...Completed) *redisresults {
			return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil), NewResult(strmsg('+', "OK"), nil)}}
		}}
		client := newMovedTestClient(t, map[string]*mockConn{"127.0.0.1:0": owner, "127.0.2.1:0": target}, false)

		if v, err := client.Do(context.Background(), client.B().Get().Key("bar").Build()).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected %v %v", v, err)
		}
		if client._pick(5061, false) != owner {
			t.Fatal("ASK is temporary and must not change the slot owner")
		}
		// The slot map is still right during the migration, so ASK does not schedule a refresh, unlike MOVED.
		if n := client.sc.suppressing(); n != 0 {
			t.Fatalf("ASK should not schedule a topology refresh, got %d pending", n)
		}
	})

	// A MOVED that names the address of the node that answered it makes the client reconnect to that address, as a
	// failover behind the same hostname can require; the slot is routed to the new connection.
	t.Run("MOVED to the same address", func(t *testing.T) {
		var redirected atomic.Bool
		owner := &mockConn{DoFn: func(cmd Completed) RedisResult {
			if redirected.CompareAndSwap(false, true) {
				return NewResult(strmsg('-', "MOVED 5061 127.0.0.1:0"), nil)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}}
		conns := map[string]*mockConn{"127.0.0.1:0": owner}
		client := newMovedTestClient(t, conns, false)
		fresh := &mockConn{DoOverride: owner.DoOverride, DoFn: func(cmd Completed) RedisResult {
			return NewResult(strmsg('+', "OK"), nil)
		}}
		client.mu.Lock()
		conns["127.0.0.1:0"] = fresh // the next connection made to the address
		client.mu.Unlock()
		if v, err := client.Do(context.Background(), client.B().Get().Key("bar").Build()).ToString(); err != nil || v != "OK" {
			t.Fatalf("unexpected %v %v", v, err)
		}
		if client._pick(5061, false) != fresh {
			t.Fatal("the slot should route to the new connection to the address")
		}
	})

	// With SendToReplicas, reads go to the replica of the slot's shard, which redirects them after the handover.
	// MOVED routes both the writes and the reads of the slot to the new owner until the next refresh, whether the
	// connection to it exists already or is created by the redirect, and also when only the reads are behind.
	t.Run("MOVED with SendToReplicas", func(t *testing.T) {
		var movedTo atomic.Value
		movedTo.Store("127.0.2.1:0")
		var replicaCalls, targetCalls, freshCalls int32
		replica := &mockConn{DoFn: func(cmd Completed) RedisResult {
			atomic.AddInt32(&replicaCalls, 1)
			return NewResult(strmsg('-', "MOVED 5061 "+movedTo.Load().(string)), nil)
		}}
		serve := func(calls *int32) *mockConn {
			return &mockConn{DoFn: func(cmd Completed) RedisResult {
				atomic.AddInt32(calls, 1)
				return NewResult(strmsg('+', "OK"), nil)
			}}
		}
		owner, target, fresh := &mockConn{}, serve(&targetCalls), serve(&freshCalls)
		client := newMovedTestClient(t, map[string]*mockConn{
			"127.0.0.1:0": owner, "127.0.1.1:1": replica, "127.0.2.1:0": target, "127.0.4.1:0": fresh,
		}, true)
		if client._pick(5061, true) != replica || client._pick(5061, false) != owner {
			t.Fatal("slot 5061 should start with its reads on 127.0.1.1:1 and its writes on 127.0.0.1:0")
		}
		read := func() {
			t.Helper()
			for i := 0; i < 3; i++ {
				if v, err := client.Do(context.Background(), client.B().Get().Key("bar").Build()).ToString(); err != nil || v != "OK" {
					t.Fatalf("unexpected %v %v", v, err)
				}
			}
		}

		read() // the connection to the new owner exists
		if client._pick(5061, false) != target || client._pick(5061, true) != target {
			t.Fatal("MOVED should route the writes and the reads of the slot to the new owner")
		}
		if r, n := atomic.LoadInt32(&replicaCalls), atomic.LoadInt32(&targetCalls); r != 1 || n != 3 {
			t.Fatalf("the replica should redirect one read and the new owner serve all three, got %d and %d", r, n)
		}

		// a later handover to a primary the client is not connected to yet
		client.mu.Lock()
		client.wslots[5061], client.rslots[5061] = owner, nodes{{Addr: "127.0.1.1:1", conn: replica}}
		client.mu.Unlock()
		movedTo.Store("127.0.4.1:0")
		read()
		if client._pick(5061, false) != fresh || client._pick(5061, true) != fresh {
			t.Fatal("MOVED to a new connection should route the writes and the reads of the slot to it")
		}
		if r, n := atomic.LoadInt32(&replicaCalls), atomic.LoadInt32(&freshCalls); r != 2 || n != 3 {
			t.Fatalf("the replica should redirect one more read and the new owner serve all three, got %d and %d", r, n)
		}

		// the writes already go to the primary that MOVED names, but the reads still go to a replica that no longer
		// serves the slot, such as one moved to another shard
		client.mu.Lock()
		client.wslots[5061], client.rslots[5061] = target, nodes{{Addr: "127.0.1.1:1", conn: replica}}
		client.mu.Unlock()
		movedTo.Store("127.0.2.1:0")
		read()
		if client._pick(5061, false) != target || client._pick(5061, true) != target {
			t.Fatal("MOVED should route the reads of the slot to the node it names also when the writes already go there")
		}
		if r, n := atomic.LoadInt32(&replicaCalls), atomic.LoadInt32(&targetCalls); r != 3 || n != 6 {
			t.Fatalf("the replica should redirect one more read and the primary serve all three: got %d and %d calls in all, want 3 and 6", r, n)
		}
	})
}

// Tests for the delay of a lazy topology refresh, and for failovers with a mocked cluster.

// swNode is a node in a CLUSTER SHARDS reply built by swShardsReply.
type swNode struct {
	addr   string // host:port
	role   string // "master" or "replica"
	health string // "online", "fail", ...
}

// swShard is a shard in a CLUSTER SHARDS reply built by swShardsReply.
type swShard struct {
	nodes    []swNode
	from, to int64
}

func swPrimary(addr string) swNode { return swNode{addr: addr, role: "master", health: "online"} }
func swReplica(addr string) swNode { return swNode{addr: addr, role: "replica", health: "online"} }

func swShardsReply(shards ...swShard) RedisResult {
	reply := make([]RedisMessage, 0, len(shards))
	for _, s := range shards {
		members := make([]RedisMessage, 0, len(s.nodes))
		for _, n := range s.nodes {
			host, port, _ := net.SplitHostPort(n.addr)
			p, _ := strconv.ParseInt(port, 10, 64)
			members = append(members, slicemsg(typeMap, []RedisMessage{
				strmsg(typeBlobString, "id"), strmsg(typeBlobString, n.addr),
				strmsg(typeBlobString, "port"), {typ: typeInteger, intlen: p},
				strmsg(typeBlobString, "ip"), strmsg(typeBlobString, host),
				strmsg(typeBlobString, "endpoint"), strmsg(typeBlobString, host),
				strmsg(typeBlobString, "role"), strmsg(typeBlobString, n.role),
				strmsg(typeBlobString, "replication-offset"), {typ: typeInteger, intlen: 1},
				strmsg(typeBlobString, "health"), strmsg(typeBlobString, n.health),
			}))
		}
		reply = append(reply, slicemsg(typeMap, []RedisMessage{
			strmsg(typeBlobString, "slots"), slicemsg(typeArray, []RedisMessage{
				{typ: typeInteger, intlen: s.from}, {typ: typeInteger, intlen: s.to},
			}),
			strmsg(typeBlobString, "nodes"), slicemsg(typeArray, members),
		}))
	}
	return NewResult(slicemsg(typeArray, reply), nil)
}

// swKeysInSlots returns n keys whose slots are in [from, to].
func swKeysInSlots(n int, from, to uint16) []string {
	b := cmds.NewBuilder(cmds.InitSlot)
	keys := make([]string, 0, n)
	for i := 0; len(keys) < n; i++ {
		k := "key" + strconv.Itoa(i)
		if cmd := b.Get().Key(k).Build(); cmd.Slot() >= from && cmd.Slot() <= to {
			keys = append(keys, k)
		}
	}
	return keys
}

func swIsClusterShards(cmd Completed) bool {
	c := cmd.Commands()
	return len(c) == 2 && c[0] == "CLUSTER" && c[1] == "SHARDS"
}

const (
	swAddr1 = "10.0.0.1:6379" // primary of slots 0-8191
	swAddr2 = "10.0.0.2:6379" // primary of slots 8192-16383, fails
	swAddr3 = "10.0.0.3:6379" // replica of swAddr2, promoted in its place
)

var (
	swHealthy = []swShard{
		{from: 0, to: 8191, nodes: []swNode{swPrimary(swAddr1)}},
		{from: 8192, to: 16383, nodes: []swNode{swPrimary(swAddr2), swReplica(swAddr3)}},
	}
	// swFailingOver has no online primary for slots 8192-16383, so they have no node in the slot map.
	swFailingOver = []swShard{
		{from: 0, to: 8191, nodes: []swNode{swPrimary(swAddr1)}},
		{from: 8192, to: 16383, nodes: []swNode{{addr: swAddr2, role: "master", health: "fail"}, swReplica(swAddr3)}},
	}
)

// swCluster serves CLUSTER SHARDS from a topology that tests change, and answers other commands with the
// address of the node that served them, or with MOVED/CLUSTERDOWN when redirect is set and that node is not the
// online primary of the command's slot.
type swCluster struct {
	topology  RedisResult
	shards    []swShard
	refreshes int             // CLUSTER SHARDS received
	down      map[string]bool // commands to these nodes fail as if their connection could not be dialed
	moved     int             // MOVED replies sent
	unserved  int             // commands sent to a live node for a slot with no online primary
	redirect  bool            // when set, a node answers commands for slots it does not own with MOVED or CLUSTERDOWN
	mu        sync.Mutex
}

// setDown makes commands to addr fail as if the node had crashed.
func (m *swCluster) setDown(addr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down == nil {
		m.down = map[string]bool{}
	}
	m.down[addr] = true
}

func newSWCluster(shards []swShard) *swCluster {
	return &swCluster{topology: swShardsReply(shards...), shards: shards}
}

func (m *swCluster) setTopology(shards []swShard) {
	reply := swShardsReply(shards...)
	m.mu.Lock()
	m.topology = reply
	m.shards = shards
	m.mu.Unlock()
}

func (m *swCluster) movedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.moved
}

func (m *swCluster) unservedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.unserved
}

// swPrimaryOf returns the address of the online primary of slot in shards, or "".
func swPrimaryOf(shards []swShard, slot uint16) string {
	for _, s := range shards {
		if int64(slot) < s.from || int64(slot) > s.to {
			continue
		}
		for _, n := range s.nodes {
			if n.role == "master" && n.health == "online" {
				return n.addr
			}
		}
	}
	return ""
}

func (m *swCluster) refreshCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refreshes
}

func (m *swCluster) do(addr string, cmd Completed) RedisResult {
	if !swIsClusterShards(cmd) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.down[addr] {
			return NewErrorResult(&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")})
		}
		if m.redirect && cmd.Slot() != cmds.InitSlot {
			switch owner := swPrimaryOf(m.shards, cmd.Slot()); {
			case owner == "":
				m.unserved++
				return NewResult(strmsg(typeSimpleErr, "CLUSTERDOWN Hash slot not served"), nil)
			case owner != addr:
				m.moved++
				return NewResult(strmsg(typeSimpleErr, "MOVED "+strconv.Itoa(int(cmd.Slot()))+" "+owner), nil)
			}
		}
		return NewResult(strmsg(typeBlobString, addr), nil)
	}
	m.mu.Lock()
	m.refreshes++
	topology := m.topology
	m.mu.Unlock()
	return topology
}

func (m *swCluster) connFn(dst string, _ *ClientOption) conn {
	return &mockConn{
		AddrFn:    func() string { return dst },
		VersionFn: func() int { return 8 }, // CLUSTER SHARDS
		DoFn:      func(cmd Completed) RedisResult { return m.do(dst, cmd) },
		DoCacheFn: func(cmd Cacheable, _ time.Duration) RedisResult { return m.do(dst, Completed(cmd)) },
		DoMultiFn: func(multi ...Completed) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, cmd := range multi {
				resps[i] = m.do(dst, cmd)
			}
			return &redisresults{s: resps}
		},
		DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
			resps := make([]RedisResult, len(multi))
			for i, ct := range multi {
				resps[i] = m.do(dst, Completed(ct.Cmd))
			}
			return &redisresults{s: resps}
		},
	}
}

// newSWClient returns a client that refreshes from one discovery endpoint, like the clients this is for.
func newSWClient(t *testing.T, m *swCluster, opt ClusterOption) *clusterClient {
	t.Helper()
	opt.PreferInitAddressRefresh = true
	client, err := newClusterClient(
		&ClientOption{InitAddress: []string{"discovery:6379"}, ClusterOption: opt},
		m.connFn, newRetryer(defaultRetryDelayFn),
	)
	if err != nil {
		t.Fatalf("newClusterClient: %v", err)
	}
	t.Cleanup(client.Close)
	return client
}

// The random delay of a lazy refresh grows with the size of the cluster, and stays below ShardsRefreshInterval when
// that is set and shorter.
func TestClusterRefreshStartDelayShardsRefreshInterval(t *testing.T) {
	for _, tc := range []struct {
		nodes    int
		interval time.Duration
		bound    time.Duration
	}{
		{nodes: 6, bound: time.Second},
		{nodes: 6, interval: 100 * time.Millisecond, bound: 100 * time.Millisecond},
		{nodes: 6, interval: 10 * time.Second, bound: time.Second},
		{nodes: 225, interval: 3 * time.Second, bound: 3 * time.Second},
		{nodes: 1000, bound: 30 * time.Second},
		{nodes: 1000, interval: 2 * time.Second, bound: 2 * time.Second},
	} {
		c := clusterClientWithConnCount(tc.nodes)
		c.opt.ClusterOption.ShardsRefreshInterval = tc.interval
		var longest time.Duration
		for i := 0; i < 1000; i++ {
			d := c.clusterRefreshStartDelay()
			if d < 0 || d >= tc.bound {
				t.Fatalf("%d nodes, ShardsRefreshInterval %v: delay %v, want below %v", tc.nodes, tc.interval, d, tc.bound)
			}
			longest = max(longest, d)
		}
		if longest < tc.bound/2 {
			t.Errorf("%d nodes, ShardsRefreshInterval %v: the longest of 1000 delays was %v, want them spread up to %v",
				tc.nodes, tc.interval, longest, tc.bound)
		}
	}
}

// A ShardsRefreshInterval tick starts a lazy refresh whose random delay stays within the interval, so that the
// client refreshes about once per interval also in a large cluster, where the delay of a lazy refresh is up to 30s.
// A tick that comes while the previous refresh is still pending is dropped, so a refresh can take up to two
// intervals: the test asks for 3 refreshes in 8 intervals.
func TestClusterPeriodicRefreshFollowsInterval(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	const (
		every = 300 * time.Millisecond
		run   = 8 * every
	)
	large := append([]swShard(nil), swHealthy...)
	members := append([]swNode(nil), large[1].nodes...)
	for i := 0; i < 1000; i++ { // replicas, so that the client knows a cluster of 1000 nodes
		members = append(members, swReplica(fmt.Sprintf("10.0.1.%d:%d", i/250, 6379+i%250)))
	}
	large[1].nodes = members
	m := newSWCluster(large)
	client := newSWClient(t, m, ClusterOption{ShardsRefreshInterval: every})
	if d := client.clusterRefreshMaxDelay(); d != 30*time.Second {
		t.Fatalf("the client should know a cluster of 1000 nodes, with lazy refreshes delayed up to 30s, got %v", d)
	}
	time.Sleep(run)
	client.Close() // stops the ticks before the leak check
	if n := m.refreshCount() - 1; n < 3 {
		t.Fatalf("got %d periodic refreshes in %v, want about one per %v", n, run, every)
	}
	for client.sc.suppressing() != 0 {
		time.Sleep(time.Millisecond)
	}
}

// TestClusterFailoverScenarios runs Do, DoMulti, DoCache and DoMultiCache from concurrent goroutines through a
// crash, a crash with the promotion held, a planned failover and a slot migration. It checks that no command
// outlives its context, that the only errors are dial errors, ErrNoSlot and timeouts, that no command for a slot
// without an online primary reaches a live node, that the planned failover and the migration send MOVED replies,
// and that the commands sent after the cluster settles succeed.
func TestClusterFailoverScenarios(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	const (
		reqTimeout = 300 * time.Millisecond
		// How long after the last step every command must succeed: the errors schedule a lazy refresh, which starts
		// after a random delay of up to 1s in this small cluster, plus a margin for slow machines.
		settle = time.Second + 300*time.Millisecond
		// How long the requests go on after that, so that the late check has requests to check.
		observe = 800 * time.Millisecond
	)
	promoted := []swShard{
		{from: 0, to: 8191, nodes: []swNode{swPrimary(swAddr1)}},
		{from: 8192, to: 16383, nodes: []swNode{swPrimary(swAddr3), {addr: swAddr2, role: "replica", health: "fail"}}},
	}
	plannedOver := []swShard{
		{from: 0, to: 8191, nodes: []swNode{swPrimary(swAddr1)}},
		{from: 8192, to: 16383, nodes: []swNode{swPrimary(swAddr3), swReplica(swAddr2)}},
	}
	migrated := []swShard{ // slots 8192-8291 moved to a primary added to scale out
		{from: 0, to: 8191, nodes: []swNode{swPrimary(swAddr1)}},
		{from: 8192, to: 8291, nodes: []swNode{swPrimary("10.0.0.4:6379")}},
		{from: 8292, to: 16383, nodes: []swNode{swPrimary(swAddr2), swReplica(swAddr3)}},
	}
	type step struct {
		at time.Duration
		do func(m *swCluster)
	}
	scenarios := []struct {
		name  string
		steps []step
		moved bool // the clients get MOVED replies
	}{
		{name: "crash", steps: []step{
			{100 * time.Millisecond, func(m *swCluster) { m.setDown(swAddr2) }},
			{300 * time.Millisecond, func(m *swCluster) { m.setTopology(swFailingOver) }},
			{500 * time.Millisecond, func(m *swCluster) { m.setTopology(promoted) }},
		}},
		{name: "promotion held", steps: []step{
			{100 * time.Millisecond, func(m *swCluster) { m.setDown(swAddr2) }},
			{150 * time.Millisecond, func(m *swCluster) { m.setTopology(swFailingOver) }},
			{900 * time.Millisecond, func(m *swCluster) { m.setTopology(promoted) }},
		}},
		{name: "planned failover", moved: true, steps: []step{
			{100 * time.Millisecond, func(m *swCluster) { m.setTopology(plannedOver) }},
		}},
		{name: "migration", moved: true, steps: []step{
			{100 * time.Millisecond, func(m *swCluster) { m.setTopology(migrated) }},
		}},
	}
	affected := append(swKeysInSlots(15, 8292, 16383), swKeysInSlots(5, 8192, 8291)...) // 5 in the slots that migrate
	healthy := swKeysInSlots(5, 0, 8191)
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			m := newSWCluster(swHealthy)
			m.redirect = true
			client := newSWClient(t, m, ClusterOption{})
			start := time.Now()
			// The steps run in order from one goroutine, and the cluster counts as settled a fixed time after the last
			// one is done, so that a stalled scheduler can neither reorder the steps nor shorten the settle time.
			var settledAt atomic.Int64 // from start; 0 until the last step is done
			go func() {
				for _, st := range sc.steps {
					time.Sleep(st.at - time.Since(start))
					st.do(m)
				}
				settledAt.Store(int64(time.Since(start) + settle))
			}()
			settled := func(at time.Time) bool {
				s := settledAt.Load()
				return s > 0 && at.Sub(start) > time.Duration(s)
			}
			running := func() bool {
				s := settledAt.Load()
				return s == 0 || time.Since(start) < time.Duration(s)+observe
			}
			var (
				mu          sync.Mutex
				failures    = map[string]int{}
				late        []string
				afterSettle atomic.Int64 // requests started after the cluster settled
			)
			fail := func(what string, err error, began time.Time) {
				mu.Lock()
				defer mu.Unlock()
				key := what + ": " + err.Error()
				if settled(began) {
					late = append(late, fmt.Sprintf("%s at +%v", key, began.Sub(start).Round(time.Millisecond)))
				}
				failures[key]++
			}
			check := func(what string, began time.Time, errs ...error) {
				if took := time.Since(began); took > reqTimeout+100*time.Millisecond {
					t.Errorf("%s took %v, longer than its %v context", what, took, reqTimeout)
				}
				for _, err := range errs {
					if err == nil || IsRedisNil(err) {
						continue
					}
					var opErr *net.OpError
					switch {
					case errors.Is(err, ErrNoSlot), errors.Is(err, context.DeadlineExceeded), errors.As(err, &opErr):
					default:
						t.Errorf("%s: unexpected error %v", what, err)
					}
					fail(what, err, began)
				}
			}
			var wg sync.WaitGroup
			for g := 0; g < 20; g++ {
				wg.Add(1)
				go func(g int) {
					defer wg.Done()
					b := client.B()
					for i := 0; running(); i++ {
						k := affected[(g+i)%len(affected)]
						if i%7 == 6 {
							k = healthy[(g+i)%len(healthy)]
						}
						ctx, cancel := context.WithTimeout(context.Background(), reqTimeout)
						began := time.Now()
						if settled(began) {
							afterSettle.Add(1)
						}
						switch i % 5 {
						case 0:
							check("Do GET", began, client.Do(ctx, b.Get().Key(k).Build()).Error())
						case 1:
							check("Do SET", began, client.Do(ctx, b.Set().Key(k).Value("v").Build()).Error())
						case 2:
							rs := client.DoMulti(ctx, b.Get().Key(k).Build(), b.Get().Key(affected[(g+i+1)%len(affected)]).Build(), b.Set().Key(k).Value("v").Build())
							check("DoMulti", began, rs[0].Error(), rs[1].Error(), rs[2].Error())
						case 3:
							check("DoCache", began, client.DoCache(ctx, b.Get().Key(k).Cache(), time.Minute).Error())
						case 4:
							rs := client.DoMultiCache(ctx, CT(b.Get().Key(k).Cache(), time.Minute), CT(b.Get().Key(affected[(g+i+2)%len(affected)]).Cache(), time.Minute))
							check("DoMultiCache", began, rs[0].Error(), rs[1].Error())
						}
						cancel()
					}
				}(g)
			}
			wg.Wait()
			for _, l := range late {
				t.Errorf("failed after the cluster settled: %s", l)
			}
			if afterSettle.Load() == 0 {
				t.Error("no request started after the cluster settled, so nothing checked that requests succeed again")
			}
			if sc.moved && m.movedCount() == 0 {
				t.Error("no MOVED reply, so nothing checked that the clients follow and learn from them")
			}
			if n := m.unservedCount(); n != 0 {
				t.Errorf("sent %d commands to a live node for a slot without an online primary", n)
			}
			t.Logf("%d refreshes, %d MOVED replies, failures %v", m.refreshCount(), m.movedCount(), failures)
		})
	}
}

// A command redirected twice in a row, because the node it was sent to is two moves behind, follows both
// redirects.
func TestClusterClientMovedTwoHops(t *testing.T) {
	var calls [3]atomic.Int64
	serve := func(i int, reply string) *mockConn {
		return &mockConn{DoFn: func(cmd Completed) RedisResult {
			calls[i].Add(1)
			if reply == "" {
				return NewResult(strmsg('+', "OK"), nil)
			}
			return NewResult(strmsg('-', reply), nil)
		}}
	}
	// the slot map says 127.0.0.1:0, which says 127.0.2.1:0, which says 127.0.1.1:1
	client := newMovedTestClient(t, map[string]*mockConn{
		"127.0.0.1:0": serve(0, "MOVED 5061 127.0.2.1:0"),
		"127.0.2.1:0": serve(1, "MOVED 5061 127.0.1.1:1"),
		"127.0.1.1:1": serve(2, ""),
	}, false)
	// the lazy refresh is held until the test ends, so a command that waited for it would fail with the deadline
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if v, err := client.Do(ctx, client.B().Get().Key("bar").Build()).ToString(); err != nil || v != "OK" {
		t.Fatalf("got (%q, %v), want OK", v, err)
	}
	if calls[0].Load() != 1 || calls[1].Load() != 1 || calls[2].Load() != 1 {
		t.Fatalf("got calls %d/%d/%d, want one each", calls[0].Load(), calls[1].Load(), calls[2].Load())
	}
}

// MOVED replies for many slots can name a node that the client has no connection to yet, all at once. The first
// redirect connects to the node, and the others can find that connection only when they take the lock: they must
// still route their slots to it. The race is narrow, so the test runs it 200 times.
func TestClusterClientConcurrentMovedToNewNode(t *testing.T) {
	const n = 64
	b := cmds.NewBuilder(cmds.InitSlot)
	var keys []string
	seen := map[uint16]bool{}
	for i := 0; len(keys) < n; i++ {
		k := "key" + strconv.Itoa(i)
		if cmd := b.Get().Key(k).Build(); cmd.Slot() <= 8192 && !seen[cmd.Slot()] { // slots of 127.0.0.1:0
			seen[cmd.Slot()] = true
			keys = append(keys, k)
		}
	}
	for round := 0; round < 200; round++ {
		release := make(chan struct{})
		arrived := make(chan struct{}, n)
		owner := &mockConn{DoFn: func(cmd Completed) RedisResult {
			select {
			case arrived <- struct{}{}:
			default:
			}
			<-release // answer every command at once, so that their redirects race
			return NewResult(strmsg('-', "MOVED "+strconv.Itoa(int(cmd.Slot()))+" 127.0.4.1:0"), nil)
		}}
		target := &mockConn{DoFn: func(cmd Completed) RedisResult { return NewResult(strmsg('+', "OK"), nil) }}
		client := newMovedTestClient(t, map[string]*mockConn{"127.0.0.1:0": owner, "127.0.4.1:0": target}, false)
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for _, k := range keys {
			wg.Add(1)
			go func(k string) {
				defer wg.Done()
				if err := client.Do(ctx, client.B().Get().Key(k).Build()).Error(); err != nil {
					errs <- err
				}
			}(k)
		}
		abort := func() {
			cancel()
			close(release)
			client.Close()
			done := make(chan struct{})
			go func() {
				wg.Wait()
				close(done)
			}()
			wait := time.NewTimer(time.Second)
			select {
			case <-done:
				wait.Stop()
			case <-wait.C:
			}
		}
		timer := time.NewTimer(10 * time.Second)
		for i := 0; i < n; {
			select {
			case <-arrived:
				i++
			case err := <-errs:
				timer.Stop()
				abort()
				t.Fatalf("round %d: unexpected err %v", round, err)
			case <-timer.C:
				for i < n {
					select {
					case <-arrived:
						i++
					default:
						var firstErr error
						select {
						case firstErr = <-errs:
						default:
						}
						abort()
						if firstErr != nil {
							t.Fatalf("round %d: only %d of %d commands reached the old owner (err: %v)", round, i, n, firstErr)
						}
						t.Fatalf("round %d: only %d of %d commands reached the old owner", round, i, n)
					}
				}
			}
		}
		timer.Stop()
		close(release)
		wg.Wait()
		cancel()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: unexpected err %v", round, err)
		}
		for _, k := range keys {
			if cmd := client.B().Get().Key(k).Build(); client._pick(cmd.Slot(), false) != target {
				t.Fatalf("round %d: slot %d should route to the node named by MOVED", round, cmd.Slot())
			}
		}
	}
}

// A command can get MOVED from the node that its slot was routed to when it was sent, after another command or a
// refresh has routed the slot elsewhere. The client follows the late redirect, but keeps the newer route.
func TestClusterClientLateMovedKeepsNewerRoute(t *testing.T) {
	for _, reads := range []bool{false, true} {
		name := "write route"
		if reads {
			name = "read route"
		}
		t.Run(name, func(t *testing.T) {
			sent, reply := make(chan struct{}), make(chan struct{})
			late := &mockConn{DoFn: func(cmd Completed) RedisResult {
				close(sent)
				<-reply
				return NewResult(strmsg('-', "MOVED 5061 127.0.3.1:1"), nil) // what the node knew when it answered
			}}
			var namedCalls atomic.Int64
			named := &mockConn{DoFn: func(cmd Completed) RedisResult {
				namedCalls.Add(1)
				return NewResult(strmsg('+', "OK"), nil)
			}}
			newer := &mockConn{DoFn: func(cmd Completed) RedisResult { return NewResult(strmsg('+', "OK"), nil) }}
			from := "127.0.0.1:0" // the primary of slot 5061 or, when reads go to replicas, its replica
			if reads {
				from = "127.0.1.1:1"
			}
			client := newMovedTestClient(t, map[string]*mockConn{from: late, "127.0.3.1:1": named, "127.0.2.1:0": newer}, reads)
			done := make(chan RedisResult, 1)
			go func() { done <- client.Do(context.Background(), client.B().Get().Key("bar").Build()) }()
			<-sent // the command is at the node; meanwhile another command routes the slot to a newer node
			client.mu.Lock()
			client.wslots[5061] = newer
			if reads {
				client.rslots[5061] = nodes{{Addr: "127.0.2.1:0", conn: newer}}
			}
			client.mu.Unlock()
			close(reply)
			if v, err := (<-done).ToString(); err != nil || v != "OK" {
				t.Fatalf("unexpected %v %v", v, err)
			}
			if n := namedCalls.Load(); n != 1 {
				t.Fatalf("the late redirect should still be followed, got %d calls to the node it names", n)
			}
			if client._pick(5061, false) != newer || (reads && client._pick(5061, true) != newer) {
				t.Fatal("a late MOVED must not replace the newer route of the slot")
			}
		})
	}
}

// After Close, a redirect installs no connection, which Close could no longer close. The command goes back to the
// connection that sent the redirect, which fails with ErrClosing.
func TestClusterClientRedirectAfterClose(t *testing.T) {
	owner := &mockConn{}
	conns := map[string]*mockConn{"127.0.0.1:0": owner}
	client := newMovedTestClient(t, conns, false)
	client.Close()
	client.mu.Lock()
	conns["127.0.0.1:0"] = &mockConn{DoOverride: owner.DoOverride} // what a reconnection to the address would get
	client.mu.Unlock()
	if cc := client.redirectOrNew("127.0.4.1:0", owner, 5061, RedirectMove); cc != owner {
		t.Fatalf("MOVED to a new node: got %v, want the connection that sent the redirect", cc)
	}
	if cc := client.redirectOrNew("127.0.0.1:0", owner, 5061, RedirectMove); cc != owner {
		t.Fatalf("MOVED to the same address: got %v, want the connection that sent the redirect", cc)
	}
	client.mu.RLock()
	defer client.mu.RUnlock()
	if _, ok := client.conns["127.0.4.1:0"]; ok || client.conns["127.0.0.1:0"].conn != owner {
		t.Fatal("no connection may be installed after Close")
	}
	if client.wslots[5061] != owner {
		t.Fatal("the route of the slot should stay as it was")
	}
}

// With ReplicaOnly the slot map points to replicas, so a MOVED reply to SSUBSCRIBE, which names a primary, leaves the
// route to the topology refresh: the retry goes to the replica route of the slot again.
func TestClusterClientReceiveMovedReplicaOnly(t *testing.T) {
	var calls atomic.Int64
	replica := &mockConn{ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(PubSubMessage)) error {
		if calls.Add(1) == 1 {
			return NewResult(strmsg('-', "MOVED 5061 127.0.4.1:0"), nil).Error() // a primary the client has no connection to
		}
		return nil
	}}
	client := newMovedTestClient(t, map[string]*mockConn{"127.0.0.1:0": replica}, false)
	client.opt.ReplicaOnly = true
	client.mu.Lock()
	client.wslots[5061] = replica // the replica route of the slot
	client.mu.Unlock()
	if err := client.Receive(context.Background(), client.B().Ssubscribe().Channel("bar").Build(), func(PubSubMessage) {}); err != nil {
		t.Fatalf("unexpected err %v", err)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("the replica route was asked %d times, want 2: the retry should go to it again", n)
	}
	if client._pick(5061, false) != replica {
		t.Fatal("with ReplicaOnly, MOVED must not replace the replica route of the slot")
	}
}

// DisableRetry stops Receive from retrying after MOVED, but the client still learns the new owner of the slot, like
// Do, so that the next subscription goes there.
func TestClusterClientReceiveMovedDisableRetry(t *testing.T) {
	var ownerCalls, targetCalls atomic.Int64
	owner := &mockConn{ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(PubSubMessage)) error {
		ownerCalls.Add(1)
		return NewResult(strmsg('-', "MOVED 5061 127.0.2.1:0"), nil).Error()
	}}
	target := &mockConn{ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(PubSubMessage)) error {
		targetCalls.Add(1)
		return nil
	}}
	client := newMovedTestClient(t, map[string]*mockConn{"127.0.0.1:0": owner, "127.0.2.1:0": target}, false)
	client.retry = false // DisableRetry
	err := client.Receive(context.Background(), client.B().Ssubscribe().Channel("bar").Build(), func(PubSubMessage) {})
	if ve, ok := err.(*RedisError); !ok {
		t.Fatalf("got %v, want the MOVED reply: retries are disabled", err)
	} else if _, moved := ve.IsMoved(); !moved {
		t.Fatalf("got %v, want the MOVED reply: retries are disabled", err)
	}
	if client._pick(5061, false) != target {
		t.Fatal("the slot should route to the new owner named by MOVED, also without retries")
	}
	if err := client.Receive(context.Background(), client.B().Ssubscribe().Channel("bar").Build(), func(PubSubMessage) {}); err != nil {
		t.Fatalf("the next subscription failed: %v", err)
	}
	if o, n := ownerCalls.Load(), targetCalls.Load(); o != 1 || n != 1 {
		t.Fatalf("the old owner was asked %d times and the new one %d, want 1 and 1", o, n)
	}
}

// Transactions, scripts, multi-key commands, DoMultiCache and sharded pub/sub learn the new owner of the slot from
// MOVED too.
func TestClusterClientComplexCommandsLearnFromMoved(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	moved := NewResult(strmsg('-', "MOVED 5061 127.0.2.1:0"), nil)
	ok := NewResult(strmsg('+', "OK"), nil)
	execAbort := NewResult(strmsg('-', "EXECABORT Transaction discarded because of previous errors."), nil)
	newNodes := func() (owner, target *mockConn, ownerCalls *atomic.Int64) {
		ownerCalls = &atomic.Int64{}
		owner = &mockConn{
			DoFn: func(cmd Completed) RedisResult { ownerCalls.Add(1); return moved },
			DoMultiFn: func(multi ...Completed) *redisresults {
				ownerCalls.Add(1)
				resps := make([]RedisResult, len(multi))
				for i, cmd := range multi {
					switch {
					case isMulti(cmd):
						resps[i] = ok
					case isExec(cmd):
						resps[i] = execAbort // the commands queued after MULTI were redirected
					default:
						resps[i] = moved
					}
				}
				return &redisresults{s: resps}
			},
			DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
				ownerCalls.Add(1)
				resps := make([]RedisResult, len(multi))
				for i := range multi {
					resps[i] = moved
				}
				return &redisresults{s: resps}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(PubSubMessage)) error {
				ownerCalls.Add(1)
				return moved.Error()
			},
		}
		target = &mockConn{
			DoFn: func(cmd Completed) RedisResult { return ok },
			DoMultiFn: func(multi ...Completed) *redisresults {
				resps := make([]RedisResult, len(multi))
				for i := range multi {
					resps[i] = ok
				}
				return &redisresults{s: resps}
			},
			DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
				resps := make([]RedisResult, len(multi))
				for i := range multi {
					resps[i] = ok
				}
				return &redisresults{s: resps}
			},
			ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(PubSubMessage)) error { return nil },
		}
		return owner, target, ownerCalls
	}
	for _, tc := range []struct {
		send func(client *clusterClient) error
		name string
	}{
		{name: "transaction", send: func(client *clusterClient) error {
			b := client.B()
			for _, r := range client.DoMulti(context.Background(), b.Multi().Build(), b.Set().Key("bar").Value("v").Build(), b.Exec().Build()) {
				if err := r.Error(); err != nil {
					return err
				}
			}
			return nil
		}},
		{name: "script", send: func(client *clusterClient) error {
			return client.Do(context.Background(), client.B().Eval().Script("return 1").Numkeys(1).Key("bar").Build()).Error()
		}},
		{name: "multi-key in one slot", send: func(client *clusterClient) error {
			return client.Do(context.Background(), client.B().Mget().Key("{bar}a", "{bar}b").Build()).Error()
		}},
		{name: "DoMultiCache", send: func(client *clusterClient) error {
			return client.DoMultiCache(context.Background(), CT(client.B().Get().Key("bar").Cache(), time.Minute))[0].Error()
		}},
		{name: "sharded pub/sub", send: func(client *clusterClient) error {
			return client.Receive(context.Background(), client.B().Ssubscribe().Channel("bar").Build(), func(PubSubMessage) {})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner, target, ownerCalls := newNodes()
			client := newMovedTestClient(t, map[string]*mockConn{"127.0.0.1:0": owner, "127.0.2.1:0": target}, false)
			for i := 0; i < 3; i++ {
				if err := tc.send(client); err != nil {
					t.Fatalf("attempt %d: unexpected err %v", i, err)
				}
			}
			if n := ownerCalls.Load(); n != 1 {
				t.Fatalf("the old owner was asked %d times, want once: the slot should be learned from its MOVED", n)
			}
			if client._pick(5061, false) != target {
				t.Fatal("the slot should route to the new owner")
			}
		})
	}
}
