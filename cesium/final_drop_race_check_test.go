// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a commit of data past the stamps while the clock ends its "+
	"stretch", func() {
	DescribeTable("Should store each sample that the clock stamped", func(
		ctx SpecContext,
		end func(context.Context, *cesium.DB, *cesium.Writer, cesium.ChannelKey),
	) {
		hold := newSegReadHold()
		db, _ := waitCheckOpen(ctx, segReadHoldFS{FS: xfs.NewMem(), h: hold})
		DeferCleanup(hold.unhold)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    10 * telem.SecondTS,
			Types:    types,
		}))
		writeStamps(ctx, clock, idx, 10)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{data},
			Start:    10 * telem.SecondTS,
			Types:    types,
		}))
		MustSucceed2(w.Write(
			ctx,
			telem.UnaryFrame(data, telem.NewSeriesV[int64](1, 2, 3)),
			nil,
		))

		// The commit finds one stamp, and stops at its first read of a segment. The
		// clock stamps the other two samples and ends its stretch meanwhile.
		hold.arm()
		committed := make(chan error, 1)
		go func() {
			_, _, err := w.Commit(ctx, nil)
			committed <- err
		}()
		Eventually(hold.held).Should(BeClosed())
		writeStamps(ctx, clock, idx, 11, 12)
		end(ctx, db, clock, idx)
		hold.unhold()
		Eventually(committed).Should(Receive(BeNil()))

		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(waitCheckValues(ctx, db, data)).To(Equal([]int64{1, 2, 3}))
	},
		Entry("at an end of the domain and a later write", func(
			ctx context.Context,
			_ *cesium.DB,
			clock *cesium.Writer,
			idx cesium.ChannelKey,
		) {
			GinkgoHelper()
			MustSucceed(clock.EndDomain(ctx, nil))
			writeStamps(ctx, clock, idx, 20)
			Expect(clock.Close(ctx)).To(Succeed())
		}),
		Entry("at a close and the write of the next session", func(
			ctx context.Context,
			db *cesium.DB,
			clock *cesium.Writer,
			idx cesium.ChannelKey,
		) {
			GinkgoHelper()
			Expect(clock.Close(ctx)).To(Succeed())
			next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    20 * telem.SecondTS,
				Types: testutil.Types(testutil.Channel{
					Key: idx, IsIndex: true, DataType: telem.TimestampT,
				}),
			}))
			writeStamps(ctx, next, idx, 20)
			Expect(next.Close(ctx)).To(Succeed())
		}),
	)
})

// writeStamps writes and commits the stamps of clock at seconds with w.
func writeStamps(
	ctx context.Context,
	w *cesium.Writer,
	clock cesium.ChannelKey,
	seconds ...telem.TimeStamp,
) {
	GinkgoHelper()
	MustSucceed2(w.Write(
		ctx,
		telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(seconds...)),
		nil,
	))
	MustSucceed2(w.Commit(ctx, nil))
}
