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
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer of data that starts on uncommitted stamps", func() {
	var (
		db     *cesium.DB
		idx, d cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	setupOn := func(ctx SpecContext, fsys fs.FS, opts ...cesium.Option) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, fsys, opts...)
		idx, d = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: d, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	}
	setup := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		setupOn(ctx, fs.NewMem(), opts...)
	}
	open := func(ctx SpecContext, key cesium.ChannelKey, start int) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:         []cesium.ChannelKey{key},
			Clock:            idx,
			Start:            telem.TimeStamp(start) * telem.SecondTS,
			EnableAutoCommit: new(false),
		}))
	}
	// stamp writes the stamps of the seconds from s, and data the samples of those
	// seconds, each equal to its second.
	stamp := func(ctx SpecContext, w *cesium.Writer, s ...int64) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(s))
		for i, v := range s {
			stamps[i] = telem.TimeStamp(v)
		}
		mustWrite(ctx, w, telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(stamps...)))
	}
	data := func(ctx SpecContext, w *cesium.Writer, s ...int64) {
		GinkgoHelper()
		mustWrite(ctx, w, telem.UnaryFrame(d, telem.NewSeriesV(s...)))
	}
	// expectEach expects a read of each second from s to e to give that second.
	expectEach := func(ctx SpecContext, s, e int) {
		GinkgoHelper()
		for sec := s; sec <= e; sec++ {
			series := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(sec, sec+1), d)).
				Get(d)
			Expect(series.Series).To(HaveLen(1), "second %d", sec)
			Expect(series.Series[0].Unmarshal[int64]()).To(
				Equal([]int64{int64(sec)}),
				"second %d",
				sec,
			)
		}
	}
	closeAll := func(ctx SpecContext, ws ...*cesium.Writer) {
		GinkgoHelper()
		for _, w := range ws {
			Expect(w.Close(ctx)).To(Succeed())
		}
	}

	DescribeTable(
		"Should store each sample at its own stamp",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			clock, w := open(ctx, idx, 10), open(ctx, d, 10)
			for _, s := range []int64{10, 12} {
				stamp(ctx, clock, s, s+1)
				data(ctx, w, s, s+1)
				mustCommit(ctx, clock)
				mustCommit(ctx, w)
			}
			closeAll(ctx, clock, w)
			expectEach(ctx, 10, 13)
		},
		Entry("in the old layout"),
		Entry("in the pointer log layout", cesium.WithPointerLog()),
	)

	DescribeTable(
		"Should store each sample at its own stamp when the data starts on stamps "+
			"written after a commit of the clock",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			clock := open(ctx, idx, 10)
			stamp(ctx, clock, 10, 11)
			mustCommit(ctx, clock)
			stamp(ctx, clock, 12, 13)
			w := open(ctx, d, 12)
			data(ctx, w, 12, 13)
			mustCommit(ctx, clock)
			mustCommit(ctx, w)
			closeAll(ctx, clock, w)
			expectEach(ctx, 12, 13)
		},
		Entry("in the old layout"),
		Entry("in the pointer log layout", cesium.WithPointerLog()),
	)

	DescribeTable(
		"Should store samples that start past the uncommitted stamps on the next "+
			"stamps of the clock",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			clock := open(ctx, idx, 10)
			stamp(ctx, clock, 10, 11)
			w := open(ctx, d, 12)
			data(ctx, w, 12, 13)
			stamp(ctx, clock, 12, 13)
			mustCommit(ctx, clock)
			mustCommit(ctx, w)
			closeAll(ctx, clock, w)
			expectEach(ctx, 12, 13)
		},
		Entry("in the old layout"),
		Entry("in the pointer log layout", cesium.WithPointerLog()),
	)

	It("Should report a failed read of the uncommitted stamps and store no sample "+
		"under another stamp", func(ctx SpecContext) {
		faulty := WrapFaultyFS(fs.NewMem())
		errs := make(chan error, 16)
		setupOn(ctx, faulty, cesium.WithPointerLog(), cesium.WithErrorHandler(
			func(err error) {
				select {
				case errs <- err:
				default:
				}
			},
		))
		clock := open(ctx, idx, 10)
		stamp(ctx, clock, 10, 11)
		w := open(ctx, d, 10)
		faulty.SetOptions(WithFailReadAt())
		data(ctx, w, 10, 11)
		faulty.SetOptions()
		Expect(errs).To(Receive(SatisfyAll(
			MatchError(ErrFault),
			MatchError(ContainSubstring("did not commit")),
		)))
		stamp(ctx, clock, 12, 13)
		mustCommit(ctx, clock)
		mustCommit(ctx, w)
		closeAll(ctx, clock)
		Expect(w.Close(ctx)).To(SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(ContainSubstring("count 2")),
		))
		series := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(10, 14), d)).Get(d)
		Expect(series.Series).To(BeEmpty())
	})
})
