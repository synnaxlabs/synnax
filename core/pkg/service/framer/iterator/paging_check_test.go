// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"fmt"
	"math/rand/v2"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the pages of a latest read", Ordered, func() {
	// output is a value of a calculation and its stamp.
	type output struct {
		at    telem.TimeStamp
		value float32
	}
	const trials = 25
	var (
		node        testutil.Node
		iteratorSvc *iterator.Service
		channelSvc  *channel.Service
		creator     calctestutil.Creator
		disk        fs.FS
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		disk = fs.NewMem()
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{TSFS: disk},
		))
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		var calcSvc *calculation.Service
		iteratorSvc, channelSvc, calcSvc = openServices(ctx, node)
		creator = calctestutil.Creator{
			DB:          node.DB,
			Channel:     channelSvc,
			Calculation: calcSvc,
		}
	})

	// fill creates the channel name and its index, and writes up to four domains of
	// samples, every one step apart. With repeats, some samples of a domain share the
	// stamp of the one before, as a store of an older release can hold them.
	fill := func(
		ctx SpecContext,
		r *rand.Rand,
		name string,
		step int,
		repeats bool,
	) {
		GinkgoHelper()
		index := &channel.Channel{
			Name: name + "_time", DataType: telem.TimestampT, IsIndex: true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, index)
		})).To(Succeed())
		data := &channel.Channel{
			Name: name, DataType: telem.Float32T, LocalIndex: index.LocalKey,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, data)
		})).To(Succeed())
		var (
			keys   = []channel.Key{index.Key(), data.Key()}
			second = 1 + r.IntN(3)
			value  float32
		)
		for range 1 + r.IntN(4) {
			var (
				n      = 3 + r.IntN(12)
				stored = make([]telem.TimeStamp, n)
				unique = make([]telem.TimeStamp, n)
				values = make([]float32, n)
			)
			for i := range stored {
				// The first and the last stamp of a domain do not repeat, so both
				// lists share the bounds of the domain.
				if i > 0 && (!repeats || i == n-1 || r.IntN(3) > 0) {
					second += step
				}
				stored[i] = secs(float64(second))
				unique[i] = stored[0] + telem.TimeStamp(i)
				value++
				values[i] = value
			}
			unique[n-1] = stored[n-1]
			written := stored
			if repeats {
				written = unique
			}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:            written[0],
				Keys:             keys,
				EnableAutoCommit: new(true),
				ControlSubject:   testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeries(written), telem.NewSeries(values),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			if repeats {
				overwrite(disk, *index, unique, stored)
			}
			second += step * (1 + r.IntN(3))
		}
	}

	// outputs returns the values of key in fr with their stamps.
	outputs := func(fr frame.Frame, key channel.Key) []output {
		GinkgoHelper()
		var out []output
		for i, k := range fr.RawKeys() {
			if k != key || fr.ShouldExcludeRaw(i) {
				continue
			}
			times := MustBeOk(fr.Time(i)).Unmarshal[telem.TimeStamp]()
			values := fr.RawSeriesAt(i).Unmarshal[float32]()
			Expect(times).To(HaveLen(len(values)))
			for j, v := range values {
				out = append(out, output{at: times[j], value: v})
			}
		}
		return out
	}

	DescribeTable("Should give each output of a read of all of it once, in order",
		func(ctx SpecContext, shape string, repeats bool, expressions ...string) {
			full := 0
			for trial := range trials {
				var (
					r      = rand.New(rand.NewPCG(uint64(trial), 7))
					prefix = fmt.Sprintf("page_%s_%d", shape, trial)
					keys   []channel.Key
				)
				fill(ctx, r, prefix+"_a", 1, repeats)
				fill(ctx, r, prefix+"_b", 4, repeats)
				for i, e := range expressions {
					keys = append(keys, MustSucceed(creator.Create(
						ctx,
						calctestutil.Calculation{
							Name:       fmt.Sprintf("%s_c%d", prefix, i),
							Expression: "return " + fmt.Sprintf(e, prefix),
						},
					)).Key())
				}
				whole := make(map[channel.Key][]output)
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys: keys, Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				for iter.Next(iterator.AutoSpan) {
					for _, key := range keys {
						whole[key] = append(whole[key], outputs(iter.Value(), key)...)
					}
				}
				Expect(iter.Close()).To(Succeed())
				for _, size := range []int64{1, 2, 3, 5, 8, 1000} {
					paged := make(map[channel.Key][]output)
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys: keys, Bounds: telem.TimeRangeMax, ChunkSize: size,
					}))
					Expect(iter.SeekLast()).To(BeTrue())
					for iter.Prev(iterator.AutoSpan) {
						for _, key := range keys {
							page := outputs(iter.Value(), key)
							Expect(len(page)).To(BeNumerically("<=", size))
							if len(page) == int(size) {
								full++
							}
							paged[key] = slices.Concat(page, paged[key])
						}
					}
					Expect(iter.Error()).To(Succeed())
					Expect(iter.Close()).To(Succeed())
					for i, key := range keys {
						Expect(paged[key]).To(Equal(whole[key]), fmt.Sprintf(
							"trial %d, chunk size %d, calculation %d", trial, size, i,
						))
					}
				}
			}
			// Most pages have to end at the chunk size, or the case proves nothing.
			Expect(full).To(BeNumerically(">", 10*trials))
		},
		Entry("of one input", "one", false, "%[1]s_a * 2"),
		Entry("of one input that repeats stamps", "one_eq", true, "%[1]s_a * 2"),
		Entry("of two inputs", "two", false, "%[1]s_a + %[1]s_b * 100"),
		Entry("of two inputs that repeat stamps", "two_eq", true,
			"%[1]s_a + %[1]s_b * 100"),
		Entry("of a chain, beside what it reads, of inputs that repeat stamps",
			"chain_eq", true, "%[1]s_a + %[1]s_b * 100", "%[1]s_c0 * 2"),
	)
})
