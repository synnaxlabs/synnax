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
		func(ctx SpecContext, bulk, dataClosesFirst bool) {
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
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				LocalIndex: idx.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
			at := func(i int) telem.TimeStamp {
				return telem.TimeStamp(i+1) * telem.SecondTS
			}
			// Both writers use the default settings, as every client does.
			open := func(key channel.Key) *framer.Writer {
				GinkgoHelper()
				return MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{key},
					Start:          at(0),
					ControlSubject: testSubject,
				}))
			}
			dw, iw := open(data.Key()), open(idx.Key())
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
				writeTo(dw, frame.NewUnary(data.Key(), telem.NewSeriesV(float64(i))))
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
			// Value i belongs at stamp i, so each stamp must hold its own value or none.
			var wrong []string
			for i := range count {
				it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
					Keys:   channel.Keys{data.Key()},
					Bounds: at(i).SpanRange(telem.Nanosecond),
				}))
				var got []float64
				for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
					framer.IteratorAutoSpan,
				) {
					for _, s := range it.Value().Get(data.Key()).Series {
						got = append(got, s.Unmarshal[float64]()...)
					}
				}
				Expect(it.Close()).To(Succeed())
				if len(got) > 1 || (len(got) == 1 && got[0] != float64(i)) {
					wrong = append(wrong, fmt.Sprintf("stamp %d holds %v", i, got))
				}
			}
			mu.Lock()
			dropped := strings.Join(reports, " ; ")
			mu.Unlock()
			GinkgoWriter.Printf(
				"RESULT bulk=%t dataClosesFirst=%t written=%d stored=%d "+
					"refusedWrites=%d dataClose=%v indexClose=%v dropReports=[%s] "+
					"wrongPlaces=%v\n",
				bulk, dataClosesFirst, count, n, refused, dataErr, indexErr, dropped,
				wrong,
			)
			Expect(wrong).To(BeEmpty())
			if n < count {
				Expect(dataErr).To(SatisfyAll(
					MatchError(cesium.ErrSamplesDropped),
					MatchError(ContainSubstring(fmt.Sprintf("count %d", count-n))),
				), "the writers stored %d of %d values", n, count)
			}
			Expect(n).To(Equal(count))
		},
		Entry("interleaved, the data writer closes first", false, true),
		Entry("interleaved, the index writer closes first", false, false),
		Entry("all data first, the data writer closes first", true, true),
		Entry("all data first, the index writer closes first", true, false),
	)
})
