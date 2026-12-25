// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"uuid"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// logFS refuses each write that adds to a log while full is true, as a full disk can.
// Storage can still write again what a log holds.
type logFS struct {
	xfs.FS
	full *atomic.Bool
}

func (f logFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	return logFS{FS: sub, full: f.full}, err
}

func (f logFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") {
		return file, err
	}
	return logFile{File: file, full: f.full}, nil
}

type logFile struct {
	xfs.File
	full *atomic.Bool
}

func (f logFile) WriteAt(p []byte, off int64) (int, error) {
	if f.full.Load() {
		// A log is all zeros past its last frame.
		held := make([]byte, len(p))
		if _, err := f.ReadAt(held, off); err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		if len(bytes.Trim(held, "\x00")) == 0 {
			return 0, syscall.ENOSPC
		}
	}
	return f.File.WriteAt(p, off)
}

// While storage cannot add to its log, it serves reads and refuses each change.
var _ = Describe("Start on storage that cannot add to its log", func() {
	var (
		kv   vfs.FS
		disk *FaultyFS
		full *atomic.Bool
		// clock and partSize are those of storage, or zero for its defaults.
		clock    xtime.Clock
		partSize telem.Size
		n        testutil.Node
		stop     func()
		// daqTime timed ai0 at 1 to 3 s. No channel has a sample at its stamps at 5 s
		// and 7 s.
		daqTime, ai0 channelv1.Channel
		extra        = []telem.TimeStamp{5 * telem.SecondTS, 7 * telem.SecondTS}
	)
	start := func(ctx SpecContext) {
		GinkgoHelper()
		life := context.WithoutCancel(ctx)
		clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
			ErrorHandler: func(err error) { panic(err) },
		}))
		st := MustSucceed(storage.OpenLayer(life, storage.LayerConfig{
			Dirname:     "data",
			Version:     "0.0.0",
			KVFS:        kv,
			TSFS:        logFS{FS: disk, full: full},
			LogFileSize: storagetestutil.LogFileSize,
			PartSize:    partSize,
			Clock:       clock,
			ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
				keys, err := clocks.Take(ctx, n)
				return keys.Uint32(), err
			},
		}))
		stopStorage := StartRun(st.Run)
		n = testutil.OpenNode(life, distribution.LayerConfig{Storage: st})
		clocks.Bind(n.Channel)
		stop = sync.OnceFunc(func() {
			GinkgoHelper()
			Expect(n.Close()).To(Succeed())
			stopStorage()
			Expect(st.Close(life)).To(Succeed())
		})
		DeferCleanup(stop)
	}
	write := func(ctx SpecContext, stamps telem.Series, channels ...channelv1.Channel) {
		GinkgoHelper()
		clock := uint32(daqTime.Key())
		keys := append(make([]cesium.ChannelKey, 0, 1+len(channels)), clock)
		series := append(make([]telem.Series, 0, 1+len(channels)), stamps)
		types := map[cesium.ChannelKey]telem.DataType{clock: telem.TimestampT}
		for _, ch := range channels {
			keys = append(keys, uint32(ch.Key()))
			series = append(
				series, telem.MakeSeries(telem.Float32T, int(stamps.Len())),
			)
			types[uint32(ch.Key())] = telem.Float32T
		}
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    types,
			Clock:    clock,
			Start:    stamps.ValueAt[telem.TimeStamp](0),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		kv, disk, full = vfs.NewMem(), WrapFaultyFS(xfs.NewMem()), &atomic.Bool{}
		clock, partSize = nil, 0
		start(ctx)
		storeV062(ctx, n, []string{"trig"}, func([]channelv1.Channel) {})
		names := []string{"daq_time", "ai_0"}
		stored := lo.Map(names, func(name string, i int) channelv1.Channel {
			key := hostKeyV062(n, distchannel.LocalKey(i+1))
			return channelv1.Channel{
				Name:        name,
				Leaseholder: key.Lease(),
				LocalKey:    key.LocalKey(),
				LocalIndex:  1,
				DataType:    telem.Float32T,
			}
		})
		stored[0].DataType, stored[0].IsIndex = telem.TimestampT, true
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, lo.ToSlicePtr(stored)...)).To(Succeed())
		daqTime, ai0 = stored[0], stored[1]
		write(ctx, telem.NewSeriesSecondsTSV(1, 2, 3), ai0)
		write(ctx, telem.NewSeriesSecondsTSV(5, 7))
	})

	exists := func(ctx SpecContext, l *service.Layer, name string) bool {
		GinkgoHelper()
		return MustSucceed(l.Channel.NewRetrieve().
			Where(channel.MatchPaths(name)).
			Exists(ctx, n.DB))
	}
	// read returns the samples of the channel with key and their times.
	read := func(
		ctx SpecContext,
		l *service.Layer,
		key channel.Key,
	) (samples, times []telem.Series) {
		GinkgoHelper()
		it := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{key},
			Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(it.Close()).To(Succeed()) }()
		for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
			telem.TimeSpanMax,
		) {
			fr := it.Value()
			frTimes := fr.Times()
			for i, k := range fr.RawKeys() {
				if k == key {
					samples = append(samples, fr.RawSeriesAt(i))
					times = append(times, frTimes[i])
				}
			}
		}
		return samples, times
	}
	expectSamples := func(ctx SpecContext, l *service.Layer) {
		GinkgoHelper()
		samples, times := read(ctx, l, ai0.Key())
		Expect(samples).To(HaveExactElements(
			WithTransform(telem.Series.Len, Equal(int64(3))),
		))
		Expect(times).To(HaveLen(1))
		Expect(times[0].Unmarshal[telem.TimeStamp]()).To(Equal([]telem.TimeStamp{
			telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
		}))
	}
	expectExtra := func(ctx SpecContext, l *service.Layer) {
		GinkgoHelper()
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths("daq_time_extra")).
			Entry(&ch).
			Exec(ctx, n.DB)).To(Succeed())
		samples, _ := read(ctx, l, ch.Key())
		stamps := make([]telem.TimeStamp, 0, len(extra))
		for _, s := range samples {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(stamps).To(Equal(extra))
	}
	owed := func(ctx SpecContext) *channel.Key {
		GinkgoHelper()
		clocks := MustSucceed(channel.RetiredClocks(ctx, n.DB))
		Expect(clocks).To(HaveKey(daqTime.Key()))
		if c := clocks[daqTime.Key()]; c.CopyOwed() {
			return c.Extra
		}
		return nil
	}
	// told returns the statuses with key, which are one or none.
	told := func(ctx SpecContext, l *service.Layer, key string) []status.Status[any] {
		GinkgoHelper()
		var statuses []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&statuses).Exec(ctx, n.DB)).
			To(Succeed())
		return lo.Filter(statuses, func(s status.Status[any], _ int) bool {
			return s.Key == key
		})
	}
	namesCause := HaveField(
		"Description", ContainSubstring(syscall.ENOSPC.Error()),
	)
	restart := func(ctx SpecContext) *service.Layer {
		GinkgoHelper()
		stop()
		start(ctx)
		return MustSucceed(layer.Open(ctx, n))
	}

	It("Should fail the upgrade with the cause, and make all of it at the next start",
		func(ctx SpecContext) {
			stop()
			full.Store(true)
			start(ctx)
			Expect(layer.Open(ctx, n)).Error().To(MatchError(syscall.ENOSPC))
			Expect(channel.RetiredClocks(ctx, n.DB)).To(BeEmpty())
			full.Store(false)
			l := restart(ctx)
			Expect(exists(ctx, l, "daq_time")).To(BeFalse())
			Expect(owed(ctx)).To(BeNil())
			expectSamples(ctx, l)
			expectExtra(ctx, l)
			Expect(l.Close(ctx)).To(Succeed())
		},
		SpecTimeout(30*time.Second),
	)

	It("Should start with a copy of times to do, and make it at the next start",
		func(ctx SpecContext) {
			disk.SetOptions(WithFailWhere(FaultOpSync, func(name string) bool {
				return strings.HasSuffix(name, ".seg")
			}))
			l := MustSucceed(layer.Open(ctx, n))
			to := owed(ctx)
			Expect(to).ToNot(BeNil())
			const key = "channel_extra_times"
			Expect(told(ctx, l, key)).To(HaveLen(1))
			Expect(l.Close(ctx)).To(Succeed())
			disk.SetOptions()
			full.Store(true)
			l = restart(ctx)
			Expect(owed(ctx)).To(Equal(to))
			Expect(told(ctx, l, key)).To(HaveExactElements(namesCause))
			expectSamples(ctx, l)
			Expect(l.Close(ctx)).To(Succeed())
			full.Store(false)
			l = restart(ctx)
			Expect(owed(ctx)).To(BeNil())
			Expect(told(ctx, l, key)).To(BeEmpty())
			expectExtra(ctx, l)
			Expect(l.Close(ctx)).To(Succeed())
			l = restart(ctx)
			expectExtra(ctx, l)
			Expect(l.Close(ctx)).To(Succeed())
		},
		SpecTimeout(30*time.Second),
	)

	DescribeTable("Should refuse a change of the channel of a copy to do",
		func(
			ctx SpecContext,
			change func(context.Context, *service.Layer, channel.Key) error,
		) {
			disk.SetOptions(WithFailWhere(FaultOpSync, func(name string) bool {
				return strings.HasSuffix(name, ".seg")
			}))
			l := MustSucceed(layer.Open(ctx, n))
			to := owed(ctx)
			Expect(to).ToNot(BeNil())
			disk.SetOptions()
			Expect(change(ctx, l, *to)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"channel <%d>: old times of `daq_time` are not copied to this channel "+
						"yet. Start the Core again to copy them",
					*to,
				)),
			))
			Expect(l.Close(ctx)).To(Succeed())
			l = restart(ctx)
			Expect(owed(ctx)).To(BeNil())
			expectExtra(ctx, l)
			Expect(change(ctx, l, *to)).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
		},
		Entry("a delete", func(
			ctx context.Context,
			l *service.Layer,
			key channel.Key,
		) error {
			return n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Delete(ctx, key, false)
			})
		}),
		Entry("a delete of a time range", func(
			ctx context.Context,
			l *service.Layer,
			key channel.Key,
		) error {
			return l.Framer.DeleteTimeRange(ctx, channel.Keys{key}, telem.TimeRangeMax)
		}),
		Entry("a write", func(
			ctx context.Context,
			l *service.Layer,
			key channel.Key,
		) (err error) {
			stamps := telem.NewSeriesSecondsTSV(100)
			w, err := l.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{key},
				Start:          100 * telem.SecondTS,
				ControlSubject: control.Subject{Name: "person"},
			})
			if err != nil {
				return err
			}
			defer func() { err = errors.Combine(err, w.Close()) }()
			fr := frame.NewUnary(key, stamps)
			if clock := w.Clocks()[key]; clock != key {
				fr = frame.NewMulti(
					channel.Keys{clock, key}, []telem.Series{stamps, stamps},
				)
			}
			if _, err = w.Write(fr); err != nil {
				return err
			}
			_, _, err = w.Commit()
			return err
		}),
	)

	It("Should say that storage cannot read the times of a copy to do, not to start "+
		"the Core again",
		func(ctx SpecContext) {
			stop()
			now := timetestutil.NewClock(time.Now())
			clock, partSize = now, telem.Byte
			start(ctx)
			// A switch of the log seals the segments, and the next one moves their
			// records to a part. The log switches when it holds an entry and is a day
			// old.
			at := telem.TimeStamp(10)
			Eventually(func() ([]string, error) {
				write(ctx, telem.NewSeriesSecondsTSV(at), ai0)
				at++
				now.Advance(25 * time.Hour)
				files, err := disk.List("data/cesium")
				return lo.FilterMap(files, func(f xfs.FileInfo, _ int) (string, bool) {
					return f.Name(), strings.HasSuffix(f.Name(), ".part")
				}), err
			}).WithTimeout(10 * time.Second).ShouldNot(BeEmpty())
			stop()
			start(ctx)
			disk.SetOptions(WithFailWhere(FaultOpSync, func(name string) bool {
				return strings.HasSuffix(name, ".seg")
			}))
			l := MustSucceed(layer.Open(ctx, n))
			to := owed(ctx)
			Expect(to).ToNot(BeNil())
			Expect(l.Close(ctx)).To(Succeed())
			disk.SetOptions()
			stop()
			start(ctx)
			disk.SetOptions(WithFailWhere(FaultOpReadAt, func(name string) bool {
				return strings.HasSuffix(name, ".part")
			}))
			l = MustSucceed(layer.Open(ctx, n))
			disk.SetOptions()
			const advice = "Storage cannot read them, and the log of the Core names " +
				"the file that failed. When that file is back, the next start copies them"
			Expect(l.Channel.CheckOwedTimes(*to)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"old times of `daq_time` are not copied to this channel yet. "+advice,
				)),
			))
			Expect(told(ctx, l, "channel_extra_times")).To(HaveExactElements(
				HaveField("Description", SatisfyAll(
					ContainSubstring("takes no writes and no deletes until"),
					ContainSubstring("`daq_time`: "),
					ContainSubstring(advice),
					Not(ContainSubstring("Start the Core again")),
				)),
			))
			Expect(l.Close(ctx)).To(Succeed())
			l = restart(ctx)
			Expect(owed(ctx)).To(BeNil())
			expectExtra(ctx, l)
			Expect(l.Close(ctx)).To(Succeed())
		},
		SpecTimeout(30*time.Second),
	)

	It("Should start with a delete to finish, and finish it at the next start",
		func(ctx SpecContext) {
			l := MustSucceed(layer.Open(ctx, n))
			drop := channel.PendingDrop{Key: uuid.New(), Keys: channel.Keys{ai0.Key()}}
			Expect(gorp.WrapWriter[uuid.UUID, *channel.PendingDrop](n.DB).
				Set(ctx, &drop)).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			failed := "channel_drop_failed/" + drop.Key.String()
			storedKeys := func() []cesium.ChannelKey {
				GinkgoHelper()
				var keys []cesium.ChannelKey
				for _, k := range MustSucceed(n.Storage.TS.Keys()) {
					if !k.Deleted {
						keys = append(keys, k.Key)
					}
				}
				return keys
			}
			full.Store(true)
			l = restart(ctx)
			Expect(told(ctx, l, failed)).To(HaveExactElements(namesCause))
			Expect(storedKeys()).To(ContainElement(uint32(ai0.Key())))
			Expect(l.Close(ctx)).To(Succeed())
			full.Store(false)
			l = restart(ctx)
			Expect(told(ctx, l, failed)).To(BeEmpty())
			Expect(storedKeys()).ToNot(ContainElement(uint32(ai0.Key())))
			Expect(l.Close(ctx)).To(Succeed())
		},
		SpecTimeout(30*time.Second),
	)
})
