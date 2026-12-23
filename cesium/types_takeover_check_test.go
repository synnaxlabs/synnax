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
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a takeover by a writer of another data type", func() {
	var (
		disk        *fault.FS
		db          *cesium.DB
		data, own   cesium.ChannelKey
		first, next *cesium.Writer
	)
	before := telem.NewSeriesV[float32](1.5, 2.5)
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		data, own = GenerateChannelKey(), GenerateChannelKey()
		lease := &clockLease{}
		db = mustOpenDBOnFS(
			ctx,
			disk,
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithClockKeys(lease.take),
		)
		db.SetRecordedClocks(nil)
	})
	// take syncs samples of before at 10 s and 11 s through first, and moves data to
	// next, a writer of the type of after. first keeps own.
	take := func(ctx SpecContext, after telem.Series) {
		GinkgoHelper()
		first = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types: map[cesium.ChannelKey]telem.DataType{
				data: telem.Float32T,
				own:  telem.Float32T,
			},
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{data, own}}},
			Start:  10 * telem.SecondTS,
		}))
		mustWrite(ctx, first, telem.MultiFrame(
			[]cesium.ChannelKey{first.Clocks()[0], data, own},
			[]telem.Series{telem.NewSeriesSecondsTSV(10, 11), before, before},
		))
		MustSucceed2(first.Commit(ctx, nil))
		Expect(first.Sync(ctx)).To(Succeed())
		select {
		case <-first.SyncDue():
		default:
		}
		next = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      map[cesium.ChannelKey]telem.DataType{data: after.DataType},
			Groups:     []cesium.Group{{Keys: []cesium.ChannelKey{data}}},
			Start:      11*telem.SecondTS + 1,
			Inheriting: true,
		}))
		Expect(db.Takeover(ctx, first, next, data)).To(Succeed())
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
		func(ctx SpecContext, after telem.Series) {
			take(ctx, after)
			mustWrite(ctx, next, telem.MultiFrame(
				[]cesium.ChannelKey{next.Clocks()[0], data},
				[]telem.Series{telem.NewSeriesSecondsTSV(20), after},
			))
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
		Entry("to a fixed type", telem.NewSeriesV(4.25)),
		Entry("to text", telem.NewSeriesV("ccc")),
	)

	It("Should ask the old writer for a sync that logs its sealed segment", func(
		ctx SpecContext,
	) {
		take(ctx, telem.NewSeriesV(4.25))
		Expect(first.SyncDue()).To(Receive())
		Expect(first.Sync(ctx)).To(Succeed())
		Expect(next.Close(ctx)).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())
	})
})
