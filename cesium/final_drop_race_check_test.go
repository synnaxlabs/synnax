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
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a write of data at the last stamps while the clock ends its "+
	"stretch", func() {
	DescribeTable("Should store each sample that the clock stamped", func(
		ctx SpecContext,
		end func(context.Context, *cesium.DB, *cesium.Writer, cesium.ChannelKey),
	) {
		disk := fstestutil.Intercept(xfs.NewMem())
		db, _ := waitCheckOpen(ctx, disk)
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

		// The write finds one stamp, and stops at its first read of a segment. The
		// clock stamps the other two samples and ends its stretch meanwhile.
		held := disk.Hold(nth(1, segmentRead))
		written := make(chan error, 1)
		go func() {
			_, _, err := w.Write(
				ctx,
				telem.UnaryFrame(data, telem.NewSeriesV[int64](1, 2, 3)),
				nil,
			)
			written <- err
		}()
		Eventually(held.Held).Should(BeClosed())
		writeStamps(ctx, clock, idx, 11, 12)
		end(ctx, db, clock, idx)
		held.Release()
		Eventually(written).Should(Receive(BeNil()))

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
