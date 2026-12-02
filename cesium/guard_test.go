// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build invariants || race

package cesium_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Skip guard", func() {
	var (
		db    *cesium.DB
		index cesium.ChannelKey
		w     *cesium.Writer
		fr    cesium.Frame
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		index = GenerateChannelKey()
		data := GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: index, DataType: telem.Int64T},
		)).To(Succeed())
		keys := []cesium.ChannelKey{index, data}
		w = DeferClose(MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Start:    10 * telem.SecondTS,
		})))
		fr = telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
		})
	})

	It("Should panic when a skip calls RetrieveChannel", func(ctx SpecContext) {
		skip := func(cesium.ChannelKey) bool {
			MustSucceed(db.RetrieveChannel(ctx, index))
			return false
		}
		Expect(func() { MustSucceed2(w.Write(ctx, fr, skip)) }).
			To(PanicWith("cesium: a skip predicate called into Cesium"))
	})

	It("Should panic when a skip calls Commit", func(ctx SpecContext) {
		mustWrite(ctx, w, fr)
		skip := func(cesium.ChannelKey) bool {
			mustCommit(ctx, w)
			return false
		}
		Expect(func() { MustSucceed2(w.Commit(ctx, skip)) }).
			To(PanicWith("cesium: a skip predicate called into Cesium"))
	})

	It("Should panic when an end of domain skip calls RetrieveChannel", func(
		ctx SpecContext,
	) {
		mustWrite(ctx, w, fr)
		skip := func(cesium.ChannelKey) bool {
			MustSucceed(db.RetrieveChannel(ctx, index))
			return false
		}
		Expect(func() { MustSucceed(w.EndDomain(ctx, skip, index)) }).
			To(PanicWith("cesium: a skip predicate called into Cesium"))
	})

	DescribeTable(
		"Should panic when a skip calls a database entry point",
		func(ctx SpecContext, call func(context.Context)) {
			skip := func(cesium.ChannelKey) bool {
				call(ctx)
				return false
			}
			Expect(func() { MustSucceed2(w.Write(ctx, fr, skip)) }).
				To(PanicWith("cesium: a skip predicate called into Cesium"))
		},
		Entry("Close", func(context.Context) { Expect(db.Close()).To(Succeed()) }),
		Entry("Run", func(ctx context.Context) {
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			Expect(db.Run(canceled)).To(Succeed())
		}),
		Entry("OnHistoryChange", func(context.Context) {
			db.OnHistoryChange(func(context.Context, cesium.HistoryChange) {})
		}),
		Entry("WriteSeries", func(ctx context.Context) {
			Expect(db.WriteSeries(
				ctx,
				index,
				10*telem.SecondTS,
				telem.NewSeriesSecondsTSV(12),
			)).To(Succeed())
		}),
	)

	It("Should pass a skip that makes no call", func(ctx SpecContext) {
		skip := func(cesium.ChannelKey) bool { return false }
		written, skipped := MustSucceed2(w.Write(ctx, fr, skip))
		Expect(skipped).To(BeFalse())
		Expect(written.Count()).To(Equal(2))
		end, skipped := MustSucceed2(w.Commit(ctx, skip))
		Expect(skipped).To(BeFalse())
		Expect(end).To(Equal(11*telem.SecondTS + 1))
	})

	It(
		"Should let another goroutine call into Cesium while a skip runs",
		func(ctx SpecContext) {
			skip := func(cesium.ChannelKey) bool {
				retrieved := make(chan cesium.Channel, 1)
				go func() {
					defer GinkgoRecover()
					retrieved <- MustSucceed(db.RetrieveChannel(ctx, index))
				}()
				Eventually(retrieved).Should(Receive())
				return false
			}
			written, skipped := MustSucceed2(w.Write(ctx, fr, skip))
			Expect(skipped).To(BeFalse())
			Expect(written.Count()).To(Equal(2))
		},
	)
})
