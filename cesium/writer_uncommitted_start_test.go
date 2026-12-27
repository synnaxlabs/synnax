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
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer of data that opens before the stamps at its start", func() {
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
	}
	setup := func(ctx SpecContext) {
		GinkgoHelper()
		setupOn(ctx, fs.NewMem())
	}
	open := func(ctx SpecContext, key cesium.ChannelKey, start int) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:         []cesium.ChannelKey{key},
			Types:            testutil.Types(withIndex(idx, d, telem.Int64T)...),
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

	It("Should store each sample at its own stamp", func(ctx SpecContext) {
		setup(ctx)
		clock, w := open(ctx, idx, 10), open(ctx, d, 10)
		for _, s := range []int64{10, 12} {
			stamp(ctx, clock, s, s+1)
			mustCommit(ctx, clock)
			data(ctx, w, s, s+1)
			mustCommit(ctx, w)
		}
		closeAll(ctx, clock, w)
		expectEach(ctx, 10, 13)
	})

	It("Should refuse the samples of a start that the clock wrote and did not commit, "+
		"and store each at its own stamp after the commit", func(ctx SpecContext) {
		setup(ctx)
		clock := open(ctx, idx, 10)
		stamp(ctx, clock, 10, 11)
		mustCommit(ctx, clock)
		stamp(ctx, clock, 12, 13)
		w := open(ctx, d, 12)
		samples := telem.UnaryFrame(d, telem.NewSeriesV[int64](12, 13))
		Expect(w.Write(ctx, samples, nil)).Error().To(SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(ContainSubstring("channel <%d>: clock <%d>:", d, idx)),
		))
		mustCommit(ctx, clock)
		mustWrite(ctx, w, samples)
		mustCommit(ctx, w)
		closeAll(ctx, clock, w)
		expectEach(ctx, 12, 13)
	})

	It("Should fail a write whose read of the stamps fails, and store each sample at "+
		"its own stamp in the next write", func(ctx SpecContext) {
		faulty := WrapFaultyFS(fs.NewMem())
		setupOn(ctx, faulty)
		clock := open(ctx, idx, 10)
		stamp(ctx, clock, 10, 11, 12)
		mustCommit(ctx, clock)
		w := open(ctx, d, 11)
		samples := telem.UnaryFrame(d, telem.NewSeriesV[int64](11, 12))
		faulty.SetOptions(WithFailReadAt())
		Expect(w.Write(ctx, samples, nil)).Error().To(SatisfyAll(
			MatchError(ErrFault),
			MatchError(ContainSubstring("channel <%d>", d)),
		))
		faulty.SetOptions()
		mustCommit(ctx, w)
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, d)).Get(d).Series).
			To(BeEmpty())
		mustWrite(ctx, w, samples)
		mustCommit(ctx, w)
		closeAll(ctx, clock, w)
		expectEach(ctx, 11, 12)
	})
})
