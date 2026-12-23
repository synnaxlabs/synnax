// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"fmt"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Values written before their stamps", func() {
	create := func(ctx SpecContext, dt telem.DataType) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: UniqueChannelName(), DataType: dt}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	at := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	// openSource opens a writer of a new channel with default settings, commits the
	// sample of the channel at at(0), and returns the writer, a function that writes
	// the sample at at(i), and the channel.
	openSource := func(ctx SpecContext) (*framer.Writer, func(i int), channel.Channel) {
		GinkgoHelper()
		source := create(ctx, telem.Float64T)
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{source.Key()},
			Start:          at(0),
			ControlSubject: testSubject,
		}))
		write := func(i int) {
			GinkgoHelper()
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[source.Key()], source.Key()},
				[]telem.Series{telem.NewSeriesV(at(i)), telem.NewSeriesV(float64(i))},
			))).To(BeTrue())
		}
		write(0)
		MustCommit(w)
		return w, write, source
	}
	stored := func(ctx SpecContext, key channel.Key) int {
		GinkgoHelper()
		it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{key},
			Bounds: telem.TimeRangeMax,
		}))
		n := 0
		for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
			framer.IteratorAutoSpan,
		) {
			for _, s := range it.Value().Get(key).Series {
				n += int(s.Len())
			}
		}
		Expect(it.Close()).To(Succeed())
		return n
	}
	values := func(key channel.Key, count int) frame.Frame {
		v := make([]float64, count)
		for i := range v {
			v[i] = float64(i)
		}
		return frame.NewUnary(key, telem.NewSeriesV(v...))
	}

	It("Should return the count of the values with no stamps on the Close of a "+
		"writer that takes the stamps of a channel, and what to do", func(ctx SpecContext) {
		sw, _, source := openSource(ctx)
		data := create(ctx, telem.Float64T)
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{data.Key()},
			TimeOf:         source.Key(),
			Start:          at(0),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(values(data.Key(), 41))).To(BeTrue())
		Expect(channelSvc.NameErrors(ctx, w.Close(), nil)).To(SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(ContainSubstring(fmt.Sprintf(
				"channel %q: count 40: dropped samples with no timestamps from "+
					"channel %q: write and commit its samples before you close this "+
					"writer",
				data.Name,
				source.Name,
			))),
		))
		Expect(sw.Close()).To(Succeed())
		Expect(stored(ctx, data.Key())).To(Equal(1))
	})

	DescribeTable("Should store every value that writers with default settings "+
		"write before the stamps of their source, or return an error",
		func(ctx SpecContext, bulk, dataClosesFirst bool) {
			// Both writers use the default settings, as every client does.
			sw, writeStamp, source := openSource(ctx)
			data, text := create(ctx, telem.Float64T), create(ctx, telem.StringT)
			dw := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{data.Key(), text.Key()},
				TimeOf:         source.Key(),
				Start:          at(0),
				ControlSubject: testSubject,
			}))
			textAt := func(i int) string { return strconv.Itoa(i) + strings.Repeat("x", i%5) }
			const count = 40
			writeData := func(i int) {
				Expect(dw.Write(frame.NewMulti(
					[]channel.Key{data.Key(), text.Key()},
					[]telem.Series{
						telem.NewSeriesV(float64(i)),
						telem.NewSeriesV(textAt(i)),
					},
				))).To(BeTrue())
			}
			if bulk {
				for i := range count {
					writeData(i)
				}
				for i := 1; i < count; i++ {
					writeStamp(i)
				}
			} else {
				for i := range count {
					writeData(i)
					if i > 0 {
						writeStamp(i)
					}
				}
			}
			var dataErr, sourceErr error
			if dataClosesFirst {
				dataErr = dw.Close()
				sourceErr = sw.Close()
			} else {
				sourceErr = sw.Close()
				dataErr = dw.Close()
			}
			n := stored(ctx, data.Key())
			// readsAtStamps expects each of the first n values at its own stamp, not
			// only in its order.
			readsAtStamps := func(n int) {
				GinkgoHelper()
				for i := range n {
					it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
						Keys:   channel.Keys{data.Key(), text.Key()},
						Bounds: at(i).Range(at(i) + 1),
					}))
					Expect(
						it.SeekFirst() && it.Next(framer.IteratorAutoSpan),
					).To(BeTrue())
					fr := it.Value()
					Expect(fr.Get(data.Key()).Series).
						To(ConsistOf(MatchSeriesDataV(float64(i))), "value %d", i)
					Expect(fr.Get(text.Key()).Series).
						To(ConsistOf(MatchSeriesDataV(textAt(i))), "value %d", i)
					Expect(it.Close()).To(Succeed())
				}
			}
			Expect(sourceErr).ToNot(HaveOccurred())
			// The data writer can close before the writes of the source reach storage,
			// so its Close counts each value that it could not store.
			if dataClosesFirst && n < count {
				Expect(dataErr).To(MatchError(cesium.ErrSamplesDropped))
				Expect(dataErr).To(MatchError(ContainSubstring(
					"count %d", count-n,
				)))
				readsAtStamps(n)
				return
			}
			Expect(dataErr).ToNot(HaveOccurred())
			Expect(n).To(Equal(count))
			readsAtStamps(n)
		},
		Entry("interleaved, the data writer closes first", false, true),
		Entry("interleaved, the source writer closes first", false, false),
		Entry("all data first, the data writer closes first", true, true),
		Entry("all data first, the source writer closes first", true, false),
	)
})
