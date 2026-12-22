// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"fmt"
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/synnaxlabs/x/zyn"
)

type (
	breaker3Int   int64
	breaker3Uint  uint32
	breaker3Float float64
)

var _ = Describe("Channel reference breaker 3", Ordered, ContinueOnFailure, func() {
	var (
		k    channel.Key
		made int
		one  = 1
		f    = 42.0
		// of returns a corpus input that does not depend on the key of the channel.
		of = func(v any) func(channel.Key) any { return func(channel.Key) any { return v } }
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		ch := channel.Channel{
			Name:     "rb3_channel",
			Virtual:  true,
			DataType: telem.Float64T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		k = ch.Key()
	})
	// NaN, the infinities, and complex values are not in the corpus: the JSON encoding
	// of an Arc refuses them, so no node input holds them.
	DescribeTable(
		"Should reference the channel that the graph compiler's coerce reads from a "+
			"node input",
		func(ctx SpecContext, input func(channel.Key) any) {
			v := input(k)
			var n uint32
			ok := zyn.Uint32().Coerce().Parse(v, &n) == nil && n != 0
			read := channel.Key(n)
			made++
			a := newAutomation(arc.Base{
				Name: fmt.Sprintf("rb3_%d", made),
				Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
					Nodes: []graph.Node{{Key: "on"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"on": {"type": "on", "channel": v},
					},
				}}},
			})
			if err := db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &a)
			}); err != nil {
				Expect(
					ok,
				).To(BeTrue(), "coerce reads no key from %T(%v): %v", v, v, err)
				Expect(err).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						fmt.Sprintf("channel %d was never issued", read),
					)),
				))
				return
			}
			key := a.Base().Key
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			})
			// Uses takes keys, so the keys that coerce reads and the keys that a wrong
			// read of the corpus could give stand for every channel.
			checked := []channel.Key{1, 42, k}
			if ok {
				checked = append(checked, read)
			}
			slices.Sort(checked)
			checked = slices.Compact(checked)
			var held []channel.Key
			for i, used := range MustSucceed(channelSvc.Uses(ctx, db, checked)) {
				for _, u := range used {
					if u.Holder.Key == key.String() {
						held = append(held, checked[i])
					}
				}
			}
			if ok {
				Expect(held).To(Equal([]channel.Key{read}), "%T(%v)", v, v)
				return
			}
			Expect(held).To(BeEmpty(), "%T(%v)", v, v)
		},
		Entry("int 0", of(0)),
		Entry("int 1", of(1)),
		Entry("int -1", of(-1)),
		Entry("int 42", of(42)),
		Entry("int MaxUint32", of(math.MaxUint32)),
		Entry("int MaxUint32 + 1", of(math.MaxUint32+1)),
		Entry("int MinInt64", of(math.MinInt64)),
		Entry("int8 -1", of(int8(-1))),
		Entry("int8 7", of(int8(7))),
		Entry("int16 300", of(int16(300))),
		Entry("int32 -5", of(int32(-5))),
		Entry("int32 of the key", func(k channel.Key) any { return int32(k) }),
		Entry("int64 0", of(int64(0))),
		Entry("int64 of the key", func(k channel.Key) any { return int64(k) }),
		Entry("int64 MaxUint32", of(int64(math.MaxUint32))),
		Entry("int64 MaxUint32 + 1", of(int64(math.MaxUint32+1))),
		Entry("int64 MaxInt64", of(int64(math.MaxInt64))),
		Entry("int64 MinInt64", of(int64(math.MinInt64))),
		Entry("uint 0", of(uint(0))),
		Entry("uint 9", of(uint(9))),
		Entry("uint8 255", of(uint8(255))),
		Entry("uint16 65535", of(uint16(65535))),
		Entry("uint32 0", of(uint32(0))),
		Entry("uint32 1", of(uint32(1))),
		Entry("uint32 MaxUint32", of(uint32(math.MaxUint32))),
		Entry("uint64 MaxUint32", of(uint64(math.MaxUint32))),
		Entry("uint64 MaxUint32 + 1", of(uint64(math.MaxUint32+1))),
		Entry("uint64 MaxUint64", of(uint64(math.MaxUint64))),
		Entry("uint64 1 << 63", of(uint64(1<<63))),
		Entry("float32 0", of(float32(0))),
		Entry("float32 -0", of(float32(math.Copysign(0, -1)))),
		Entry("float32 1", of(float32(1))),
		Entry("float32 1.5", of(float32(1.5))),
		Entry("float32 4294967040", of(float32(4294967040))),
		Entry("float32 4294967296", of(float32(4294967296))),
		Entry("float32 16777217", of(float32(16777217))),
		Entry(
			"float32 SmallestNonzeroFloat32",
			of(float32(math.SmallestNonzeroFloat32)),
		),
		Entry("float32 -1", of(float32(-1))),
		Entry("float64 0", of(0.0)),
		Entry("float64 -0", of(math.Copysign(0, -1))),
		Entry("float64 1", of(1.0)),
		Entry("float64 of the key", func(k channel.Key) any { return float64(k) }),
		Entry(
			"float64 of the key + 0.5",
			func(k channel.Key) any { return float64(k) + 0.5 },
		),
		Entry(
			"float64 of the key + 0.0000001",
			func(k channel.Key) any { return float64(k) + 0.0000001 },
		),
		Entry("float64 MaxUint32", of(float64(math.MaxUint32))),
		Entry("float64 MaxUint32 + 0.5", of(math.MaxUint32+0.5)),
		Entry("float64 MaxUint32 + 1", of(math.MaxUint32+1.0)),
		Entry(
			"float64 next after MaxUint32",
			of(math.Nextafter(math.MaxUint32, math.Inf(1))),
		),
		Entry("float64 1e300", of(1e300)),
		Entry("float64 -1e300", of(-1e300)),
		Entry("float64 -1", of(-1.0)),
		Entry("float64 SmallestNonzeroFloat64", of(math.SmallestNonzeroFloat64)),
		Entry("float64 MaxFloat64", of(math.MaxFloat64)),
		Entry("float64 1 << 53", of(float64(1<<53))),
		Entry("float64 1<<53 + 2", of(float64(1<<53+2))),
		Entry("named int 42", of(breaker3Int(42))),
		Entry("named int -42", of(breaker3Int(-42))),
		Entry("named uint 42", of(breaker3Uint(42))),
		Entry("named float 42", of(breaker3Float(42))),
		Entry("named float 42.5", of(breaker3Float(42.5))),
		Entry("true", of(true)),
		Entry("false", of(false)),
		Entry("nil", of(nil)),
		Entry("a pointer to int 1", of(&one)),
		Entry("a pointer to float64 42", of(&f)),
		Entry("a list", of([]any{42})),
		Entry("a map", of(map[string]any{"key": 42})),
		Entry("an empty struct", of(struct{}{})),
	)
})
