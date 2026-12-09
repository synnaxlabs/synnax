// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Data against stored stamps on the pointer log", func() {
	var (
		db        *testDB
		idx, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	})
	// open opens a session of name on keys from start.
	open := func(
		ctx context.Context,
		name string,
		keys []cesium.ChannelKey,
		start telem.TimeStamp,
		autoCommit bool,
	) *writer.Writer {
		GinkgoHelper()
		chs := make(channel.Keys, len(keys))
		for i, k := range keys {
			chs[i] = channel.Key(k)
		}
		return MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: name, Name: name},
			Keys:                     chs,
			Start:                    start,
			Authorities:              []control.Authority{control.AuthorityAbsolute},
			EnableAutoCommit:         new(autoCommit),
			AutoIndexPersistInterval: telem.Hour,
			Sync:                     new(true),
		}))
	}
	// idleClock opens a session that holds the clock and auto commits its stamps from
	// 10 seconds on. Its first write syncs, and its second commits stamps at 11 and 12
	// seconds that no sync makes durable within the hour.
	idleClock := func(ctx context.Context) *writer.Writer {
		GinkgoHelper()
		clock := open(ctx, "clock", []cesium.ChannelKey{idx}, 10*telem.SecondTS, true)
		for _, seconds := range [][]telem.TimeStamp{{10}, {11, 12}} {
			Expect(clock.Write(frame.NewUnary(
				channel.Key(idx),
				telem.NewSeriesSecondsTSV(seconds...),
			))).To(BeTrue())
		}
		return clock
	}
	// commit commits w in the background, and returns where its error goes.
	commit := func(w *writer.Writer) chan error {
		errs := make(chan error, 1)
		go func() {
			_, _, err := w.Commit()
			errs <- err
		}()
		return errs
	}
	read := func(ctx context.Context, key cesium.ChannelKey) []telem.Series {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
	}

	It("Should sync a writer of data and return while the session that holds the "+
		"clock is idle with stamps that no sync made durable", func(ctx SpecContext) {
		clock := idleClock(ctx)
		d := open(ctx, "data", []cesium.ChannelKey{data}, 11*telem.SecondTS, false)
		Expect(d.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](1, 2),
		))).To(BeTrue())
		Eventually(commit(d)).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	})

	It("Should sync a session that writes a clock of its own and data against the "+
		"stamps of an idle session", func(ctx SpecContext) {
		ownIdx, ownData := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: ownIdx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: ownData, Index: ownIdx, DataType: telem.Int64T},
		)).To(Succeed())
		clock := idleClock(ctx)
		both := open(
			ctx,
			"both",
			[]cesium.ChannelKey{ownIdx, ownData, data},
			11*telem.SecondTS,
			false,
		)
		Expect(both.Write(frame.NewMulti(
			channel.Keys{channel.Key(ownIdx), channel.Key(ownData)},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(11, 12),
				telem.NewSeriesV[int64](3, 4),
			},
		))).To(BeTrue())
		Expect(both.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](1, 2),
		))).To(BeTrue())
		Eventually(commit(both)).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		Expect(both.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		Expect(read(ctx, ownData)).To(ConsistOf(MatchSeriesDataV[int64](3, 4)))
	})
})
