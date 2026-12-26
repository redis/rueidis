// Copyright (c) 2013 The github.com/go-redis/redis Authors.
// All rights reserved.
//
// Redistribution and use in source and binary forms, with or without
// modification, are permitted provided that the following conditions are
// met:
//
// * Redistributions of source code must retain the above copyright
// notice, this list of conditions and the following disclaimer.
// * Redistributions in binary form must reproduce the above
// copyright notice, this list of conditions and the following disclaimer
// in the documentation and/or other materials provided with the
// distribution.
//
// THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
// "AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
// LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
// A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
// OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
// SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
// LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
// DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
// THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
// (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
// OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.

package rueidiscompat

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/redis/rueidis"
	"github.com/redis/rueidis/mock"
	"go.uber.org/mock/gomock"
)

var _ = Describe("Commands", func() {
	It("Setter & Getter", func() {
		err := errors.New("any")
		{
			cmd := &Cmd{}
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
			_, e := cmd.Int()
			Expect(e).To(Equal(err))
			_, e = cmd.Int64()
			Expect(e).To(Equal(err))
			_, e = cmd.Uint64()
			Expect(e).To(Equal(err))
			_, e = cmd.Float32()
			Expect(e).To(Equal(err))
			_, e = cmd.Float64()
			Expect(e).To(Equal(err))
			_, e = cmd.Text()
			Expect(e).To(Equal(err))
			_, e = cmd.Bool()
			Expect(e).To(Equal(err))
			_, e = cmd.Slice()
			Expect(e).To(Equal(err))
			_, e = cmd.Int64Slice()
			Expect(e).To(Equal(err))
			_, e = cmd.Uint64Slice()
			Expect(e).To(Equal(err))
			_, e = cmd.Float32Slice()
			Expect(e).To(Equal(err))
			_, e = cmd.Float64Slice()
			Expect(e).To(Equal(err))
			_, e = cmd.BoolSlice()
			Expect(e).To(Equal(err))
			_, e = cmd.StringSlice()
			Expect(e).To(Equal(err))
		}
		{
			cmd := &Cmd{}
			cmd.SetVal(int64(1))
			Expect(cmd.Err()).To(BeNil())
			Expect(cmd.Val()).To(Equal(int64(1)))
			i, _ := cmd.Int()
			Expect(i).To(Equal(1))
			i64, _ := cmd.Int64()
			Expect(i64).To(Equal(int64(1)))
			u64, _ := cmd.Uint64()
			Expect(u64).To(Equal(uint64(1)))
			f32, _ := cmd.Float32()
			Expect(f32).To(Equal(float32(1)))
			f64, _ := cmd.Float64()
			Expect(f64).To(Equal(float64(1)))
			_, e := cmd.Text()
			Expect(e).NotTo(BeNil())
			b, _ := cmd.Bool()
			Expect(b).To(BeTrue())
			_, e = cmd.Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Int64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Uint64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float32Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.BoolSlice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.StringSlice()
			Expect(e).NotTo(BeNil())
		}
		{
			cmd := &Cmd{}
			cmd.SetVal("1")
			Expect(cmd.Err()).To(BeNil())
			i, _ := cmd.Int()
			Expect(i).To(Equal(1))
			i64, _ := cmd.Int64()
			Expect(i64).To(Equal(int64(1)))
			u64, _ := cmd.Uint64()
			Expect(u64).To(Equal(uint64(1)))
			f32, _ := cmd.Float32()
			Expect(f32).To(Equal(float32(1)))
			f64, _ := cmd.Float64()
			Expect(f64).To(Equal(float64(1)))
			t, _ := cmd.Text()
			Expect(t).To(Equal("1"))
			b, _ := cmd.Bool()
			Expect(b).To(BeTrue())
			_, e := cmd.Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Int64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Uint64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float32Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.BoolSlice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.StringSlice()
			Expect(e).NotTo(BeNil())
		}
		{
			cmd := &Cmd{}
			cmd.SetVal([]any{"1"})
			Expect(cmd.Err()).To(BeNil())
			_, e := cmd.Int()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Int64()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Uint64()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float32()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float64()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Text()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Bool()
			Expect(e).NotTo(BeNil())
			s, _ := cmd.Slice()
			Expect(s).To(Equal([]any{"1"}))
			si64, _ := cmd.Int64Slice()
			Expect(si64).To(Equal([]int64{1}))
			su64, _ := cmd.Uint64Slice()
			Expect(su64).To(Equal([]uint64{1}))
			sf32, _ := cmd.Float32Slice()
			Expect(sf32).To(Equal([]float32{1}))
			sf64, _ := cmd.Float64Slice()
			Expect(sf64).To(Equal([]float64{1}))
			bs, _ := cmd.BoolSlice()
			Expect(bs).To(Equal([]bool{true}))
			ss, _ := cmd.StringSlice()
			Expect(ss).To(Equal([]string{"1"}))
		}
		{
			cmd := &Cmd{}
			cmd.SetVal("Text")
			_, e := cmd.Int64()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Uint64()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float32()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float64()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Bool()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Int64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Uint64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float32Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.BoolSlice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.StringSlice()
			Expect(e).NotTo(BeNil())
		}
		{
			cmd := &Cmd{}
			cmd.SetVal([]any{1})
			_, e := cmd.StringSlice()
			Expect(e).NotTo(BeNil())
		}
		{
			cmd := &Cmd{}
			cmd.SetVal([]any{"Text"})
			_, e := cmd.Int64()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Uint64()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float32()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float64()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Bool()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Int64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Uint64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float32Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.Float64Slice()
			Expect(e).NotTo(BeNil())
			_, e = cmd.BoolSlice()
			Expect(e).NotTo(BeNil())
		}
		{
			cmd := &StringCmd{}
			cmd.SetVal("xxx")
			_, err := cmd.Float32()
			Expect(err).NotTo(BeNil())
			_, err = cmd.Float64()
			Expect(err).NotTo(BeNil())
		}
		{
			cmd := &StringCmd{}
			cmd.SetVal("1")
			Expect(cmd.Val()).To(Equal("1"))

			bs, _ := cmd.Bytes()
			Expect(bs).To(Equal([]byte("1")))

			bv, _ := cmd.Bool()
			Expect(bv).To(BeTrue())

			i, _ := cmd.Int()
			Expect(i).To(Equal(1))

			i64, _ := cmd.Int64()
			Expect(i64).To(Equal(int64(1)))

			u64, _ := cmd.Uint64()
			Expect(u64).To(Equal(uint64(1)))

			f32, _ := cmd.Float32()
			Expect(f32).To(Equal(float32(1)))

			f64, _ := cmd.Float64()
			Expect(f64).To(Equal(float64(1)))

			Expect(cmd.String()).To(Equal("1"))

			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))

			_, e := cmd.Bytes()
			Expect(e).To(Equal(err))

			_, e = cmd.Int()
			Expect(e).To(Equal(err))

			_, e = cmd.Int64()
			Expect(e).To(Equal(err))

			_, e = cmd.Uint64()
			Expect(e).To(Equal(err))

			_, e = cmd.Float32()
			Expect(e).To(Equal(err))

			_, e = cmd.Float64()
			Expect(e).To(Equal(err))

			_, e = cmd.Bool()
			Expect(e).To(Equal(err))

			_, e = cmd.Time()
			Expect(e).To(Equal(err))
		}
		{
			cmd := &BoolCmd{}
			cmd.SetVal(true)
			Expect(cmd.Val()).To(Equal(true))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &IntCmd{}
			cmd.SetVal(1)
			Expect(cmd.Val()).To(Equal(int64(1)))
			v, _ := cmd.Uint64()
			Expect(v).To(Equal(uint64(1)))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &DurationCmd{}
			cmd.SetVal(1)
			Expect(cmd.Val()).To(Equal(time.Duration(1)))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &StatusCmd{}
			cmd.SetVal("ok")
			Expect(cmd.Val()).To(Equal("ok"))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &SliceCmd{}
			cmd.SetVal([]any{1})
			Expect(cmd.Val()).To(Equal([]any{1}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &StringSliceCmd{}
			cmd.SetVal([]string{"1"})
			Expect(cmd.Val()).To(Equal([]string{"1"}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &IntSliceCmd{}
			cmd.SetVal([]int64{1})
			Expect(cmd.Val()).To(Equal([]int64{1}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &BoolSliceCmd{}
			cmd.SetVal([]bool{true})
			Expect(cmd.Val()).To(Equal([]bool{true}))
			ret, _ := cmd.Result()
			Expect(ret).To(Equal([]bool{true}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &FloatSliceCmd{}
			cmd.SetVal([]float64{1})
			Expect(cmd.Val()).To(Equal([]float64{1}))
			ret, _ := cmd.Result()
			Expect(ret).To(Equal([]float64{1}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &ScanCmd{}
			cmd.SetVal([]string{"1"}, 1)
			keys, cursor := cmd.Val()
			Expect(keys).To(Equal([]string{"1"}))
			Expect(cursor).To(Equal(uint64(1)))
			Expect(cmd.Err()).To(BeNil())
		}
		{
			cmd := &ScanCmd{err: errors.New("invalid error")}
			cmd.SetVal([]string{"1"}, 1)
			keys, cursor := cmd.Val()
			Expect(keys).To(Equal([]string{"1"}))
			Expect(cursor).To(Equal(uint64(1)))
			Expect(cmd.Err().Error()).To(Equal("invalid error"))
		}
		{
			cmd := &ZSliceCmd{}
			cmd.SetVal([]Z{{Score: 1}})
			Expect(cmd.Val()).To(Equal([]Z{{Score: 1}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &FloatCmd{}
			cmd.SetVal(1)
			Expect(cmd.Val()).To(Equal(float64(1)))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &StringStringMapCmd{}
			cmd.SetVal(map[string]string{"a": "b"})
			Expect(cmd.Val()).To(Equal(map[string]string{"a": "b"}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &StringStringStringMapCmd{}
			cmd.SetVal(map[string]map[string]string{"a": {"k": "v"}})
			Expect(cmd.Val()).To(Equal(map[string]map[string]string{"a": {"k": "v"}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &StringIntMapCmd{}
			cmd.SetVal(map[string]int64{"a": 1})
			Expect(cmd.Val()).To(Equal(map[string]int64{"a": 1}))
			m, _ := cmd.Result()
			Expect(m).To(Equal(map[string]int64{"a": 1}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &StringStructMapCmd{}
			cmd.SetVal(map[string]struct{}{"a": {}})
			Expect(cmd.Val()).To(Equal(map[string]struct{}{"a": {}}))
			m, _ := cmd.Result()
			Expect(m).To(Equal(map[string]struct{}{"a": {}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &XMessageSliceCmd{}
			cmd.SetVal([]XMessage{{ID: "a"}})
			Expect(cmd.Val()).To(Equal([]XMessage{{ID: "a"}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &XStreamSliceCmd{}
			cmd.SetVal([]XStream{{Stream: "a"}})
			Expect(cmd.Val()).To(Equal([]XStream{{Stream: "a"}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &XPendingCmd{}
			cmd.SetVal(XPending{Count: 1})
			Expect(cmd.Val()).To(Equal(XPending{Count: 1}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &XPendingExtCmd{}
			cmd.SetVal([]XPendingExt{{ID: "a"}})
			Expect(cmd.Val()).To(Equal([]XPendingExt{{ID: "a"}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &XInfoGroupsCmd{}
			cmd.SetVal([]XInfoGroup{{Name: "a"}})
			Expect(cmd.Val()).To(Equal([]XInfoGroup{{Name: "a"}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &XInfoStreamCmd{}
			cmd.SetVal(XInfoStream{Length: 1})
			Expect(cmd.Val()).To(Equal(XInfoStream{Length: 1}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &XInfoStreamFullCmd{}
			cmd.SetVal(XInfoStreamFull{Length: 1})
			Expect(cmd.Val()).To(Equal(XInfoStreamFull{Length: 1}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &XInfoConsumersCmd{}
			cmd.SetVal([]XInfoConsumer{{Name: "a"}})
			Expect(cmd.Val()).To(Equal([]XInfoConsumer{{Name: "a"}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &ZWithKeyCmd{}
			cmd.SetVal(ZWithKey{Key: "a"})
			Expect(cmd.Val()).To(Equal(ZWithKey{Key: "a"}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &TimeCmd{}
			cmd.SetVal(time.Time{})
			Expect(cmd.Val()).To(Equal(time.Time{}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &LatencyCmd{}
			cmd.SetVal([]Latency{{
				Name:   "command",
				Time:   time.Unix(100, 0),
				Latest: time.Millisecond,
				Max:    2 * time.Millisecond,
			}})
			Expect(cmd.Val()).To(Equal([]Latency{{
				Name:   "command",
				Time:   time.Unix(100, 0),
				Latest: time.Millisecond,
				Max:    2 * time.Millisecond,
			}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &ClusterSlotsCmd{}
			cmd.SetVal([]ClusterSlot{{Start: 1}})
			Expect(cmd.Val()).To(Equal([]ClusterSlot{{Start: 1}}))
			v, _ := cmd.Result()
			Expect(v).To(Equal([]ClusterSlot{{Start: 1}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &ClusterShardsCmd{}
			cmd.SetVal([]ClusterShard{{Slots: []SlotRange{{Start: 1}}}})
			Expect(cmd.Val()).To(Equal([]ClusterShard{{Slots: []SlotRange{{Start: 1}}}}))
			v, _ := cmd.Result()
			Expect(v).To(Equal([]ClusterShard{{Slots: []SlotRange{{Start: 1}}}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &GeoPosCmd{}
			cmd.SetVal([]*GeoPos{nil})
			Expect(cmd.Val()).To(Equal([]*GeoPos{nil}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &GeoLocationCmd{}
			cmd.SetVal([]GeoLocation{{Name: "a"}})
			Expect(cmd.Val()).To(Equal([]GeoLocation{{Name: "a"}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &CommandsInfoCmd{}
			cmd.SetVal(map[string]CommandInfo{"a": {}})
			Expect(cmd.Val()).To(Equal(map[string]CommandInfo{"a": {}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &XAutoClaimCmd{}
			cmd.SetVal([]XMessage{{ID: "1", Values: map[string]any{}}}, "0")
			v, s := cmd.Val()
			Expect(v).To(Equal([]XMessage{{ID: "1", Values: map[string]any{}}}))
			Expect(s).To(Equal("0"))
			Expect(cmd.Err()).To(BeNil())
		}
		{
			cmd := &XAutoClaimJustIDCmd{}
			cmd.SetVal([]string{"1"}, "0")
			v, s := cmd.Val()
			Expect(v).To(Equal([]string{"1"}))
			Expect(s).To(Equal("0"))
			Expect(cmd.Err()).To(BeNil())
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &KeyValueSliceCmd{}
			cmd.SetVal([]KeyValue{{Key: "1", Value: "2"}})
			v := cmd.Val()
			Expect(v).To(Equal([]KeyValue{{Key: "1", Value: "2"}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &KeyValuesCmd{}
			cmd.SetVal("k", []string{"1"})
			k, v := cmd.Val()
			Expect(k).To(Equal("k"))
			Expect(v).To(Equal([]string{"1"}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &ZSliceWithKeyCmd{}
			cmd.SetVal("k", []Z{{Member: "1", Score: 1}})
			k, v := cmd.Val()
			Expect(k).To(Equal("k"))
			Expect(v).To(Equal([]Z{{Member: "1", Score: 1}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &KeyFlagsCmd{}
			cmd.SetVal([]KeyFlags{{Key: "k", Flags: []string{"1", "2"}}})
			v := cmd.Val()
			Expect(v).To(Equal([]KeyFlags{{Key: "k", Flags: []string{"1", "2"}}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &RankWithScoreCmd{}
			cmd.SetVal(RankScore{Rank: 1, Score: 2})
			v := cmd.Val()
			Expect(v).To(Equal(RankScore{Rank: 1, Score: 2}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &FunctionListCmd{}
			cmd.SetVal([]Library{{Name: "a"}})
			v := cmd.Val()
			Expect(v).To(Equal([]Library{{Name: "a"}}))
			cmd.SetErr(err)
			Expect(cmd.Err()).To(Equal(err))
		}
		{
			cmd := &JSONCmd{}
			cmd.SetVal("a")
			Expect(cmd.Val()).To(Equal("a"))
			cmd.SetErr(err)
			v, err1 := cmd.Result()
			Expect(v).To(Equal("a"))
			Expect(err1).To(Equal(err))
			Expect(cmd.Err()).To(Equal(err))
		}
	})
})

var _ = Describe("RESP3 Cmd", func() {
	testCmd(true)
})

var _ = Describe("RESP2 Cmd", func() {
	testCmd(false)
})

func testCmd(resp3 bool) {
	var adapter Cmdable

	BeforeEach(func() {
		if resp3 {
			adapter = adapterresp3
		} else {
			adapter = adapterresp2
		}
		Expect(adapter.FlushAll(ctx).Err()).NotTo(HaveOccurred())
	})

	It("has val/err", func() {
		set := adapter.Set(ctx, "key", "hello", 0)
		Expect(set.Err()).NotTo(HaveOccurred())
		Expect(set.Val()).To(Equal("OK"))

		get := adapter.Get(ctx, "key")
		Expect(get.Err()).NotTo(HaveOccurred())
		Expect(get.Val()).To(Equal("hello"))

		Expect(set.Err()).NotTo(HaveOccurred())
		Expect(set.Val()).To(Equal("OK"))
	})

	It("has helpers", func() {
		set := adapter.Set(ctx, "key", "10", 0)
		Expect(set.Err()).NotTo(HaveOccurred())

		n, err := adapter.Get(ctx, "key").Int64()
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(Equal(int64(10)))

		un, err := adapter.Get(ctx, "key").Uint64()
		Expect(err).NotTo(HaveOccurred())
		Expect(un).To(Equal(uint64(10)))

		f, err := adapter.Get(ctx, "key").Float64()
		Expect(err).NotTo(HaveOccurred())
		Expect(f).To(Equal(float64(10)))
	})

	It("supports float32", func() {
		f := float32(66.97)

		err := adapter.Set(ctx, "float_key", f, 0).Err()
		Expect(err).NotTo(HaveOccurred())

		val, err := adapter.Get(ctx, "float_key").Float32()
		Expect(err).NotTo(HaveOccurred())
		Expect(val).To(Equal(f))
	})

	It("supports time.Time", func() {
		tm := time.Date(2019, 1, 1, 9, 45, 10, 222125, time.UTC)

		err := adapter.Set(ctx, "time_key", tm, 0).Err()
		Expect(err).NotTo(HaveOccurred())

		s, err := adapter.Get(ctx, "time_key").Result()
		Expect(err).NotTo(HaveOccurred())
		Expect(s).To(Equal("2019-01-01T09:45:10.000222125Z"))

		tm2, err := adapter.Get(ctx, "time_key").Time()
		Expect(err).NotTo(HaveOccurred())
		Expect(tm2).To(BeTemporally("==", tm))
	})

	It("allows to set custom error", func() {
		e := errors.New("custom error")
		cmd := Cmd{}
		cmd.SetErr(e)
		_, err := cmd.Result()
		Expect(err).To(Equal(e))
	})

	It("InfoMap", func() {
		cmd := adapter.InfoMap(ctx)
		Expect(cmd.Err()).NotTo(HaveOccurred())
	})

	It("parseInfoString", func() {
		txt := `#server
redis_version:6.2.5
used_memory:1024
#clients
connected_clients:10
`
		got := parseInfoString(txt)
		Expect(got).To(Equal(map[string]map[string]string{
			"server": {
				"redis_version": "6.2.5",
				"used_memory":   "1024",
			},
			"clients": {
				"connected_clients": "10",
			},
		}))
	})
}

func TestParseInfoString(t *testing.T) {
	txt := `#server
redis_version:6.2.5
used_memory:1024
#clients
connected_clients:10
`
	got := parseInfoString(txt)
	if got["server"]["redis_version"] != "6.2.5" || got["server"]["used_memory"] != "1024" {
		t.Fatalf("unexpected server section: %v", got["server"])
	}
	if got["clients"]["connected_clients"] != "10" {
		t.Fatalf("unexpected clients section: %v", got["clients"])
	}
}

func TestGeoSearchQueryArgs(t *testing.T) {
	tests := []struct {
		name     string
		query    GeoSearchQuery
		expected []string
	}{
		{
			name: "Radius with default unit",
			query: GeoSearchQuery{
				Radius: 5.0,
			},
			expected: []string{"FROMLONLAT", "0", "0", "BYRADIUS", "5", "KM"},
		},
		{
			name: "Radius with specified unit",
			query: GeoSearchQuery{
				Radius:     5.0,
				RadiusUnit: "M",
			},
			expected: []string{"FROMLONLAT", "0", "0", "BYRADIUS", "5", "M"},
		},
		{
			name: "Box with default unit",
			query: GeoSearchQuery{
				BoxWidth:  10.0,
				BoxHeight: 20.0,
			},
			expected: []string{"FROMLONLAT", "0", "0", "BYBOX", "10", "20", "KM"},
		},
		{
			name: "Box with specified unit",
			query: GeoSearchQuery{
				BoxWidth:  10.0,
				BoxHeight: 20.0,
				BoxUnit:   "M",
			},
			expected: []string{"FROMLONLAT", "0", "0", "BYBOX", "10", "20", "M"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.query.args()
			if len(result) != len(tt.expected) {
				t.Errorf("Expected %v args, got %v", len(tt.expected), len(result))
			}
			for i, v := range result {
				if v != tt.expected[i] {
					t.Errorf("Expected %v at position %d, got %v", tt.expected[i], i, v)
				}
			}
		})
	}
}

func TestSetErr(t *testing.T) {
	// Create a new XAutoClaimCmd instance
	cmd := &XAutoClaimCmd{}

	// Set an error using the SetErr method
	errMsg := "test error"
	cmd.SetErr(fmt.Errorf("%s", errMsg))

	// Check if the error is properly set in the command object
	if cmd.Err() == nil {
		t.Error("expected non-nil error, got nil")
	}

	// Check if the error message matches the expected error message
	if cmd.Err().Error() != errMsg {
		t.Errorf("expected error message: %s, got: %s", errMsg, cmd.Err().Error())
	}
}

func TestStringInvalid(t *testing.T) {
	agg := Invalid
	expected := ""
	if result := agg.String(); result != expected {
		t.Errorf("Invalid: expected %s, got %s", expected, result)
	}
}

func TestStringAvg(t *testing.T) {
	agg := Avg
	expected := "AVG"
	if result := agg.String(); result != expected {
		t.Errorf("Avg: expected %s, got %s", expected, result)
	}
}

func TestStringSum(t *testing.T) {
	agg := Sum
	expected := "SUM"
	if result := agg.String(); result != expected {
		t.Errorf("Sum: expected %s, got %s", expected, result)
	}
}

func TestStringMin(t *testing.T) {
	agg := Min
	expected := "MIN"
	if result := agg.String(); result != expected {
		t.Errorf("Min: expected %s, got %s", expected, result)
	}
}

func TestStringMax(t *testing.T) {
	agg := Max
	expected := "MAX"
	if result := agg.String(); result != expected {
		t.Errorf("MAX: expected %s, got %s", expected, result)
	}
}

func TestStringRange(t *testing.T) {
	agg := Range
	expected := "RANGE"
	if result := agg.String(); result != expected {
		t.Errorf("Range: expected %s, got %s", expected, result)
	}
}

func TestStringCount(t *testing.T) {
	agg := Count
	expected := "COUNT"
	if result := agg.String(); result != expected {
		t.Errorf("Count: expected %s, got %s", expected, result)
	}
}

func TestStringFirst(t *testing.T) {
	agg := First
	expected := "FIRST"
	if result := agg.String(); result != expected {
		t.Errorf("First: expected %s, got %s", expected, result)
	}
}

func TestStringLast(t *testing.T) {
	agg := Last
	expected := "LAST"
	if result := agg.String(); result != expected {
		t.Errorf("Last: expected %s, got %s", expected, result)
	}
}

func TestStringStdP(t *testing.T) {
	agg := StdP
	expected := "STD.P"
	if result := agg.String(); result != expected {
		t.Errorf("StdP: expected %s, got %s", expected, result)
	}
}

func TestStringStdS(t *testing.T) {
	agg := StdS
	expected := "STD.S"
	if result := agg.String(); result != expected {
		t.Errorf("StdS: expected %s, got %s", expected, result)
	}
}

func TestStringVarP(t *testing.T) {
	agg := VarP
	expected := "VAR.P"
	if result := agg.String(); result != expected {
		t.Errorf("VarP: expected %s, got %s", expected, result)
	}
}

func TestStringVarS(t *testing.T) {
	agg := VarS
	expected := "VAR.S"
	if result := agg.String(); result != expected {
		t.Errorf("VarS: expected %s, got %s", expected, result)
	}
}

func TestStringTwa(t *testing.T) {
	agg := Aggregator(100)
	expected := ""
	if result := agg.String(); result != expected {
		t.Errorf("Empty string: expected %s, got %s", expected, result)
	}
}

func TestStringDefault(t *testing.T) {
	agg := Twa
	expected := "TWA"
	if result := agg.String(); result != expected {
		t.Errorf("Twa: expected %s, got %s", expected, result)
	}
}

func TestFormatMs(t *testing.T) {
	// Test case 1: Duration greater than 0 and less than 1 millisecond
	dur1 := time.Microsecond / 2 // Half a microsecond
	expected1 := int64(1)
	if result1 := formatMs(dur1); result1 != expected1 {
		t.Errorf("Test case 1 failed: Expected %d, got %d", expected1, result1)
	}

	// Test case 2: Duration equal to 1 millisecond
	dur2 := time.Millisecond
	expected2 := int64(1)
	if result2 := formatMs(dur2); result2 != expected2 {
		t.Errorf("Test case 2 failed: Expected %d, got %d", expected2, result2)
	}
}

func TestCommandErrorHandling(t *testing.T) {
	mockRes := mock.ErrorResult(errors.New("initial error"))

	tests := []struct {
		name     string
		command  func() error
		expected string
	}{
		{
			name: "JSONSliceCmd",
			command: func() error {
				cmd := newJSONSliceCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "IntPointerSliceCmd",
			command: func() error {
				cmd := newIntPointerSliceCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "MapStringSliceInterfaceCmd",
			command: func() error {
				cmd := newMapStringSliceInterfaceCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "TSTimestampValueSliceCmd",
			command: func() error {
				cmd := newTSTimestampValueSliceCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "MapStringInterfaceCmd",
			command: func() error {
				cmd := newMapStringInterfaceCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "TSTimestampValueCmd",
			command: func() error {
				cmd := newTSTimestampValueCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "TDigestInfoCmd",
			command: func() error {
				cmd := newTDigestInfoCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "MapStringIntCmd",
			command: func() error {
				cmd := newMapStringIntCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "TopKInfoCmd",
			command: func() error {
				cmd := newTopKInfoCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "CMSInfoCmd",
			command: func() error {
				cmd := newCMSInfoCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "CFInfoCmd",
			command: func() error {
				cmd := newCFInfoCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "ScanDumpCmd",
			command: func() error {
				cmd := newScanDumpCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "BFInfoCmd",
			command: func() error {
				cmd := newBFInfoCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "MapStringInterfaceSliceCmd",
			command: func() error {
				cmd := newMapStringInterfaceSliceCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "FunctionListCmd",
			command: func() error {
				cmd := newFunctionListCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "CommandsInfoCmd",
			command: func() error {
				cmd := newCommandsInfoCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "GeoPosCmd",
			command: func() error {
				cmd := newGeoPosCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "ClusterShardsCmd",
			command: func() error {
				cmd := newClusterShardsCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "ClusterSlotsCmd",
			command: func() error {
				cmd := newClusterSlotsCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "TimeCmd",
			command: func() error {
				cmd := newTimeCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "LatencyCmd",
			command: func() error {
				cmd := newLatencyCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "XInfoConsumersCmd",
			command: func() error {
				cmd := newXInfoConsumersCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "XInfoStreamFullCmd",
			command: func() error {
				cmd := newXInfoStreamFullCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "XInfoStreamCmd",
			command: func() error {
				cmd := newXInfoStreamCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "XInfoGroupsCmd",
			command: func() error {
				cmd := newXInfoGroupsCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "XAutoClaimCmd",
			command: func() error {
				cmd := newXAutoClaimCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "XPendingExtCmd",
			command: func() error {
				cmd := newXPendingExtCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "XPendingCmd",
			command: func() error {
				cmd := newXPendingCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "StringStructMapCmd",
			command: func() error {
				cmd := newStringStructMapCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "ZSliceSingleCmd",
			command: func() error {
				cmd := newZSliceSingleCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
		{
			name: "ZSliceCmd",
			command: func() error {
				cmd := newZSliceCmd(mockRes)
				return cmd.Err()
			},
			expected: "initial error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.command()
			if err == nil || err.Error() != tt.expected {
				t.Errorf("Expected error %v, got %v", tt.expected, err)
			}
		})
	}
}

func TestClientInfoParsing(t *testing.T) {
	// Test case with the new fields
	testData := "id=123 addr=127.0.0.1:6379 fd=5 name= age=10 idle=5 flags=N db=0 sub=0 psub=0 multi=-1 qbuf=0 qbuf-free=32768 obl=0 oll=0 omem=0 events=r cmd=ping user=default redir=-1 resp=3 lib-name=redis-go lib-ver=8.0.0 tot-net-in=1024 tot-net-out=2048 tot-cmds=100"

	info, err := stringToClientInfo(testData)
	if err != nil {
		t.Fatalf("Failed to parse client info: %v", err)
	}

	// Verify the new fields are parsed correctly
	if info.TotalNetIn != 1024 {
		t.Errorf("Expected TotalNetIn to be 1024, got %d", info.TotalNetIn)
	}

	if info.TotalNetOut != 2048 {
		t.Errorf("Expected TotalNetOut to be 2048, got %d", info.TotalNetOut)
	}

	if info.TotalCmds != 100 {
		t.Errorf("Expected TotalCmds to be 100, got %d", info.TotalCmds)
	}

	// Verify other fields are still parsed correctly
	if info.ID != 123 {
		t.Errorf("Expected ID to be 123, got %d", info.ID)
	}

	if info.Addr != "127.0.0.1:6379" {
		t.Errorf("Expected Addr to be '127.0.0.1:6379', got '%s'", info.Addr)
	}
}

func TestStringCmdBool(t *testing.T) {
	t.Parallel()

	cmdErr := fmt.Errorf("injected")
	cmd := &StringCmd{}
	cmd.SetErr(cmdErr)
	b, err := cmd.Bool()
	if err != cmdErr || b != false {
		t.Fatalf("Bool() with SetErr = (%v, %v), want (false, cmdErr)", b, err)
	}

	tests := []struct {
		input string
		want  bool
		isErr bool
	}{
		{"0", false, false},
		{"1", true, false},
		{"false", false, false},
		{"true", true, false},
		{"", false, true},
		{"garbage", false, true},
	}
	for _, tt := range tests {
		c := &StringCmd{}
		c.SetVal(tt.input)
		got, err := c.Bool()
		if tt.isErr {
			if err == nil {
				t.Errorf("input %q: got (%v, nil), want error", tt.input, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("input %q: unexpected error: %v", tt.input, err)
			continue
		}
		if got != tt.want {
			t.Errorf("input %q: got %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestStringCmdFromInteger(t *testing.T) {
	t.Parallel()

	res := mock.Result(mock.RedisInt64(1))
	cmd := newStringCmd(res)
	if err := cmd.Err(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cmd.Val(); got != "1" {
		t.Fatalf("got %q, want %q", got, "1")
	}

	statusCmd := newStatusCmd(res)
	if err := statusCmd.Err(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := statusCmd.Val(); got != "1" {
		t.Fatalf("got %q, want %q", got, "1")
	}
}

func TestLatencyCmdFrom(t *testing.T) {
	t.Parallel()

	t.Run("success with 4 elements", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisArray(
				mock.RedisString("command"),
				mock.RedisInt64(1700000000),
				mock.RedisInt64(15),
				mock.RedisInt64(30),
			),
		))
		cmd := newLatencyCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		val := cmd.Val()
		if len(val) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(val))
		}
		expected := Latency{
			Name:   "command",
			Time:   time.Unix(1700000000, 0),
			Latest: 15 * time.Millisecond,
			Max:    30 * time.Millisecond,
		}
		if val[0] != expected {
			t.Fatalf("got %+v, want %+v", val[0], expected)
		}
	})

	t.Run("forward compatibility with extra fields", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisArray(
				mock.RedisString("command"),
				mock.RedisInt64(1700000000),
				mock.RedisInt64(15),
				mock.RedisInt64(30),
				mock.RedisString("extra_field"),
			),
		))
		cmd := newLatencyCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		val := cmd.Val()
		if len(val) != 1 || val[0].Name != "command" || val[0].Latest != 15*time.Millisecond || val[0].Max != 30*time.Millisecond {
			t.Fatalf("unexpected value: %+v", val)
		}
	})

	t.Run("empty array", func(t *testing.T) {
		res := mock.Result(mock.RedisArray())
		cmd := newLatencyCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cmd.Val()) != 0 {
			t.Fatalf("expected empty slice, got %+v", cmd.Val())
		}
	})

	t.Run("inner entry not an array", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(mock.RedisString("not_an_array")))
		cmd := newLatencyCmd(res)
		if cmd.Err() == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("fewer than 4 fields", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisArray(
				mock.RedisString("command"),
				mock.RedisInt64(1700000000),
				mock.RedisInt64(15),
			),
		))
		cmd := newLatencyCmd(res)
		if cmd.Err() == nil {
			t.Fatal("expected error, got nil")
		}
		if !strings.Contains(cmd.Err().Error(), "expected at least 4") {
			t.Fatalf("unexpected error message: %v", cmd.Err())
		}
	})

	t.Run("invalid name type", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisArray(
				mock.RedisInt64(123),
				mock.RedisInt64(1700000000),
				mock.RedisInt64(15),
				mock.RedisInt64(30),
			),
		))
		cmd := newLatencyCmd(res)
		if cmd.Err() == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("invalid timestamp type", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisArray(
				mock.RedisString("command"),
				mock.RedisString("not_an_int"),
				mock.RedisInt64(15),
				mock.RedisInt64(30),
			),
		))
		cmd := newLatencyCmd(res)
		if cmd.Err() == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("invalid latest type", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisArray(
				mock.RedisString("command"),
				mock.RedisInt64(1700000000),
				mock.RedisString("not_an_int"),
				mock.RedisInt64(30),
			),
		))
		cmd := newLatencyCmd(res)
		if cmd.Err() == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("invalid max type", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisArray(
				mock.RedisString("command"),
				mock.RedisInt64(1700000000),
				mock.RedisInt64(15),
				mock.RedisString("not_an_int"),
			),
		))
		cmd := newLatencyCmd(res)
		if cmd.Err() == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

func TestKeyValueSliceCmdFrom(t *testing.T) {
	t.Parallel()

	want := []KeyValue{{Key: "f1", Value: "v1"}, {Key: "f2", Value: "v2"}}

	t.Run("RESP3 array of pairs", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisArray(mock.RedisString("f1"), mock.RedisString("v1")),
			mock.RedisArray(mock.RedisString("f2"), mock.RedisString("v2")),
		))
		cmd := newKeyValueSliceCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cmd.Val(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("RESP2 flat array", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisString("f1"), mock.RedisString("v1"),
			mock.RedisString("f2"), mock.RedisString("v2"),
		))
		cmd := newKeyValueSliceCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cmd.Val(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("empty array", func(t *testing.T) {
		cmd := newKeyValueSliceCmd(mock.Result(mock.RedisArray()))
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cmd.Val()) != 0 {
			t.Fatalf("expected empty slice, got %+v", cmd.Val())
		}
	})

	t.Run("error", func(t *testing.T) {
		err := errors.New("any")
		cmd := newKeyValueSliceCmd(mock.ErrorResult(err))
		if cmd.Err() != err {
			t.Fatalf("got error %v, want %v", cmd.Err(), err)
		}
	})
}

func TestZSliceSingleCmdFrom(t *testing.T) {
	t.Parallel()

	want := []Z{{Member: "one", Score: 1}}

	t.Run("RESP3 member and score", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(mock.RedisString("one"), mock.RedisFloat64(1)))
		cmd := newZSliceSingleCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cmd.Val(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("RESP2 member and score", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(mock.RedisString("one"), mock.RedisString("1")))
		cmd := newZSliceSingleCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cmd.Val(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("empty array", func(t *testing.T) {
		cmd := newZSliceSingleCmd(mock.Result(mock.RedisArray()))
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cmd.Val()) != 0 {
			t.Fatalf("expected empty slice, got %+v", cmd.Val())
		}
	})

	t.Run("error", func(t *testing.T) {
		err := errors.New("any")
		cmd := newZSliceSingleCmd(mock.ErrorResult(err))
		if cmd.Err() != err {
			t.Fatalf("got error %v, want %v", cmd.Err(), err)
		}
	})
}

func TestStringCmdFromVerbatimString(t *testing.T) {
	t.Parallel()

	t.Run("txt", func(t *testing.T) {
		cmd := newStringCmd(mock.Result(mock.RedisVerbatimString("txt", "# Server\r\nredis_version:8.2.1\r\n")))
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got, want := cmd.Val(), "# Server\r\nredis_version:8.2.1\r\n"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("other format", func(t *testing.T) {
		cmd := newStringCmd(mock.Result(mock.RedisVerbatimString("mkd", "# Title")))
		if got, want := cmd.Val(), "# Title"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("empty", func(t *testing.T) {
		cmd := newStringCmd(mock.Result(mock.RedisVerbatimString("txt", "")))
		if got, want := cmd.Val(), ""; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("blob string", func(t *testing.T) {
		cmd := newStringCmd(mock.Result(mock.RedisBlobString("txt:hello")))
		if got, want := cmd.Val(), "txt:hello"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}

func TestCmdFromVerbatimString(t *testing.T) {
	t.Parallel()

	t.Run("txt", func(t *testing.T) {
		cmd := newCmd(mock.Result(mock.RedisVerbatimString("txt", "# Server\r\nredis_version:8.2.1\r\n")))
		got, err := cmd.Text()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if want := "# Server\r\nredis_version:8.2.1\r\n"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("nested", func(t *testing.T) {
		cmd := newCmd(mock.Result(mock.RedisArray(
			mock.RedisVerbatimString("txt", "a"),
			mock.RedisBlobString("txt:b"),
			mock.RedisMap(map[string]rueidis.RedisMessage{"k": mock.RedisVerbatimString("mkd", "c")}),
		)))
		if got, want := cmd.Val(), []any{"a", "txt:b", map[string]any{"k": "c"}}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})

	t.Run("map", func(t *testing.T) {
		cmd := newCmd(mock.Result(mock.RedisMap(map[string]rueidis.RedisMessage{
			"verbatim": mock.RedisVerbatimString("txt", "a"),
			"blob":     mock.RedisBlobString("txt:b"),
			"plain":    mock.RedisMap(map[string]rueidis.RedisMessage{"k": mock.RedisInt64(1)}),
		})))
		want := map[string]any{"verbatim": "a", "blob": "txt:b", "plain": map[string]any{"k": int64(1)}}
		if got := cmd.Val(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})
}

func TestTopKInfoCmdFrom(t *testing.T) {
	t.Parallel()

	want := TopKInfo{K: 3, Width: 8, Depth: 7, Decay: 0.9}

	t.Run("RESP3 map", func(t *testing.T) {
		res := mock.Result(mock.RedisMap(map[string]rueidis.RedisMessage{
			"k":     mock.RedisInt64(3),
			"width": mock.RedisInt64(8),
			"depth": mock.RedisInt64(7),
			"decay": mock.RedisFloat64(0.9),
		}))
		cmd := newTopKInfoCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cmd.Val(); got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("RESP2 flat array", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisString("k"), mock.RedisInt64(3),
			mock.RedisString("width"), mock.RedisInt64(8),
			mock.RedisString("depth"), mock.RedisInt64(7),
			mock.RedisString("decay"), mock.RedisString("0.9"),
		))
		cmd := newTopKInfoCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cmd.Val(); got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("odd-length array", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(
			mock.RedisString("k"), mock.RedisInt64(3), mock.RedisString("width"),
		))
		if err := newTopKInfoCmd(res).Err(); err == nil {
			t.Fatal("expected an error")
		}
	})

}

func TestClusterShardsCmdFrom(t *testing.T) {
	t.Parallel()

	want := []ClusterShard{{
		Slots: []SlotRange{{Start: 0, End: 5460}},
		Nodes: []Node{{ID: "n1", Endpoint: "127.0.0.1", IP: "127.0.0.1", Port: 30001, Role: "master", ReplicationOffset: 72156, Health: "online"}},
	}}

	t.Run("RESP3 maps", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(mock.RedisMap(map[string]rueidis.RedisMessage{
			"slots": mock.RedisArray(mock.RedisInt64(0), mock.RedisInt64(5460)),
			"nodes": mock.RedisArray(mock.RedisMap(map[string]rueidis.RedisMessage{
				"id":                 mock.RedisString("n1"),
				"port":               mock.RedisInt64(30001),
				"ip":                 mock.RedisString("127.0.0.1"),
				"endpoint":           mock.RedisString("127.0.0.1"),
				"role":               mock.RedisString("master"),
				"replication-offset": mock.RedisInt64(72156),
				"health":             mock.RedisString("online"),
			})),
		})))
		cmd := newClusterShardsCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cmd.Val(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("RESP2 flat arrays", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(mock.RedisArray(
			mock.RedisString("slots"), mock.RedisArray(mock.RedisInt64(0), mock.RedisInt64(5460)),
			mock.RedisString("nodes"), mock.RedisArray(mock.RedisArray(
				mock.RedisString("id"), mock.RedisString("n1"),
				mock.RedisString("port"), mock.RedisInt64(30001),
				mock.RedisString("ip"), mock.RedisString("127.0.0.1"),
				mock.RedisString("endpoint"), mock.RedisString("127.0.0.1"),
				mock.RedisString("role"), mock.RedisString("master"),
				mock.RedisString("replication-offset"), mock.RedisInt64(72156),
				mock.RedisString("health"), mock.RedisString("online"),
			)),
		)))
		cmd := newClusterShardsCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cmd.Val(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})
}

func TestMapStringSliceInterfaceCmdFrom(t *testing.T) {
	t.Parallel()

	t.Run("RESP3 map", func(t *testing.T) {
		res := mock.Result(mock.RedisMap(map[string]rueidis.RedisMessage{
			"a": mock.RedisArray(
				mock.RedisMap(map[string]rueidis.RedisMessage{"team": mock.RedisString("x")}),
				mock.RedisArray(mock.RedisArray(mock.RedisInt64(1), mock.RedisFloat64(2))),
			),
		}))
		cmd := newMapStringSliceInterfaceCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := map[string][]any{"a": {
			map[string]any{"team": "x"},
			[]any{[]any{int64(1), float64(2)}},
		}}
		if got := cmd.Val(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})

	t.Run("RESP2 arrays", func(t *testing.T) {
		// TS.MRANGE WITHLABELS: [[key, labels, samples], ...]
		res := mock.Result(mock.RedisArray(
			mock.RedisArray(
				mock.RedisString("a"),
				mock.RedisArray(mock.RedisArray(mock.RedisString("team"), mock.RedisString("x"))),
				mock.RedisArray(mock.RedisArray(mock.RedisInt64(1), mock.RedisString("2"))),
			),
			mock.RedisArray(mock.RedisString("b"), mock.RedisArray()),
		))
		cmd := newMapStringSliceInterfaceCmd(res)
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := map[string][]any{
			"a": {
				[]any{[]any{"team", "x"}},
				[]any{[]any{int64(1), "2"}},
			},
			"b": {[]any{}},
		}
		if got := cmd.Val(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})

	t.Run("RESP2 empty reply", func(t *testing.T) {
		cmd := newMapStringSliceInterfaceCmd(mock.Result(mock.RedisArray()))
		if err := cmd.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cmd.Val(); len(got) != 0 {
			t.Fatalf("got %#v, want an empty map", got)
		}
	})

	for name, entry := range map[string]rueidis.RedisMessage{
		"RESP2 entry without key": mock.RedisArray(),
		"RESP2 entry not array":   mock.RedisString("a"),
		"RESP2 non-string key":    mock.RedisArray(mock.RedisInt64(1), mock.RedisArray()),
		"RESP2 error value":       mock.RedisArray(mock.RedisString("a"), mock.RedisError("ERR x")),
	} {
		t.Run(name, func(t *testing.T) {
			if err := newMapStringSliceInterfaceCmd(mock.Result(mock.RedisArray(entry))).Err(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

// TestCacheHitCmd tests the IsCacheHit and setIsCacheHit functionality for Cmd
func TestCacheHitCmd(t *testing.T) {
	cmd := &Cmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	// Test setting cache hit to true
	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	// Test setting cache hit back to false
	cmd.setIsCacheHit(false)
	if cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be false after setIsCacheHit(false), got true")
	}
}

// TestCacheHitStringCmd tests the IsCacheHit and setIsCacheHit functionality for StringCmd
func TestCacheHitStringCmd(t *testing.T) {
	cmd := &StringCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	// Test setting cache hit to true
	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal("test")
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true, got false")
	}
}

// TestCacheHitBoolCmd tests the IsCacheHit and setIsCacheHit functionality for BoolCmd
func TestCacheHitBoolCmd(t *testing.T) {
	cmd := &BoolCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitIntCmd tests the IsCacheHit and setIsCacheHit functionality for IntCmd
func TestCacheHitIntCmd(t *testing.T) {
	cmd := &IntCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal(int64(42))
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitIntSliceCmd tests the IsCacheHit and setIsCacheHit functionality for IntSliceCmd
func TestCacheHitIntSliceCmd(t *testing.T) {
	cmd := &IntSliceCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal([]int64{1, 2, 3})
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitSliceCmd tests the IsCacheHit and setIsCacheHit functionality for SliceCmd
func TestCacheHitSliceCmd(t *testing.T) {
	cmd := &SliceCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal([]any{1, "two", 3.0})
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitStringSliceCmd tests the IsCacheHit and setIsCacheHit functionality for StringSliceCmd
func TestCacheHitStringSliceCmd(t *testing.T) {
	cmd := &StringSliceCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal([]string{"a", "b", "c"})
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitBoolSliceCmd tests the IsCacheHit and setIsCacheHit functionality for BoolSliceCmd
func TestCacheHitBoolSliceCmd(t *testing.T) {
	cmd := &BoolSliceCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal([]bool{true, false, true})
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitFloatSliceCmd tests the IsCacheHit and setIsCacheHit functionality for FloatSliceCmd
func TestCacheHitFloatSliceCmd(t *testing.T) {
	cmd := &FloatSliceCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal([]float64{1.5, 2.5, 3.5})
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitZSliceCmd tests the IsCacheHit and setIsCacheHit functionality for ZSliceCmd
func TestCacheHitZSliceCmd(t *testing.T) {
	cmd := &ZSliceCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal([]Z{{Member: "a", Score: 1.0}, {Member: "b", Score: 2.0}})
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitFloatCmd tests the IsCacheHit and setIsCacheHit functionality for FloatCmd
func TestCacheHitFloatCmd(t *testing.T) {
	cmd := &FloatCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal(3.14)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitStringStringMapCmd tests the IsCacheHit and setIsCacheHit functionality for StringStringMapCmd
func TestCacheHitStringStringMapCmd(t *testing.T) {
	cmd := &StringStringMapCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal(map[string]string{"key": "value"})
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

// TestCacheHitDurationCmd tests the IsCacheHit and setIsCacheHit functionality for DurationCmd
func TestCacheHitDurationCmd(t *testing.T) {
	cmd := &DurationCmd{}

	// Test default value should be false
	if cmd.IsCacheHit() {
		t.Error("Expected default IsCacheHit to be false, got true")
	}

	cmd.setIsCacheHit(true)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to be true after setIsCacheHit(true), got false")
	}

	cmd.SetVal(time.Second)
	if !cmd.IsCacheHit() {
		t.Error("Expected IsCacheHit to remain true after SetVal, got false")
	}
}

func TestACLTypesAndConstants(t *testing.T) {
	// Verify compatibility of ClientInfo, ACLLogEntry, ClientFlags, and constants
	var flags ClientFlags = ClientSlave | ClientMaster | ClientPubSub
	if flags&ClientSlave == 0 {
		t.Errorf("expected ClientSlave bit set")
	}

	info := &ClientInfo{
		Addr:  "127.0.0.1:1234",
		Flags: flags,
	}
	if info.Addr != "127.0.0.1:1234" {
		t.Errorf("unexpected addr: %s", info.Addr)
	}

	entry := &ACLLogEntry{
		Count:      1,
		Reason:     "auth",
		ClientInfo: info,
	}
	if entry.Reason != "auth" || entry.ClientInfo.Flags != flags {
		t.Errorf("unexpected entry: %+v", entry)
	}
}

func TestClientInfoFlagsAndErrors(t *testing.T) {
	cases := []struct {
		name  string
		flags string
		want  ClientFlags
	}{
		{"single unknown", "m", 0},
		{"multiple unknown", "go", 0},
		{"known plus unknown", "tm", ClientTracking},
		{"known combo plus unknown", "Btm", ClientTrackingBCAST | ClientTracking},
		{"no-flag sentinel", "N", 0},
		{"redis newer flags", "SMCIiE", ClientSlave | ClientMaster},
		{
			"all known flags",
			"SOMPxbtRBdcuAUreT",
			ClientSlave | ClientMonitor | ClientMaster | ClientPubSub | ClientMulti |
				ClientBlocked | ClientTracking | ClientTrackingBrokenRedir | ClientTrackingBCAST |
				ClientDirtyCAS | ClientCloseAfterCommand | ClientUnBlocked | ClientCloseASAP |
				ClientUnixSocket | ClientReadOnly | ClientNoEvict | ClientNoTouch,
		},
	}
	for _, tc := range cases {
		t.Run("flags_"+tc.name, func(t *testing.T) {
			info, err := stringToClientInfo("id=1 addr=127.0.0.1:6379 flags=" + tc.flags + " db=0")
			if err != nil {
				t.Fatalf("stringToClientInfo(flags=%q) errored: %v", tc.flags, err)
			}
			if info.Flags&tc.want != tc.want {
				t.Fatalf("flags=%q: Flags=%b, want bits %b set", tc.flags, info.Flags, tc.want)
			}
		})
	}

	if _, err := stringToClientInfo("not_a_kv"); err == nil {
		t.Errorf("expected error on non-kv token")
	}
	if _, err := stringToClientInfo("id=not_an_int"); err == nil {
		t.Errorf("expected error on invalid numeric value")
	}
}

func TestACLLogCmd(t *testing.T) {
	t.Run("RESP3 map format", func(t *testing.T) {
		entryMap := mock.RedisMap(map[string]rueidis.RedisMessage{
			"count":                  mock.RedisInt64(1),
			"reason":                 mock.RedisString("command"),
			"context":                mock.RedisString("toplevel"),
			"object":                 mock.RedisString("set"),
			"username":               mock.RedisString("testuser"),
			"age-seconds":            mock.RedisFloat64(4.5),
			"client-info":            mock.RedisString("id=100 addr=127.0.0.1:9999 flags=N"),
			"entry-id":               mock.RedisInt64(42),
			"timestamp-created":      mock.RedisInt64(1600000000),
			"timestamp-last-updated": mock.RedisInt64(1600000001),
		})
		res := mock.Result(mock.RedisArray(entryMap))

		entries, err := newACLLogCmd(res).Result()
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(entries))
		}
		e := entries[0]
		if e.Count != 1 {
			t.Errorf("expected count 1, got %d", e.Count)
		}
		if e.Reason != "command" || e.Context != "toplevel" || e.Object != "set" || e.Username != "testuser" {
			t.Errorf("unexpected entry fields: %s, %s, %s, %s", e.Reason, e.Context, e.Object, e.Username)
		}
		if e.AgeSeconds != 4.5 {
			t.Errorf("expected age 4.5, got %f", e.AgeSeconds)
		}
		if e.EntryID != 42 || e.TimestampCreated != 1600000000 || e.TimestampLastUpdated != 1600000001 {
			t.Errorf("unexpected id/timestamps: %d, %d, %d", e.EntryID, e.TimestampCreated, e.TimestampLastUpdated)
		}
		if e.ClientInfo == nil || e.ClientInfo.ID != 100 {
			t.Errorf("expected client-info ID 100")
		}
	})

	t.Run("RESP2 flat array format", func(t *testing.T) {
		entryFlat := mock.RedisArray(
			mock.RedisString("count"), mock.RedisInt64(3),
			mock.RedisString("reason"), mock.RedisString("key"),
			mock.RedisString("object"), mock.RedisString("secret_key"),
			mock.RedisString("username"), mock.RedisString("alice"),
		)
		res := mock.Result(mock.RedisArray(entryFlat))

		entries, err := newACLLogCmd(res).Result()
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(entries))
		}
		if entries[0].Reason != "key" || entries[0].Object != "secret_key" || entries[0].Username != "alice" {
			t.Errorf("unexpected entry data: %v", entries[0])
		}
	})

	t.Run("error result", func(t *testing.T) {
		res := mock.ErrorResult(errors.New("err"))
		if _, err := newACLLogCmd(res).Result(); err == nil {
			t.Errorf("expected error")
		}
	})

	t.Run("non-array message error", func(t *testing.T) {
		res := mock.Result(mock.RedisString("not_an_array"))
		if _, err := newACLLogCmd(res).Result(); err == nil {
			t.Errorf("expected error on non-array message")
		}
	})

	t.Run("non-map entry error", func(t *testing.T) {
		res := mock.Result(mock.RedisArray(mock.RedisString("not_a_map")))
		if _, err := newACLLogCmd(res).Result(); err == nil {
			t.Errorf("expected error on non-map entry")
		}
	})

	t.Run("invalid client-info type error", func(t *testing.T) {
		entryMap := mock.RedisMap(map[string]rueidis.RedisMessage{
			"client-info": mock.RedisInt64(123),
		})
		res := mock.Result(mock.RedisArray(entryMap))
		if _, err := newACLLogCmd(res).Result(); err == nil {
			t.Errorf("expected error on non-string client-info")
		}
	})
}

func TestCacheHitFromCachedResult(t *testing.T) {
	cached := func(m rueidis.RedisMessage) rueidis.RedisResult {
		var hit rueidis.RedisMessage
		if err := hit.CacheUnmarshalView(m.CacheMarshal(nil)); err != nil {
			t.Fatal(err)
		}
		return mock.Result(hit)
	}
	if !newIntCmd(cached(mock.RedisInt64(2))).IsCacheHit() {
		t.Error("IntCmd: expected IsCacheHit to be true")
	}
	if !newDurationCmd(cached(mock.RedisInt64(60)), time.Second).IsCacheHit() {
		t.Error("DurationCmd: expected IsCacheHit to be true")
	}
	if !newSliceCmd(cached(mock.RedisArray(mock.RedisArray(mock.RedisString("a")))), true).IsCacheHit() {
		t.Error("SliceCmd (JSONObjKeys): expected IsCacheHit to be true")
	}
}

type scanBinaryTarget struct {
	raw string
}

func (b *scanBinaryTarget) UnmarshalBinary(data []byte) error {
	b.raw = string(data)
	return nil
}

func TestStringCmdScan(t *testing.T) {
	ok := func(val string) *StringCmd { return &StringCmd{baseCmd[string]{val: val}} }
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var s string
	check(ok("hello").Scan(&s))
	var b []byte
	check(ok("hello").Scan(&b))
	var i int
	check(ok("-42").Scan(&i))
	var i8 int8
	check(ok("-8").Scan(&i8))
	var i16 int16
	check(ok("-16").Scan(&i16))
	var i32 int32
	check(ok("-32").Scan(&i32))
	var i64 int64
	check(ok("-64").Scan(&i64))
	var u uint
	check(ok("7").Scan(&u))
	var u8 uint8
	check(ok("8").Scan(&u8))
	var u16 uint16
	check(ok("16").Scan(&u16))
	var u32 uint32
	check(ok("32").Scan(&u32))
	var u64 uint64
	check(ok("18446744073709551615").Scan(&u64))
	var f32 float32
	check(ok("1.5").Scan(&f32))
	var f64 float64
	check(ok("2.25").Scan(&f64))
	var yes, no bool
	check(ok("1").Scan(&yes))
	check(ok("0").Scan(&no))
	var tm time.Time
	check(ok("2006-01-02T15:04:05.999999999Z").Scan(&tm))
	var d time.Duration
	check(ok("1500").Scan(&d))
	var bin scanBinaryTarget
	check(ok("payload").Scan(&bin))
	var ip net.IP
	origIP := net.ParseIP("192.168.1.1")
	check(ok(str(origIP)).Scan(&ip))
	if s != "hello" || string(b) != "hello" || i != -42 || i8 != -8 || i16 != -16 || i32 != -32 || i64 != -64 ||
		u != 7 || u8 != 8 || u16 != 16 || u32 != 32 || u64 != 18446744073709551615 ||
		f32 != 1.5 || f64 != 2.25 || !yes || no || !tm.Equal(time.Date(2006, 1, 2, 15, 4, 5, 999999999, time.UTC)) ||
		d != 1500 || bin.raw != "payload" || !ip.Equal(origIP) {
		t.Fatalf("unexpected values: %q %q %d %d %d %d %d %d %d %d %d %d %v %v %v %v %v %v %q %v",
			s, b, i, i8, i16, i32, i64, u, u8, u16, u32, u64, f32, f64, yes, no, tm, d, bin.raw, ip)
	}

	for _, target := range []any{&i, &i8, &i16, &i32, &i64, &u, &u8, &u16, &u32, &u64, &f32, &f64, &tm, &d} {
		if err := ok("not-a-number").Scan(target); err == nil {
			t.Fatalf("expected parse error for %T", target)
		}
	}
	if err := ok("x").Scan(nil); err == nil || err.Error() != "redis: Scan(nil)" {
		t.Fatalf("unexpected error for nil: %v", err)
	}
	var c complex64
	if err := ok("1").Scan(&c); err == nil || err.Error() != "redis: can't unmarshal *complex64 (consider implementing BinaryUnmarshaler)" {
		t.Fatalf("unexpected error for an unsupported type: %v", err)
	}
	failed := &StringCmd{}
	failed.SetErr(errors.New("boom"))
	if err := failed.Scan(&s); err == nil || err.Error() != "boom" {
		t.Fatalf("expected the command error, got %v", err)
	}
}

func TestXAutoClaimWithDeletedCmd(t *testing.T) {
	msgEntry := mock.RedisArray(
		mock.RedisString("1-0"),
		mock.RedisArray(mock.RedisString("k"), mock.RedisString("v")),
	)
	cmd := newXAutoClaimWithDeletedCmd(mock.Result(mock.RedisArray(
		mock.RedisString("2-0"),
		mock.RedisArray(msgEntry),
		mock.RedisArray(mock.RedisString("0-1")),
	)))
	msgs, start, deleted, err := cmd.Result()
	if err != nil || start != "2-0" || len(msgs) != 1 || msgs[0].ID != "1-0" || !reflect.DeepEqual(deleted, []string{"0-1"}) {
		t.Fatalf("unexpected 3-element result: msgs=%v start=%q deleted=%v err=%v", msgs, start, deleted, err)
	}
	vMsgs, vStart, vDeleted := cmd.Val()
	if cmd.Err() != nil || vStart != "2-0" || len(vMsgs) != 1 || !reflect.DeepEqual(vDeleted, []string{"0-1"}) {
		t.Fatalf("unexpected Val/Err: %v %q %v %v", vMsgs, vStart, vDeleted, cmd.Err())
	}

	// 2-element reply (pre-7.0 servers without deleted IDs array)
	cmd2 := newXAutoClaimWithDeletedCmd(mock.Result(mock.RedisArray(
		mock.RedisString("0-0"),
		mock.RedisArray(),
	)))
	if _, s, del, err := cmd2.Result(); err != nil || s != "0-0" || len(del) != 0 {
		t.Fatalf("unexpected 2-element result: start=%q del=%v err=%v", s, del, err)
	}

	// SetVal
	var manual XAutoClaimWithDeletedCmd
	manual.SetVal([]XMessage{{ID: "9-0"}}, "10-0", []string{"8-0"})
	if m, s, d := manual.Val(); len(m) != 1 || m[0].ID != "9-0" || s != "10-0" || !reflect.DeepEqual(d, []string{"8-0"}) {
		t.Fatalf("unexpected SetVal result: %v %q %v", m, s, d)
	}

	// Error branches
	for name, res := range map[string]rueidis.RedisResult{
		"result-err":  mock.ErrorResult(errors.New("boom")),
		"short-array": mock.Result(mock.RedisArray(mock.RedisString("0-0"))),
		"bad-start":   mock.Result(mock.RedisArray(mock.RedisInt64(1), mock.RedisArray())),
		"bad-range":   mock.Result(mock.RedisArray(mock.RedisString("0-0"), mock.RedisString("not-a-range"))),
		"bad-deleted": mock.Result(mock.RedisArray(mock.RedisString("0-0"), mock.RedisArray(), mock.RedisInt64(1))),
	} {
		if err := newXAutoClaimWithDeletedCmd(res).Err(); err == nil {
			t.Fatalf("case %s: expected error", name)
		}
	}
}

func TestPR244AdapterBranches(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	c := context.Background()
	m := mock.NewClient(ctrl)
	p := newPipeline(m)
	p.SetIFEQ(c, "k", "v", "old", 0)
	p.SetIFEQ(c, "k", "v", "old", KeepTTL)
	p.SetIFEQ(c, "k", "v", "old", 500*time.Millisecond)
	p.SetIFEQ(c, "k", "v", "old", 2*time.Second)
	p.SetIFEQGet(c, "k", "v", "old", 0)
	p.SetIFEQGet(c, "k", "v", "old", KeepTTL)
	p.SetIFEQGet(c, "k", "v", "old", 500*time.Millisecond)
	p.SetIFEQGet(c, "k", "v", "old", 2*time.Second)
	p.SetArgs(c, "k", "v", SetArgs{Mode: "IFEQ", MatchValue: ""})
	p.XAutoClaimWithDeleted(c, XAutoClaimArgs{Stream: "s", Group: "g", Consumer: "c", Start: "-"})
	p.XAutoClaimWithDeleted(c, XAutoClaimArgs{Stream: "s", Group: "g", Consumer: "c", Start: "-", Count: 5})

	want := [][]string{
		{"SET", "k", "v", "IFEQ", "old"},
		{"SET", "k", "v", "IFEQ", "old", "KEEPTTL"},
		{"SET", "k", "v", "IFEQ", "old", "PX", "500"},
		{"SET", "k", "v", "IFEQ", "old", "EX", "2"},
		{"SET", "k", "v", "IFEQ", "old", "GET"},
		{"SET", "k", "v", "IFEQ", "old", "GET", "KEEPTTL"},
		{"SET", "k", "v", "IFEQ", "old", "GET", "PX", "500"},
		{"SET", "k", "v", "IFEQ", "old", "GET", "EX", "2"},
		{"SET", "k", "v", "IFEQ", ""},
		{"XAUTOCLAIM", "s", "g", "c", "0", "-"},
		{"XAUTOCLAIM", "s", "g", "c", "0", "-", "COUNT", "5"},
	}
	got := p.comp.client.(*proxy).cmds
	if len(got) != len(want) {
		t.Fatalf("got %d cmds, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i].Commands(), want[i]) {
			t.Fatalf("cmd[%d] = %v, want %v", i, got[i].Commands(), want[i])
		}
	}

	// Mutating a net.IP slice after queueing in a pipeline must not change the queued command bytes.
	ip := net.IP{192, 168, 1, 1}
	p.Set(c, "ip", ip, 0)
	ip[3] = 2
	ipCmd := p.comp.client.(*proxy).cmds[len(p.comp.client.(*proxy).cmds)-1].Commands()
	if wantIP := []string{"SET", "ip", string(net.IP{192, 168, 1, 1})}; !reflect.DeepEqual(ipCmd, wantIP) {
		t.Fatalf("queued net.IP command mutated: got %x, want %x", ipCmd[2], wantIP[2])
	}

	// SetArgs with Mode "IFEQ" and nil MatchValue must reject instead of sending "IFEQ GET".
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic for SetArgs Mode IFEQ with nil MatchValue")
			}
		}()
		p.SetArgs(c, "k", "v", SetArgs{Mode: "IFEQ", MatchValue: nil, Get: true})
	}()

	// GetToBuffer transport error reports 0 bytes and the underlying error.
	streamErr := errors.New("stream closed")
	m.EXPECT().DoStream(c, mock.Match("GET", "k")).Return(mock.RedisResultStreamError(streamErr))
	comp := NewAdapter(m)
	gb := comp.GetToBuffer(c, "k", make([]byte, 8))
	if n, err := gb.Result(); n != 0 || !errors.Is(err, streamErr) {
		t.Fatalf("GetToBuffer stream error = (%d, %v), want (0, %v)", n, err, streamErr)
	}
}

func TestIncrEXCmdParsing(t *testing.T) {
	intCmd := newIncrEXIntCmd(mock.Result(mock.RedisArray(mock.RedisInt64(math.MinInt64), mock.RedisInt64(math.MaxInt64))))
	if res, err := intCmd.Result(); err != nil || res != (IncrEXIntResult{Value: math.MinInt64, AppliedIncrement: math.MaxInt64}) {
		t.Fatalf("unexpected int result: %+v, %v", res, err)
	}
	intStrCmd := newIncrEXIntCmd(mock.Result(mock.RedisArray(mock.RedisString("15"), mock.RedisString("-5"))))
	if res, err := intStrCmd.Result(); err != nil || res != (IncrEXIntResult{Value: 15, AppliedIncrement: -5}) {
		t.Fatalf("unexpected string-encoded int result: %+v, %v", res, err)
	}
	for name, res := range map[string]rueidis.RedisResult{
		"result-err":  mock.ErrorResult(errors.New("boom")),
		"nil":         mock.Result(mock.RedisNil()),
		"wrong-len":   mock.Result(mock.RedisArray(mock.RedisInt64(1))),
		"extra-len":   mock.Result(mock.RedisArray(mock.RedisInt64(1), mock.RedisInt64(2), mock.RedisInt64(3))),
		"bad-value":   mock.Result(mock.RedisArray(mock.RedisString("nope"), mock.RedisInt64(1))),
		"bad-applied": mock.Result(mock.RedisArray(mock.RedisInt64(1), mock.RedisString("nope"))),
	} {
		if err := newIncrEXIntCmd(res).Err(); err == nil {
			t.Fatalf("int case %s: expected error", name)
		}
	}

	floatDoubleCmd := newIncrEXFloatCmd(mock.Result(mock.RedisArray(mock.RedisFloat64(1.75), mock.RedisFloat64(0.25))))
	if res, err := floatDoubleCmd.Result(); err != nil || res != (IncrEXFloatResult{Value: 1.75, AppliedIncrement: 0.25}) {
		t.Fatalf("unexpected RESP3 double float result: %+v, %v", res, err)
	}
	floatStrCmd := newIncrEXFloatCmd(mock.Result(mock.RedisArray(mock.RedisBlobString("1.75"), mock.RedisBlobString("-0.25"))))
	if res, err := floatStrCmd.Result(); err != nil || res != (IncrEXFloatResult{Value: 1.75, AppliedIncrement: -0.25}) {
		t.Fatalf("unexpected RESP2 string float result: %+v, %v", res, err)
	}
	for name, res := range map[string]rueidis.RedisResult{
		"result-err":  mock.ErrorResult(errors.New("boom")),
		"nil":         mock.Result(mock.RedisNil()),
		"wrong-len":   mock.Result(mock.RedisArray(mock.RedisString("1.75"))),
		"extra-len":   mock.Result(mock.RedisArray(mock.RedisFloat64(1), mock.RedisFloat64(2), mock.RedisFloat64(3))),
		"bad-value":   mock.Result(mock.RedisArray(mock.RedisString("not-a-float"), mock.RedisString("0.25"))),
		"bad-applied": mock.Result(mock.RedisArray(mock.RedisString("1.75"), mock.RedisString("not-a-float"))),
	} {
		if err := newIncrEXFloatCmd(res).Err(); err == nil {
			t.Fatalf("float case %s: expected error", name)
		}
	}
	// Servers reply with fixed-point digits, so a value beyond float64 can be hundreds of digits long.
	huge := "34" + strings.Repeat("0", 307)
	for name, res := range map[string]rueidis.RedisResult{
		"value-overflow":     mock.Result(mock.RedisArray(mock.RedisBlobString(huge), mock.RedisBlobString("0"))),
		"value-neg-overflow": mock.Result(mock.RedisArray(mock.RedisBlobString("-"+huge), mock.RedisBlobString("-1.5"))),
		"applied-overflow":   mock.Result(mock.RedisArray(mock.RedisBlobString("1e308"), mock.RedisBlobString(huge))),
	} {
		cmd := newIncrEXFloatCmd(res)
		if err := cmd.Err(); !errors.Is(err, strconv.ErrRange) {
			t.Fatalf("float range case %s: got %v, want strconv.ErrRange", name, err)
		}
		if v := cmd.Val(); v != (IncrEXFloatResult{}) {
			t.Fatalf("float range case %s: got %+v, want a zero result", name, v)
		}
	}
}

func TestEvalShaErrNoScript(t *testing.T) {
	if !strings.HasPrefix(ErrNoScript.Error(), "NOSCRIPT") {
		t.Fatalf("unexpected ErrNoScript message: %q", ErrNoScript.Error())
	}
	if isNoScriptErr(nil) || !isNoScriptErr(ErrNoScript) || !isNoScriptErr(fmt.Errorf("wrap: %w", ErrNoScript)) {
		t.Fatal("unexpected isNoScriptErr behavior for nil / ErrNoScript / wrapped ErrNoScript")
	}
	okCmd := newEvalShaCmd(mock.Result(mock.RedisString("ok")))
	if v, err := okCmd.Result(); err != nil || v != "ok" {
		t.Fatalf("expected ok result, got (%v, %v)", v, err)
	}
	for _, msg := range []string{
		"NOSCRIPT",
		"NOSCRIPT No matching script.",
		"ERR NOSCRIPT",
		"ERR NOSCRIPT No matching script.",
	} {
		cmd := newEvalShaCmd(mock.Result(mock.RedisError(msg)))
		if !errors.Is(cmd.Err(), ErrNoScript) {
			t.Fatalf("expected ErrNoScript for %q, got %v", msg, cmd.Err())
		}
	}
	for _, msg := range []string{
		"ERR something else",
		"NOSCRIPTING custom error",
		"ERR NOSCRIPTING custom error",
		"noscript lowercase error",
	} {
		custom := newEvalShaCmd(mock.Result(mock.RedisError(msg)))
		if errors.Is(custom.Err(), ErrNoScript) || custom.Err() == nil {
			t.Fatalf("expected %q not to map to ErrNoScript, got %v", msg, custom.Err())
		}
	}

	// Verify CacheCompat.EvalShaRO, Pipeline.EvalSha / EvalShaRO, and Script.Run / RunRO.
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	c := context.Background()
	m := mock.NewClient(ctrl)
	comp := NewAdapter(m)

	m.EXPECT().DoCache(c, mock.Match("EVALSHA_RO", "deadbeef", "0"), time.Minute).
		Return(mock.Result(mock.RedisError("NOSCRIPT No matching script.")))
	if err := comp.Cache(time.Minute).EvalShaRO(c, "deadbeef", nil).Err(); !errors.Is(err, ErrNoScript) {
		t.Fatalf("CacheCompat.EvalShaRO err = %v, want ErrNoScript", err)
	}

	m.EXPECT().DoMulti(c,
		mock.Match("EVALSHA", "deadbeef", "0"),
		mock.Match("EVALSHA_RO", "deadbeef", "0"),
	).Return([]rueidis.RedisResult{
		mock.Result(mock.RedisError("NOSCRIPT No matching script.")),
		mock.Result(mock.RedisError("ERR NOSCRIPT No matching script.")),
	})
	pipe := comp.Pipeline()
	c1 := pipe.EvalSha(c, "deadbeef", nil)
	c2 := pipe.EvalShaRO(c, "deadbeef", nil)
	if _, err := pipe.Exec(c); !errors.Is(err, ErrNoScript) {
		t.Fatalf("Pipeline.Exec err = %v, want ErrNoScript", err)
	}
	if !errors.Is(c1.Err(), ErrNoScript) || !errors.Is(c2.Err(), ErrNoScript) {
		t.Fatalf("Pipeline EvalSha errs = (%v, %v), want ErrNoScript", c1.Err(), c2.Err())
	}

	script := NewScript("return 1")
	m.EXPECT().Do(c, mock.Match("EVALSHA", script.Hash(), "0")).
		Return(mock.Result(mock.RedisError("NOSCRIPT No matching script.")))
	m.EXPECT().Do(c, mock.Match("EVAL", "return 1", "0")).
		Return(mock.Result(mock.RedisInt64(1)))
	if v, err := script.Run(c, comp, nil).Int64(); err != nil || v != 1 {
		t.Fatalf("Script.Run retry = (%d, %v), want (1, nil)", v, err)
	}

	m.EXPECT().Do(c, mock.Match("EVALSHA", script.Hash(), "0")).
		Return(mock.Result(mock.RedisInt64(5)))
	if v, err := script.Run(c, comp, nil).Int64(); err != nil || v != 5 {
		t.Fatalf("Script.Run hit = (%d, %v), want (5, nil)", v, err)
	}

	m.EXPECT().Do(c, mock.Match("EVALSHA_RO", script.Hash(), "0")).
		Return(mock.Result(mock.RedisError("NOSCRIPT No matching script.")))
	m.EXPECT().Do(c, mock.Match("EVAL_RO", "return 1", "0")).
		Return(mock.Result(mock.RedisInt64(1)))
	if v, err := script.RunRO(c, comp, nil).Int64(); err != nil || v != 1 {
		t.Fatalf("Script.RunRO retry = (%d, %v), want (1, nil)", v, err)
	}

	m.EXPECT().Do(c, mock.Match("EVALSHA_RO", script.Hash(), "0")).
		Return(mock.Result(mock.RedisInt64(7)))
	if v, err := script.RunRO(c, comp, nil).Int64(); err != nil || v != 7 {
		t.Fatalf("Script.RunRO hit = (%d, %v), want (7, nil)", v, err)
	}
}

func TestValkey92AndXReadAdapterBranches(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	c := context.Background()
	m := mock.NewClient(ctrl)
	p := newPipeline(m)

	p.DelExArgs(c, "k", DelExArgs{})
	p.DelExArgs(c, "k", DelExArgs{Mode: "ifeq", MatchValue: "v"})
	p.DelExArgs(c, "k", DelExArgs{Mode: "IFNE", MatchValue: ""})
	p.DelExArgs(c, "k", DelExArgs{Mode: "IFDEQ", MatchDigest: 0x0123456789abcdef})
	p.DelExArgs(c, "k", DelExArgs{Mode: "IFDNE", MatchDigest: 0})
	p.DelExArgs(c, "k", DelExArgs{Mode: "ifdeq", MatchDigest: math.MaxUint64})
	p.IncrEXInt(c, "k", IncrEXIntArgs{})
	p.IncrEXInt(c, "k", IncrEXIntArgs{
		By: 2, HasBy: true, LBound: -5, HasLBound: true, UBound: 10, HasUBound: true,
		Saturate: true, Expiration: &ExpirationOption{Mode: EX, Value: 60}, ENX: true,
	})
	p.IncrEXInt(c, "k", IncrEXIntArgs{
		By: math.MinInt64, HasBy: true, LBound: math.MinInt64, HasLBound: true, UBound: math.MaxInt64, HasUBound: true,
		Expiration: &ExpirationOption{Mode: EXAT, Value: 4102444800},
	})
	p.IncrEXInt(c, "k", IncrEXIntArgs{Expiration: &ExpirationOption{Mode: PXAT, Value: 4102444800000}})
	p.IncrEXInt(c, "k", IncrEXIntArgs{Expiration: &ExpirationOption{Mode: PERSIST}})
	p.IncrEXInt(c, "k", IncrEXIntArgs{Expiration: &ExpirationOption{}})
	p.IncrEXInt(c, "k", IncrEXIntArgs{Expiration: &ExpirationOption{Mode: KEEPTTL, Value: 60}})
	p.IncrEXFloat(c, "k", IncrEXFloatArgs{By: 0.5})
	p.IncrEXFloat(c, "k", IncrEXFloatArgs{
		By: 1e-5, LBound: 0, HasLBound: true, UBound: 5, HasUBound: true,
		Saturate: true, Expiration: &ExpirationOption{Mode: PX, Value: 500}, ENX: true,
	})
	p.SetIFNE(c, "k", "v", "old", 0)
	p.SetIFNE(c, "k", "v", "old", KeepTTL)
	p.SetIFNE(c, "k", "v", "old", 500*time.Millisecond)
	p.SetIFNE(c, "k", "v", "old", 2*time.Second)
	p.SetIFNEGet(c, "k", "v", "old", 0)
	p.SetIFNEGet(c, "k", "v", "old", KeepTTL)
	p.SetIFNEGet(c, "k", "v", "old", 500*time.Millisecond)
	p.SetIFNEGet(c, "k", "v", "old", 2*time.Second)
	p.SetArgs(c, "k", "v", SetArgs{Mode: "IFNE", MatchValue: ""})
	p.XDelEx(c, "s", "", "1-0")
	p.XDelEx(c, "s", "KEEPREF", "1-0", "2-0")
	p.XAckDel(c, "s", "g", "", "1-0")
	p.XAckDel(c, "s", "g", "DELREF", "1-0", "2-0")
	p.XRead(c, XReadArgs{Streams: []string{"s1", "s2"}, ID: "+", Count: 2, Block: -1})
	p.XRead(c, XReadArgs{Streams: []string{"s1"}, ID: "+", Block: 0})

	want := [][]string{
		{"DELEX", "k"},
		{"DELEX", "k", "IFEQ", "v"},
		{"DELEX", "k", "IFNE", ""},
		{"DELEX", "k", "IFDEQ", "0123456789abcdef"},
		{"DELEX", "k", "IFDNE"},
		{"DELEX", "k", "IFDEQ", "ffffffffffffffff"},
		{"INCREX", "k"},
		{"INCREX", "k", "BYINT", "2", "LBOUND", "-5", "UBOUND", "10", "SATURATE", "EX", "60", "ENX"},
		{"INCREX", "k", "BYINT", "-9223372036854775808", "LBOUND", "-9223372036854775808", "UBOUND", "9223372036854775807", "EXAT", "4102444800"},
		{"INCREX", "k", "PXAT", "4102444800000"},
		{"INCREX", "k", "PERSIST"},
		{"INCREX", "k"},
		{"INCREX", "k"},
		{"INCREX", "k", "BYFLOAT", "0.5"},
		{"INCREX", "k", "BYFLOAT", "0.00001", "LBOUND", "0", "UBOUND", "5", "SATURATE", "PX", "500", "ENX"},
		{"SET", "k", "v", "IFNE", "old"},
		{"SET", "k", "v", "IFNE", "old", "KEEPTTL"},
		{"SET", "k", "v", "IFNE", "old", "PX", "500"},
		{"SET", "k", "v", "IFNE", "old", "EX", "2"},
		{"SET", "k", "v", "IFNE", "old", "GET"},
		{"SET", "k", "v", "IFNE", "old", "GET", "KEEPTTL"},
		{"SET", "k", "v", "IFNE", "old", "GET", "PX", "500"},
		{"SET", "k", "v", "IFNE", "old", "GET", "EX", "2"},
		{"SET", "k", "v", "IFNE", ""},
		{"XDELEX", "s", "IDS", "1", "1-0"},
		{"XDELEX", "s", "KEEPREF", "IDS", "2", "1-0", "2-0"},
		{"XACKDEL", "s", "g", "IDS", "1", "1-0"},
		{"XACKDEL", "s", "g", "DELREF", "IDS", "2", "1-0", "2-0"},
		{"XREAD", "COUNT", "2", "STREAMS", "s1", "s2", "+", "+"},
		{"XREAD", "BLOCK", "0", "STREAMS", "s1", "+"},
	}
	got := p.comp.client.(*proxy).cmds
	if len(got) != len(want) {
		t.Fatalf("got %d cmds, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i].Commands(), want[i]) {
			t.Fatalf("cmd[%d] = %v, want %v", i, got[i].Commands(), want[i])
		}
	}
	if got[len(got)-2].IsBlock() || !got[len(got)-1].IsBlock() {
		t.Fatalf("XRead IsBlock = (%v, %v), want (false, true)", got[len(got)-2].IsBlock(), got[len(got)-1].IsBlock())
	}

	// Verify Pipeline.Exec decodes XAckDel, XDelEx, IncrEXInt, and IncrEXFloat properly.
	execPipe := newPipeline(m)
	m.EXPECT().DoMulti(c,
		mock.Match("XACKDEL", "s", "g", "KEEPREF", "IDS", "2", "1-0", "9-0"),
		mock.Match("XDELEX", "s", "ACKED", "IDS", "2", "1-0", "9-0"),
		mock.Match("INCREX", "k", "BYINT", "3"),
		mock.Match("INCREX", "k", "BYFLOAT", "0.25"),
	).Return([]rueidis.RedisResult{
		mock.Result(mock.RedisArray(mock.RedisInt64(1), mock.RedisInt64(-1))),
		mock.Result(mock.RedisArray(mock.RedisInt64(2), mock.RedisInt64(-1))),
		mock.Result(mock.RedisArray(mock.RedisInt64(13), mock.RedisInt64(3))),
		mock.Result(mock.RedisArray(mock.RedisFloat64(1.75), mock.RedisFloat64(0.25))),
	})
	ackDelCmd := execPipe.XAckDel(c, "s", "g", "KEEPREF", "1-0", "9-0")
	delExCmd := execPipe.XDelEx(c, "s", "ACKED", "1-0", "9-0")
	incrIntCmd := execPipe.IncrEXInt(c, "k", IncrEXIntArgs{By: 3, HasBy: true})
	incrFloatCmd := execPipe.IncrEXFloat(c, "k", IncrEXFloatArgs{By: 0.25})
	if _, err := execPipe.Exec(c); err != nil {
		t.Fatalf("Pipeline.Exec err = %v", err)
	}
	if !reflect.DeepEqual(ackDelCmd.Val(), []any{int64(1), int64(-1)}) {
		t.Fatalf("Pipeline XAckDel = %#v", ackDelCmd.Val())
	}
	if !reflect.DeepEqual(delExCmd.Val(), []any{int64(2), int64(-1)}) {
		t.Fatalf("Pipeline XDelEx = %#v", delExCmd.Val())
	}
	if incrIntCmd.Val() != (IncrEXIntResult{Value: 13, AppliedIncrement: 3}) {
		t.Fatalf("Pipeline IncrEXInt = %+v", incrIntCmd.Val())
	}
	if incrFloatCmd.Val() != (IncrEXFloatResult{Value: 1.75, AppliedIncrement: 0.25}) {
		t.Fatalf("Pipeline IncrEXFloat = %+v", incrFloatCmd.Val())
	}

	// SetArgs and DelExArgs must reject an invalid Mode or a nil MatchValue up front.
	assertPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if r := recover(); r == nil {
				t.Fatalf("expected panic for %s", name)
			}
		}()
		fn()
	}
	assertPanic("SetArgs Mode IFNE nil MatchValue", func() {
		p.SetArgs(c, "k", "v", SetArgs{Mode: "IFNE", MatchValue: nil, Get: true})
	})
	for _, mode := range []string{"IFEQ", "IFNE"} {
		assertPanic("DelExArgs Mode "+mode+" nil MatchValue", func() {
			p.DelExArgs(c, "k", DelExArgs{Mode: mode, MatchValue: nil})
		})
	}
	assertPanic("DelExArgs invalid Mode", func() {
		p.DelExArgs(c, "k", DelExArgs{Mode: "BOGUS", MatchValue: "v"})
	})
}

func TestXStreamSliceCmdOrderAndDuplicates(t *testing.T) {
	entry1 := mock.RedisArray(mock.RedisString("1-0"), mock.RedisArray(mock.RedisString("k"), mock.RedisString("v1")))
	entry2 := mock.RedisArray(mock.RedisString("2-0"), mock.RedisArray(mock.RedisString("k"), mock.RedisString("v2")))
	res := mock.Result(mock.RedisArray(
		mock.RedisArray(mock.RedisString("s"), mock.RedisArray(entry1)),
		mock.RedisArray(mock.RedisString("s"), mock.RedisArray(entry2)),
	))
	got, err := newXStreamSliceCmd(res).Result()
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	want := []XStream{
		{Stream: "s", Messages: []XMessage{{ID: "1-0", Values: map[string]any{"k": "v1"}}}},
		{Stream: "s", Messages: []XMessage{{ID: "2-0", Values: map[string]any{"k": "v2"}}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if err := newXStreamSliceCmd(mock.ErrorResult(errors.New("boom"))).Err(); err == nil {
		t.Fatal("expected error")
	}
}
