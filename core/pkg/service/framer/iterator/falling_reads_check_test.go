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
	"bytes"
	"fmt"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A writer refuses stamps that fall, but a store of an older release can hold them.
// Each
// entry reads three domains, and the stamps of the first one fall and pass the start of
// the second.
var _ = Describe("Check: a read of calculations over stored stamps that fall", func() {
	DescribeTable("Should end, and give each stored sample once",
		func(ctx SpecContext, chunk int64) {
			disk := fs.NewMem()
			store := DeferClose(storagetestutil.OpenLayer(
				GinkgoT().Context(),
				storage.LayerConfig{TSFS: disk},
			))
			node := testutil.NewNode(
				ctx,
				distribution.LayerConfig{Storage: store.Layer},
			)
			iteratorSvc, channelSvc, calcSvc := openServices(ctx, node)
			creator := calctestutil.Creator{
				DB: node.DB, Channel: channelSvc, Calculation: calcSvc,
			}
			index := channel.Channel{
				Name: "fall_time", DataType: telem.TimestampT, IsIndex: true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &index)
			in := channel.Channel{
				Name: "fall", DataType: telem.Float32T, LocalIndex: index.LocalKey,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &in)
			var stored []float32
			for _, domain := range [][]float64{span(1, 6), span(20, 24), span(50, 53)} {
				values := make([]float32, len(domain))
				for i, s := range domain {
					values[i] = float32(s)
				}
				stored = append(stored, values...)
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{index.Key(), in.Key()},
					Start:            secs(domain[0]),
					EnableAutoCommit: new(true),
					ControlSubject:   control.Subject{Name: "fall", Key: "fall"},
				}))
				Expect(MustSucceed(w.Write(frame.NewMulti(
					channel.Keys{index.Key(), in.Key()},
					[]telem.Series{
						telem.NewSeries(stampsAt(domain...)), telem.NewSeries(values),
					},
				)))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			// The stamps of the first domain become 1, 2, 30, 31, 5, and 6.
			dir := MustSucceed(disk.Sub("cesium/" + index.Key().String()))
			changed := 0
			for _, info := range MustSucceed(dir.List("")) {
				at := bytes.Index(
					MustSucceed(fs.ReadFile(dir, info.Name())),
					telem.NewSeries(stampsAt(span(1, 6)...)).Data,
				)
				if at < 0 {
					continue
				}
				changed++
				file := MustSucceed(dir.Open(info.Name(), os.O_RDWR))
				MustSucceed(file.WriteAt(
					telem.NewSeries(stampsAt(1, 2, 30, 31, 5, 6)).Data, int64(at),
				))
				Expect(file.Close()).To(Succeed())
			}
			Expect(changed).To(Equal(1))
			want := make(map[channel.Key][]float32)
			var keys channel.Keys
			for _, c := range []struct {
				name, expression string
				value            func(float32) float32
			}{
				{"double", "fall * 2", func(v float32) float32 { return 2 * v }},
				{"nested", "double + 1", func(v float32) float32 { return 2*v + 1 }},
				{"sibling", "fall + 7", func(v float32) float32 { return v + 7 }},
			} {
				ch := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       c.name,
					DataType:   telem.Float32T,
					Expression: "return " + c.expression,
				}))
				keys = append(keys, ch.Key())
				for _, v := range stored {
					want[ch.Key()] = append(want[ch.Key()], c.value(v))
				}
			}
			sets := []channel.Keys{keys, {keys[1], keys[0]}, {in.Key(), keys[1]}}
			want[in.Key()] = stored
			for _, key := range keys {
				sets = append(sets, channel.Keys{key})
			}
			for _, set := range sets {
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys: set, Bounds: telem.TimeRangeMax, ChunkSize: chunk,
				}))
				got := make(map[channel.Key][]float32)
				Expect(iter.SeekFirst()).To(BeTrue())
				steps := 0
				for ; steps < 100 && iter.Next(iterator.AutoSpan); steps++ {
					for _, key := range set {
						for _, s := range iter.Value().Get(key).Series {
							got[key] = append(got[key], s.Unmarshal[float32]()...)
						}
					}
				}
				Expect(iter.Error()).To(Succeed())
				Expect(iter.Close()).To(Succeed())
				Expect(steps).To(BeNumerically("<", 100), "%v", set)
				for _, key := range set {
					println(
						"ORDER",
						chunk,
						len(set),
						key.LocalKey(),
						fmt.Sprint(got[key]),
					)
					Expect(got[key]).To(ConsistOf(want[key]), "%v of %v", key, set)
				}
			}
		},
		Entry("in chunks of the default size", SpecTimeout(time.Minute), int64(0)),
		Entry("in chunks of 1", SpecTimeout(time.Minute), int64(1)),
		Entry("in chunks of 2", SpecTimeout(time.Minute), int64(2)),
		Entry("in chunks of 3", SpecTimeout(time.Minute), int64(3)),
		Entry("in chunks of 4", SpecTimeout(time.Minute), int64(4)),
		Entry("in chunks of 5", SpecTimeout(time.Minute), int64(5)),
		Entry("in chunks of 7", SpecTimeout(time.Minute), int64(7)),
		Entry("in chunks of 100", SpecTimeout(time.Minute), int64(100)),
	)
})
