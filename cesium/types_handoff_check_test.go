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
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a handoff to a writer of another data type", func() {
	var (
		disk      *fault.FS
		db        *cesium.DB
		idx, data cesium.ChannelKey
		first     *cesium.Writer
		next      *cesium.Writer
	)
	before := telem.NewSeriesV[float32](1.5, 2.5)
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		db = mustOpenDBOnFS(
			ctx,
			disk,
			cesium.WithPointerLog(),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		)
	})
	// hand syncs samples of before at 10 s and 11 s through first, and hands data to
	// next, a writer of the type of after. With whole, the clock moves too. Without it,
	// first also syncs the stamp of 20 s, with no sample of data.
	hand := func(ctx SpecContext, whole bool, after telem.Series) {
		GinkgoHelper()
		keys := []cesium.ChannelKey{idx, data}
		first = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(withIndex(idx, data, telem.Float32T)...),
			Clock:    idx,
			Channels: keys,
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, first, telem.MultiFrame(
			keys,
			[]telem.Series{telem.NewSeriesSecondsTSV(10, 11), before},
		))
		cfg := cesium.WriterConfig{
			Types:      testutil.Types(withIndex(idx, data, after.DataType)...),
			Clock:      idx,
			Channels:   keys,
			Start:      11*telem.SecondTS + 1,
			Inheriting: true,
		}
		if !whole {
			MustSucceed2(first.Write(ctx, telem.MultiFrame(
				keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(20),
					telem.NewSeriesV[float32](0),
				},
			), func(k cesium.ChannelKey) bool { return k == data }))
			cfg.Channels, cfg.Start = []cesium.ChannelKey{data}, 20*telem.SecondTS
		}
		MustSucceed2(first.Commit(ctx, nil))
		Expect(first.Sync(ctx)).To(Succeed())
		select {
		case <-first.SyncDue():
		default:
		}
		next = MustSucceed(db.OpenWriter(ctx, cfg))
		Expect(db.Handoff(ctx, idx, first, next)).To(Succeed())
	}
	// expectRead expects a DB on img to read before and then after, each in its type.
	expectRead := func(
		ctx SpecContext,
		img *fault.FS,
		after telem.Series,
		crash fault.CrashConfig,
	) {
		GinkgoHelper()
		image := openDBOnFS(
			ctx,
			img,
			cesium.WithPointerLog(),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		)
		stop := GoRun(ctx, image.Run)
		got := MustSucceed(image.Read(ctx, telem.TimeRangeMax, data)).Get(data).Series
		Expect(stop()).To(Succeed())
		Expect(image.Close(ctx)).To(Succeed())
		Expect(got).To(HaveLen(2), "crash %+v", crash)
		for i, want := range []telem.Series{before, after} {
			Expect(got[i].DataType).To(Equal(want.DataType), "crash %+v", crash)
			Expect(got[i].Data).To(Equal(want.Data), "crash %+v", crash)
		}
	}

	DescribeTable(
		"Should keep the synced samples of both writers through a power loss "+
			"while the old writer is open",
		func(ctx SpecContext, whole bool, after telem.Series) {
			hand(ctx, whole, after)
			if whole {
				mustWrite(ctx, next, telem.MultiFrame(
					[]cesium.ChannelKey{idx, data},
					[]telem.Series{telem.NewSeriesSecondsTSV(20), after},
				))
			} else {
				mustWrite(ctx, next, telem.UnaryFrame(data, after))
			}
			MustSucceed2(next.Commit(ctx, nil))
			Expect(next.Sync(ctx)).To(Succeed())
			// The first image holds only the durable state. The others keep a random
			// part of the rest.
			crashes := make([]fault.CrashConfig, 0, 17)
			crashes = append(crashes, fault.CrashConfig{})
			for k := range uint64(8) {
				for _, ordered := range []bool{false, true} {
					crashes = append(crashes, fault.CrashConfig{
						RunKey:            k,
						DataSurvivalRate:  0.5,
						TornRate:          0.5,
						EntrySurvivalRate: 0.5,
						EntriesOrdered:    ordered,
					})
				}
			}
			for _, crash := range crashes {
				img := MustSucceed(disk.Crash(crash))
				expectRead(ctx, img, after, crash)
				// The second open reads what the first recovery stored.
				expectRead(ctx, img, after, crash)
			}
			Expect(next.Close(ctx)).To(Succeed())
			Expect(first.Close(ctx)).To(Succeed())
		},
		Entry("with the clock, to a fixed type", true, telem.NewSeriesV(4.25)),
		Entry("with the clock, to text", true, telem.NewSeriesV("ccc")),
		Entry("without the clock, to a fixed type", false, telem.NewSeriesV(4.25)),
		Entry("without the clock, to text", false, telem.NewSeriesV("ccc")),
	)

	It("Should ask the old writer for a sync that logs its sealed segment, when the "+
		"clock stays with it", func(ctx SpecContext) {
		hand(ctx, false, telem.NewSeriesV(4.25))
		Expect(first.SyncDue()).To(Receive())
		Expect(first.Sync(ctx)).To(Succeed())
		Expect(next.Close(ctx)).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())
	})
})
