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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a writer of data whose start the clock wrote and did not "+
	"commit yet", func() {
	// Every client commits each write of the clock by default, so the stamps are
	// visible before the write returns. With no such commit, the data takes the stamps
	// after the written ones, so a commit finds another stamp at its start and stores
	// nothing.
	DescribeTable("Should store the samples when each write of the clock commits, and "+
		"otherwise drop them with one report", func(
		ctx SpecContext,
		autoCommit bool,
		want []int64,
		reported types.GomegaMatcher,
		opts ...cesium.Option,
	) {
		var reports []error
		db := openDBOnFS(ctx, xfs.NewMem(), append(opts, cesium.WithErrorHandler(
			func(err error) { reports = append(reports, err) },
		))...)
		stop := StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, idx, data, telem.Int64T)
		open := func(key cesium.ChannelKey) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: []cesium.ChannelKey{key},
				Start:    10 * telem.SecondTS,
				// The writer of data commits by hand in each case.
				EnableAutoCommit: new(autoCommit && key == idx),
			}))
		}
		clock, w := open(idx), open(data)
		MustSucceed2(clock.Write(
			ctx,
			telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(10, 11)),
			nil,
		))
		write := func(v ...int64) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(data, telem.NewSeries(v)), nil))
		}
		write(10, 11)
		MustSucceed2(clock.Commit(ctx, nil))
		MustSucceed2(w.Commit(ctx, nil))
		writeStamps(ctx, clock, idx, 12, 13)
		write(12, 13)
		MustSucceed2(w.Commit(ctx, nil))
		// The close of the clock makes its stamps durable, which the close of the data
		// needs.
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		Expect(waitCheckValues(ctx, db, data)).To(Equal(want))
		// Each stored sample is at the stamp of its own write.
		for _, v := range want {
			at := telem.TimeStamp(v) * telem.SecondTS
			var got []int64
			for _, s := range MustSucceed(db.Read(
				ctx,
				at.SpanRange(telem.Second),
				data,
			)).Get(data).Series {
				got = append(got, s.Unmarshal[int64]()...)
			}
			Expect(got).To(Equal([]int64{v}))
		}
		Expect(reports).To(reported)
	},
		Entry("old layout, no commit", false, []int64{10, 11, 12, 13}, BeEmpty()),
		Entry(
			"pointer log, a commit of each write",
			true,
			[]int64{10, 11, 12, 13},
			BeEmpty(),
			cesium.WithPointerLog(),
		),
		Entry(
			"pointer log, no commit",
			false,
			nil,
			ConsistOf(SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				MatchError(ContainSubstring("dropped 4 of the samples")),
			)),
			cesium.WithPointerLog(),
		),
	)
})
