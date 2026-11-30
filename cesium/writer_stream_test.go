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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Stream writer", func() {
	createIndex := func(ctx SpecContext, db *cesium.DB) cesium.ChannelKey {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Name:     "Index",
			Key:      key,
			DataType: telem.TimestampT,
			IsIndex:  true,
		})).To(Succeed())
		return key
	}

	DescribeTable(
		"Should report a write refused for no control at the next commit, once",
		func(ctx SpecContext, sync bool) {
			db := mustOpenDBOnFS(ctx, fs.NewMem())
			idx := createIndex(ctx, db)
			frame := func(s telem.TimeStamp) cesium.Frame {
				return telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(s))
			}
			low := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
				ControlSubject:   xcontrol.Subject{Key: "low", Name: "low"},
				Start:            10 * telem.SecondTS,
				Channels:         []cesium.ChannelKey{idx},
				Authorities:      []xcontrol.Authority{1},
				EnableAutoCommit: new(false),
				Sync:             new(sync),
			}))
			write := func(s telem.TimeStamp, authorized bool) {
				GinkgoHelper()
				if sync {
					Expect(low.WriteSync(ctx, frame(s))).To(Equal(authorized))
					return
				}
				MustSucceed(low.Write(ctx, frame(s)))
			}
			write(10, true)
			end, authorized := MustSucceed2(low.CommitAuthorized(ctx))
			Expect(authorized).To(BeTrue())
			Expect(end).To(Equal(10*telem.SecondTS + 1))
			high := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				ControlSubject: xcontrol.Subject{Key: "high", Name: "high"},
				Start:          10 * telem.SecondTS,
				Channels:       []cesium.ChannelKey{idx},
				Authorities:    []xcontrol.Authority{2},
			}))
			write(11, false)
			end, authorized = MustSucceed2(low.CommitAuthorized(ctx))
			Expect(authorized).To(BeFalse())
			Expect(end).To(Equal(10*telem.SecondTS + 1))
			Expect(high.Close()).To(Succeed())
			write(12, true)
			end, authorized = MustSucceed2(low.CommitAuthorized(ctx))
			Expect(authorized).To(BeTrue())
			Expect(end).To(Equal(12*telem.SecondTS + 1))
			Expect(low.Close()).To(Succeed())
			f := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
			Expect(f.Get(idx).Len()).To(Equal(int64(2)))
		},
		Entry("sync", true),
		Entry("async", false),
	)

	It("Should not block a write once the relay stops", func(ctx SpecContext) {
		db := DeferClose(openDBOnFS(
			ctx,
			FileSystems["memFS"](),
			cesium.WithRelayBufferSize(1),
		))
		stop := StartRun(db.Run)
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, virtualChannel(key, "boulder"))).To(Succeed())
		w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
			Channels:       []cesium.ChannelKey{key},
			ControlSubject: testSubject,
		}))
		stop()
		written := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(written)
			for v := range int64(4) {
				MustSucceed(w.Write(ctx, telem.UnaryFrame(key, telem.NewSeriesV(v))))
			}
			MustSucceed(w.Commit(ctx))
			Expect(w.Close()).To(Succeed())
		}()
		Eventually(written).Should(BeClosed())
	})

	It("Should refuse to open on a closed DB", func(ctx SpecContext) {
		db := openDBOnFS(ctx, fs.NewMem())
		key := createIndex(ctx, db)
		Expect(db.Close()).To(Succeed())
		Expect(db.NewStreamWriter(ctx, cesium.WriterConfig{
			Channels:       []cesium.ChannelKey{key},
			ControlSubject: testSubject,
		})).Error().To(MatchError(cesium.ErrDBClosed))
	})

	It("Should persist an auto commit once the interval passes on the DB clock", func(
		ctx SpecContext,
	) {
		mem := fs.NewMem()
		clock := timetestutil.NewClock(time.Unix(0, 0))
		db := mustOpenDBOnFS(ctx, mem, cesium.WithClock(clock))
		idx := createIndex(ctx, db)
		w := MustSucceed(openStreamWriter(ctx, db, cesium.WriterConfig{
			Channels:                 []cesium.ChannelKey{idx},
			Start:                    10 * telem.SecondTS,
			AutoIndexPersistInterval: 200 * telem.Millisecond,
			Sync:                     new(true),
			ControlSubject:           testSubject,
		}))
		write := func(s telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.WriteSync(ctx, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(s),
			))).To(BeTrue())
		}
		// durable reads the samples of idx that a DB opened on the same files sees.
		durable := func() int64 {
			GinkgoHelper()
			probe := openDBOnFS(ctx, mem)
			defer func() { Expect(probe.Close()).To(Succeed()) }()
			return MustSucceed(probe.Read(ctx, telem.TimeRangeMax, idx)).Get(idx).Len()
		}
		write(10)
		Expect(durable()).To(BeZero())
		clock.Advance(199 * time.Millisecond)
		write(11)
		Expect(durable()).To(BeZero())
		clock.Advance(time.Millisecond)
		write(12)
		Expect(durable()).To(Equal(int64(3)))
		Expect(w.Close()).To(Succeed())
	})
})
