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
	"sync"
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
	// openMode opens a session of name in mode on keys from start.
	openMode := func(
		ctx context.Context,
		name string,
		mode writer.Mode,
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
			Mode:                     mode,
			Authorities:              []control.Authority{control.AuthorityAbsolute},
			EnableAutoCommit:         new(autoCommit),
			AutoIndexPersistInterval: telem.Hour,
			Sync:                     new(true),
		}))
	}
	// open opens a session of name that persists and streams.
	open := func(
		ctx context.Context,
		name string,
		keys []cesium.ChannelKey,
		start telem.TimeStamp,
		autoCommit bool,
	) *writer.Writer {
		GinkgoHelper()
		return openMode(ctx, name, writer.ModePersistStream, keys, start, autoCommit)
	}
	// idleClockIn opens a session in mode that holds the clock and auto commits its
	// stamps from 10 seconds on. Its first write syncs, and its second commits stamps
	// at 11 and 12 seconds that no sync makes durable within the hour.
	idleClockIn := func(ctx context.Context, mode writer.Mode) *writer.Writer {
		GinkgoHelper()
		clock := openMode(
			ctx,
			"clock",
			mode,
			[]cesium.ChannelKey{idx},
			10*telem.SecondTS,
			true,
		)
		for _, seconds := range [][]telem.TimeStamp{{10}, {11, 12}} {
			Expect(clock.Write(frame.NewUnary(
				channel.Key(idx),
				telem.NewSeriesSecondsTSV(seconds...),
			))).To(BeTrue())
		}
		return clock
	}
	idleClock := func(ctx context.Context) *writer.Writer {
		GinkgoHelper()
		return idleClockIn(ctx, writer.ModePersistStream)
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

	DescribeTable("Should sync a writer of data and return while an idle session "+
		"that only persists takes part", func(
		ctx SpecContext,
		clockMode, dataMode writer.Mode,
	) {
		clock := idleClockIn(ctx, clockMode)
		d := openMode(
			ctx,
			"data",
			dataMode,
			[]cesium.ChannelKey{data},
			11*telem.SecondTS,
			false,
		)
		Expect(d.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](1, 2),
		))).To(BeTrue())
		Eventually(commit(d)).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	},
		Entry("holding the clock", writer.ModePersistOnly, writer.ModePersistStream),
		Entry("writing the data", writer.ModePersistStream, writer.ModePersistOnly),
	)

	It("Should keep the data of a session that closes while a persist-only session "+
		"that holds the clock closes", func(ctx SpecContext) {
		for range 50 {
			idx, data = GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			clock := idleClockIn(ctx, writer.ModePersistOnly)
			d := open(ctx, "data", []cesium.ChannelKey{data}, 11*telem.SecondTS, true)
			Expect(d.Write(frame.NewUnary(
				channel.Key(data),
				telem.NewSeriesV[int64](1, 2),
			))).To(BeTrue())
			closed := make(chan error, 1)
			go func() { closed <- clock.Close() }()
			Expect(d.Close()).To(Succeed())
			Eventually(closed).Should(Receive(BeNil()))
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		}
	})

	It("Should keep the data of an auto commit session that closes before the "+
		"session that holds the clock syncs its stamps", func(ctx SpecContext) {
		clock := idleClock(ctx)
		d := open(ctx, "data", []cesium.ChannelKey{data}, 11*telem.SecondTS, true)
		Expect(d.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](1),
		))).To(BeTrue())
		Expect(clock.Write(frame.NewUnary(
			channel.Key(idx),
			telem.NewSeriesSecondsTSV(13),
		))).To(BeTrue())
		Expect(d.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](2, 3),
		))).To(BeTrue())
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Data()).
			To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
	})

	DescribeTable(
		"Should sync the clock for a writer of data while the session that "+
			"holds the clock writes, with no deadlock",
		func(
			ctx SpecContext,
			clockMode writer.Mode,
			autoCommit bool,
		) {
			const n = 50
			clock := openMode(
				ctx,
				"clock",
				clockMode,
				[]cesium.ChannelKey{idx},
				10*telem.SecondTS,
				true,
			)
			stamps := make([]telem.TimeStamp, n)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(10 + i)
			}
			Expect(clock.Write(frame.NewUnary(
				channel.Key(idx),
				telem.NewSeriesSecondsTSV(stamps...),
			))).To(BeTrue())
			d := open(
				ctx,
				"data",
				[]cesium.ChannelKey{data},
				10*telem.SecondTS,
				autoCommit,
			)
			stop, clocked := make(chan struct{}), make(chan error, 1)
			stopClock := sync.OnceFunc(func() { close(stop) })
			DeferCleanup(stopClock)
			go func() {
				defer GinkgoRecover()
				for i := 0; ; i++ {
					select {
					case <-stop:
						clocked <- nil
						return
					default:
					}
					if _, err := clock.Write(frame.NewUnary(
						channel.Key(idx),
						telem.NewSeriesSecondsTSV(telem.TimeStamp(10+n+i)),
					)); err != nil {
						clocked <- err
						return
					}
				}
			}()
			written := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				for i := range n {
					if _, err := d.Write(frame.NewUnary(
						channel.Key(data),
						telem.NewSeriesV(int64(i)),
					)); err != nil {
						written <- err
						return
					}
					if autoCommit {
						continue
					}
					if _, _, err := d.Commit(); err != nil {
						written <- err
						return
					}
				}
				written <- d.Close()
			}()
			Eventually(written).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
			stopClock()
			Eventually(clocked).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
			Expect(clock.Close()).To(Succeed())
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Len()).
				To(Equal(int64(n)))
		},
		Entry(
			"through the shared writer, at each commit",
			writer.ModePersistStream,
			false,
		),
		Entry("through its own writer, at each commit", writer.ModePersistOnly, false),
		Entry("through the shared writer, at close", writer.ModePersistStream, true),
		Entry("through its own writer, at close", writer.ModePersistOnly, true),
	)
})
