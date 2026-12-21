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
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Unstamped check", func() {
	DescribeTable("Should store every value that writers with default settings "+
		"write before the stamps of their index, or return an error",
		func(ctx SpecContext, bulk, dataClosesFirst, commitIndex, mayCount bool) {
			var (
				mu      sync.Mutex
				reports []string
			)
			handle := func(err error) {
				if errors.Is(err, cesium.ErrSamplesDropped) {
					mu.Lock()
					reports = append(reports, err.Error())
					mu.Unlock()
				}
			}
			layer := storagetestutil.OpenLayer(
				ctx,
				storage.LayerConfig{ErrorHandler: handle},
			)
			DeferCleanup(layer.Close)
			node := testutil.OpenNode(
				ctx,
				distribution.LayerConfig{Storage: layer.Layer},
			)
			DeferCleanup(node.Close)
			cfg := newFramerConfig(ctx, node)
			channelSvc := cfg.Channel
			framerSvc := MustOpen(framer.OpenService(ctx, cfg))
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			// Two data channels in one writer: a writer of one channel can hide a
			// fault in how the writer places the channels after the first.
			data := make([]channel.Channel, 2)
			dataKeys := make(channel.Keys, len(data))
			for k := range data {
				data[k] = channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float64T,
					LocalIndex: idx.LocalKey,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &data[k])
				})).To(Succeed())
				dataKeys[k] = data[k].Key()
			}
			// Value i of channel k is 1000k plus i.
			value := func(k, i int) float64 { return float64(1000*k + i) }
			at := func(i int) telem.TimeStamp {
				return telem.TimeStamp(i+1) * telem.SecondTS
			}
			// Both writers use the default settings, as every client does.
			open := func(keys channel.Keys) *framer.Writer {
				GinkgoHelper()
				return MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           keys,
					Start:          at(0),
					ControlSubject: testSubject,
				}))
			}
			dw, iw := open(dataKeys), open(channel.Keys{idx.Key()})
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
				series := make([]telem.Series, len(data))
				for k := range data {
					series[k] = telem.NewSeriesV(value(k, i))
				}
				writeTo(dw, frame.NewMulti(dataKeys, series))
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
			if commitIndex {
				_, ok := MustSucceed2(iw.Commit())
				Expect(ok).To(BeTrue())
			}
			var dataErr, indexErr error
			if dataClosesFirst {
				dataErr = dw.Close()
				indexErr = iw.Close()
			} else {
				indexErr = iw.Close()
				dataErr = dw.Close()
			}
			read := func(key channel.Key, bounds telem.TimeRange) []float64 {
				GinkgoHelper()
				it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
					Keys:   channel.Keys{key},
					Bounds: bounds,
				}))
				var got []float64
				for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
					framer.IteratorAutoSpan,
				) {
					for _, s := range it.Value().Get(key).Series {
						got = append(got, s.Unmarshal[float64]()...)
					}
				}
				Expect(it.Close()).To(Succeed())
				return got
			}
			stored := func() []int {
				out := make([]int, len(data))
				for k, key := range dataKeys {
					out[k] = len(read(key, telem.TimeRangeMax))
				}
				return out
			}
			full := func(n []int) bool { return slices.Min(n) == count }
			n := stored()
			for deadline := time.Now().Add(2 * time.Second); !full(n) &&
				time.Now().Before(deadline); n = stored() {
				time.Sleep(50 * time.Millisecond)
			}
			// Value i belongs at stamp i, so each stamp holds its own value or none.
			var wrong []string
			for k, key := range dataKeys {
				for i := range count {
					got := read(key, at(i).SpanRange(telem.Nanosecond))
					if len(got) > 1 || (len(got) == 1 && got[0] != value(k, i)) {
						wrong = append(wrong, fmt.Sprintf(
							"channel %d stamp %d holds %v, not %v",
							k,
							i,
							got,
							value(k, i),
						))
					}
				}
			}
			mu.Lock()
			dropped := strings.Join(reports, " ; ")
			mu.Unlock()
			GinkgoWriter.Printf(
				"RESULT bulk=%t dataClosesFirst=%t written=%d stored=%d "+
					"refusedWrites=%d dataClose=%v indexClose=%v dropReports=[%s] "+
					"wrongPlaces=%v\n",
				bulk,
				dataClosesFirst,
				count,
				n,
				refused,
				dataErr,
				indexErr,
				dropped,
				wrong,
			)
			Expect(wrong).To(BeEmpty())
			if !mayCount {
				Expect(dataErr).ToNot(HaveOccurred())
				Expect(n).To(HaveEach(count))
				return
			}
			// The data Close places held samples only on the stamps committed at that
			// moment, and counts the rest in its error.
			for k := range data {
				if n[k] < count {
					lost := fmt.Sprintf("count %d", count-n[k])
					Expect(dataErr).To(SatisfyAll(
						MatchError(cesium.ErrSamplesDropped),
						MatchError(ContainSubstring(lost)),
					), "channel %d stored %d of %d values", k, n[k], count)
				}
			}
			if slices.Min(n) == count {
				Expect(dataErr).ToNot(HaveOccurred())
			}
		},
		Entry(
			"interleaved, the data writer closes before the index writer commits",
			false, true, false, true,
		),
		Entry(
			"interleaved, the index writer commits, then the data writer closes",
			false, true, true, false,
		),
		Entry("interleaved, the index writer closes first", false, false, false, false),
		Entry(
			"all data first, the data writer closes before the index writer commits",
			true, true, false, true,
		),
		Entry(
			"all data first, the index writer commits, then the data writer closes",
			true, true, true, false,
		),
		Entry(
			"all data first, the index writer closes first",
			true, false, false, false,
		),
	)
})
