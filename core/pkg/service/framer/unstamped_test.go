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
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Values written before their stamps", func() {
	create := func(ctx SpecContext) (idx, data channel.Channel) {
		GinkgoHelper()
		idx = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &idx)
		})).To(Succeed())
		data = channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float64T,
			LocalIndex: idx.LocalKey,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		return idx, data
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

	It("Should return the count of the values on the Close of a writer of data "+
		"when no writer of the index writes stamps", func(ctx SpecContext) {
		_, data := create(ctx)
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{data.Key()},
			Start:          telem.SecondTS,
			ControlSubject: testSubject,
		}))
		Expect(w.Write(values(data.Key(), 40))).To(BeTrue())
		Expect(w.Close()).To(SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(ContainSubstring("count 40")),
		))
		Expect(stored(ctx, data.Key())).To(BeZero())
	})

	It("Should return the count of the values on the Close of a writer whose "+
		"data key a handoff moves before its first stamp", func(ctx SpecContext) {
		idx, data := create(ctx)
		open := func(name string, auth control.Authority, keys ...channel.Key) *framer.Writer {
			GinkgoHelper()
			return MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          telem.SecondTS,
				ControlSubject: control.Subject{Key: name, Name: name},
				Authorities:    []control.Authority{auth},
			}))
		}
		// The second writer writes the data alone, so the handoff back to the first
		// moves the data key without the index.
		first := open("first", 100, idx.Key(), data.Key())
		second := open("second", 200, data.Key())
		Expect(second.Write(values(data.Key(), 40))).To(BeTrue())
		Expect(second.SetAuthority(framer.WriterConfig{
			Keys:        channel.Keys{data.Key()},
			Authorities: []control.Authority{0},
		})).To(Succeed())
		Expect(second.Close()).To(SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(ContainSubstring("count 40")),
		))
		Expect(first.Close()).To(Succeed())
		Expect(stored(ctx, data.Key())).To(BeZero())
	})

	DescribeTable("Should store every value that writers with default settings "+
		"write before the stamps of their index, or return an error",
		func(ctx SpecContext, bulk, dataClosesFirst bool) {
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				LocalIndex: idx.LocalKey,
			}
			text := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.StringT,
				LocalIndex: idx.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := channelSvc.NewWriter(tx)
				if err := w.Create(ctx, &data); err != nil {
					return err
				}
				return w.Create(ctx, &text)
			})).To(Succeed())
			at := func(i int) telem.TimeStamp {
				return telem.TimeStamp(i+1) * telem.SecondTS
			}
			// Both writers use the default settings, as every client does.
			open := func(keys ...channel.Key) *framer.Writer {
				GinkgoHelper()
				return MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           keys,
					Start:          at(0),
					ControlSubject: testSubject,
				}))
			}
			dw, iw := open(data.Key(), text.Key()), open(idx.Key())
			textAt := func(i int) string { return strconv.Itoa(i) + strings.Repeat("x", i%5) }
			const count = 40
			refused := 0
			writeTo := func(w *framer.Writer, fr frame.Frame) {
				GinkgoHelper()
				ok, err := w.Write(fr)
				if err != nil || !ok {
					refused++
				}
			}
			writeData := func(i int) {
				writeTo(dw, frame.NewMulti(
					[]channel.Key{data.Key(), text.Key()},
					[]telem.Series{
						telem.NewSeriesV(float64(i)),
						telem.NewSeriesV(textAt(i)),
					},
				))
			}
			writeStamp := func(i int) {
				writeTo(iw, frame.NewUnary(idx.Key(), telem.NewSeriesV(at(i))))
			}
			if bulk {
				for i := range count {
					writeData(i)
				}
				for i := range count {
					writeStamp(i)
				}
			} else {
				for i := range count {
					writeData(i)
					writeStamp(i)
				}
			}
			var dataErr, indexErr error
			if dataClosesFirst {
				dataErr = dw.Close()
				indexErr = iw.Close()
			} else {
				indexErr = iw.Close()
				dataErr = dw.Close()
			}
			stored := func() int {
				it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
					Keys:   channel.Keys{data.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				n := 0
				for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
					framer.IteratorAutoSpan,
				) {
					for _, s := range it.Value().Get(data.Key()).Series {
						n += int(s.Len())
					}
				}
				Expect(it.Close()).To(Succeed())
				return n
			}
			n := stored()
			for deadline := time.Now().Add(2 * time.Second); n < count &&
				time.Now().Before(deadline); n = stored() {
				time.Sleep(50 * time.Millisecond)
			}
			GinkgoWriter.Printf(
				"RESULT bulk=%t dataClosesFirst=%t written=%d stored=%d "+
					"refusedWrites=%d dataClose=%v indexClose=%v\n",
				bulk, dataClosesFirst, count, n, refused, dataErr, indexErr,
			)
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
			Expect(indexErr).ToNot(HaveOccurred())
			// The data writer can close before the writes of the index reach storage,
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
		Entry("interleaved, the index writer closes first", false, false),
		Entry("all data first, the data writer closes first", true, true),
		Entry("all data first, the index writer closes first", true, false),
	)
})
