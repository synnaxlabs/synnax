// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"path"
	"slices"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("The end of a clock", func() {
	clock := distchannel.NewKey(7, 9)
	var (
		node        testutil.Node
		cfg         channel.ServiceConfig
		tsFS        *FaultyFS
		now         *timetestutil.Clock
		faults      chan error
		logs        *observer.ObservedLogs
		index, a, b channel.Key
	)
	// The storage writer takes clock for each group with no index, since no channel has
	// no index yet.
	BeforeEach(func(ctx SpecContext) {
		tsFS = WrapFaultyFS(xfs.NewMem())
		now = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		faults = make(chan error, 64)
		var core zapcore.Core
		core, logs = observer.New(zapcore.DebugLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{
				Instrumentation:   alamos.New("storage", alamos.WithLogger(logger)),
				TSFS:              tsFS,
				Clock:             now,
				PointerLogEnabled: new(true),
				ErrorHandler: func(err error) {
					select {
					case faults <- err:
					default:
					}
				},
				ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
					return []cesium.ChannelKey{uint32(clock)}, nil
				},
			},
		))
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		cfg, _ = serviceConfig(ctx, node, node.DB)
		svc := MustSucceed(channel.OpenService(ctx, cfg))
		ix := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		data := []channel.Channel{
			{Name: channeltestutil.UniqueChannelName(), DataType: telem.Float64T},
			{Name: channeltestutil.UniqueChannelName(), DataType: telem.Float64T},
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			if err := w.Create(ctx, &ix); err != nil {
				return err
			}
			for i := range data {
				data[i].LocalIndex = ix.LocalKey
				if err := w.Create(ctx, &data[i]); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		Expect(svc.Close()).To(Succeed())
		index, a, b = ix.Key(), data[0].Key(), data[1].Key()
	})
	// open opens a writer of one group of keys with no index, from the second at.
	open := func(ctx SpecContext, at telem.TimeStamp, keys ...channel.Key) *cesium.Writer {
		GinkgoHelper()
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: channel.Keys(keys).Uint32()}},
			Start:  at * telem.SecondTS,
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{uint32(clock)}))
		return w
	}
	// commit commits the stamps of seconds under clock, and the seconds as the samples
	// of each of keys.
	commit := func(
		ctx SpecContext,
		w *cesium.Writer,
		seconds []telem.TimeStamp,
		keys ...channel.Key,
	) {
		GinkgoHelper()
		series := make([]telem.Series, 0, 1+len(keys))
		series = append(series, telem.NewSeriesSecondsTSV(slices.Clone(seconds)...))
		for range keys {
			series = append(series, telem.NewSeriesV(lo.Map(
				seconds,
				func(s telem.TimeStamp, _ int) float64 { return float64(s) },
			)...))
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			append([]cesium.ChannelKey{uint32(clock)}, channel.Keys(keys).Uint32()...),
			series,
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	write := func(ctx SpecContext, seconds []telem.TimeStamp, keys ...channel.Key) {
		GinkgoHelper()
		w := open(ctx, seconds[0], keys...)
		commit(ctx, w, seconds, keys...)
		Expect(w.Close(ctx)).To(Succeed())
	}
	seconds := func(s ...telem.TimeStamp) []telem.TimeStamp { return s }
	values := func(ctx SpecContext, key channel.Key) []float64 {
		GinkgoHelper()
		read := MustSucceed(node.Storage.TS.Read(ctx, telem.TimeRangeMax, uint32(key))).
			Get(uint32(key))
		out := make([]float64, 0, read.Len())
		for _, s := range read.Series {
			out = append(out, s.Unmarshal[float64]()...)
		}
		return out
	}
	isClock := func() (bool, error) {
		stored, err := node.Storage.TS.Keys()
		return lo.ContainsBy(stored, func(k cesium.StoredKey) bool {
			return k.Key == uint32(clock) && k.Clock
		}), err
	}
	ended := func() {
		GinkgoHelper()
		Eventually(func() (bool, error) {
			stored, err := node.Storage.TS.Keys()
			return lo.ContainsBy(stored, func(k cesium.StoredKey) bool {
				return k.Key == uint32(clock)
			}), err
		}).Should(BeFalse())
	}
	removed := func(ctx SpecContext, keys ...channel.Key) {
		GinkgoHelper()
		for _, k := range keys {
			Expect(node.Storage.TS.RetrieveChannel(ctx, uint32(k))).Error().
				To(MatchError(cesium.ErrChannelNotFound))
		}
	}
	// start opens the channel service and starts it. The returned function stops the
	// service and closes it.
	start := func(ctx SpecContext) (*channel.Service, func()) {
		GinkgoHelper()
		svc := MustSucceed(channel.OpenService(ctx, cfg))
		stopRun := StartRun(svc.Run)
		stop := sync.OnceFunc(func() {
			stopRun()
			Expect(svc.Close()).To(Succeed())
		})
		DeferCleanup(stop)
		return svc, stop
	}
	deleteChannels := func(ctx SpecContext, svc *channel.Service, keys ...channel.Key) {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			for _, k := range keys {
				if err := svc.NewWriter(tx).Delete(ctx, k, false); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	}
	drops := func(ctx context.Context) []channel.PendingDrop {
		GinkgoHelper()
		var found []channel.PendingDrop
		Expect(
			gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *channel.PendingDrop](), &found).
				Exec(ctx, node.DB),
		).To(Succeed())
		return found
	}
	failed := func(ctx context.Context) []status.Status[any] {
		GinkgoHelper()
		var raised []status.Status[any]
		Expect(
			gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]](), &raised).
				Exec(ctx, node.DB),
		).To(Succeed())
		return lo.Filter(raised, func(st status.Status[any], _ int) bool {
			return st.Message == "Failed to delete the data of deleted channels"
		})
	}

	Describe("A delete of channels", func() {
		It("Should keep the clock while a channel uses it, and delete it with the "+
			"last one, one delete after the other", func(ctx SpecContext) {
			write(ctx, seconds(1, 2, 3), a, b)
			svc, _ := start(ctx)
			deleteChannels(ctx, svc, a)
			Eventually(drops).WithArguments(ctx).Should(BeEmpty())
			removed(ctx, a)
			Expect(isClock()).To(BeTrue())
			Expect(values(ctx, b)).To(Equal([]float64{1, 2, 3}))
			deleteChannels(ctx, svc, b)
			ended()
			removed(ctx, b)
			MustSucceed(node.Storage.TS.RetrieveChannel(ctx, uint32(index)))
		})

		It("Should end the clock in the delete of channels that a script wrote in "+
			"alternate calls over seven days", func(ctx SpecContext) {
			for day := range telem.TimeStamp(7) {
				key := lo.Ternary(day%2 == 0, a, b)
				write(ctx, seconds(day*24*3600+1), key)
			}
			Expect(values(ctx, a)).To(HaveLen(4))
			Expect(values(ctx, b)).To(HaveLen(3))
			svc, _ := start(ctx)
			deleteChannels(ctx, svc, a, b)
			Eventually(drops).WithArguments(ctx).Should(BeEmpty())
			removed(ctx, a, b)
			ended()
		})

		DescribeTable("Should keep an index channel after a delete of the channel "+
			"that it times", func(ctx SpecContext, recorded bool) {
			ix := index
			if !recorded {
				ix = distchannel.NewKey(node.Identity.HostKey, 900)
				Expect(node.Storage.TS.CreateChannel(ctx, cesium.Channel{
					Key:      uint32(ix),
					IsIndex:  true,
					DataType: telem.TimestampT,
				})).To(Succeed())
			}
			data := distchannel.NewKey(node.Identity.HostKey, 901)
			Expect(node.Storage.TS.CreateChannel(ctx, cesium.Channel{
				Key:      uint32(data),
				Index:    uint32(ix),
				DataType: telem.Float64T,
			})).To(Succeed())
			w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{
					Index: uint32(ix),
					Keys:  []cesium.ChannelKey{uint32(ix), uint32(data)},
				}},
				Start: telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{uint32(ix), uint32(data)},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			drop := channel.PendingDrop{Key: uuid.New(), Keys: []channel.Key{data}}
			Expect(gorp.WrapWriter[uuid.UUID, *channel.PendingDrop](node.DB).
				Set(ctx, &drop)).To(Succeed())
			start(ctx)
			Expect(drops(ctx)).To(BeEmpty())
			removed(ctx, data)
			Expect(node.Storage.TS.RetrieveChannel(ctx, uint32(ix))).
				To(HaveField("IsIndex", BeTrue()))
			Expect(MustSucceed(node.Storage.TS.Read(
				ctx,
				telem.TimeRangeMax,
				uint32(ix),
			)).Get(uint32(ix)).Len()).To(Equal(int64(3)))
		},
			Entry("with its record", true),
			Entry("whose record is gone", false),
		)

		It("Should delete nothing and keep the note when the lookup of the clock's "+
			"record fails, and end the clock at the next start", func(ctx SpecContext) {
			write(ctx, seconds(1, 2, 3), a, b)
			svc, stop := start(ctx)
			deleteChannels(ctx, svc, a)
			Eventually(drops).WithArguments(ctx).Should(BeEmpty())
			createStored(ctx, node.DB, channel.Channel{
				Name:        channeltestutil.UniqueChannelName(),
				Leaseholder: clock.Lease(),
				LocalKey:    clock.LocalKey(),
				DataType:    telem.TimestampT,
				IsIndex:     true,
			})
			corruptChannel(ctx, node.DB, clock)
			deleteChannels(ctx, svc, b)
			Eventually(failed).WithArguments(ctx).Should(HaveLen(1))
			Expect(drops(ctx)).To(HaveLen(1))
			MustSucceed(node.Storage.TS.RetrieveChannel(ctx, uint32(b)))
			Expect(isClock()).To(BeTrue())
			stop()
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](node.DB).
				Delete(ctx, clock)).To(Succeed())
			start(ctx)
			Expect(drops(ctx)).To(BeEmpty())
			Expect(failed(ctx)).To(BeEmpty())
			removed(ctx, b)
			ended()
		})

		It("Should delete the channels and keep the clock when a part that holds "+
			"its users stays unreadable", func(ctx SpecContext) {
			write(ctx, seconds(10, 11), a, b)
			// The open segment of w keeps the clock in memory, while the switches move
			// the only record of b on it to a part.
			w := open(ctx, 20, a)
			commit(ctx, w, seconds(20, 21), a)
			for _, head := range []string{"0000000000000002.head", "0000000000000003.head"} {
				now.Advance(25 * time.Hour)
				Eventually(func() (bool, error) {
					return tsFS.Exists(path.Join("cesium", head))
				}).Should(BeTrue())
			}
			// The head is on disk before the state takes its parts, which the read of
			// the users of the clock needs. The log comes as the state starts to take
			// them, and a read loads the state only once it has published them.
			Eventually(func() int {
				return logs.FilterMessage("the state takes the parts of a head").
					FilterField(zap.Uint64("generation", 3)).Len()
			}).Should(Equal(1))
			MustSucceed(node.Storage.TS.Read(ctx, telem.TimeRangeMax, uint32(a)))
			Expect(w.Close(ctx)).To(Succeed())
			tsFS.SetOptions(WithFailReadAt())
			keys := []cesium.ChannelKey{uint32(a), uint32(b)}
			Expect(node.Storage.TS.Clocks(ctx, keys, telem.TimeRange{})).To(BeEmpty())
			Eventually(faults).Should(Receive(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring("users of clock")),
			)))
			svc, _ := start(ctx)
			deleteChannels(ctx, svc, a, b)
			Eventually(drops).WithArguments(ctx).Should(BeEmpty())
			Expect(failed(ctx)).To(BeEmpty())
			removed(ctx, a, b)
			Expect(isClock()).To(BeTrue())
		})

		It("Should end the clock at the start after a crash between the commit of "+
			"a delete and its storage delete", func(ctx SpecContext) {
			write(ctx, seconds(1, 2, 3), a, b)
			stopped := MustSucceed(channel.OpenService(ctx, cfg))
			deleteChannels(ctx, stopped, a, b)
			Expect(stopped.Close()).To(Succeed())
			Expect(drops(ctx)).ToNot(BeEmpty())
			Expect(isClock()).To(BeTrue())
			start(ctx)
			Expect(drops(ctx)).To(BeEmpty())
			removed(ctx, a, b)
			ended()
		})
	})

	Describe("Purge", func() {
		It("Should keep the clock while a kept channel uses it, and remove it with "+
			"the last one", func(ctx SpecContext) {
			p := distchannel.NewKey(node.Identity.HostKey, 900)
			q := distchannel.NewKey(node.Identity.HostKey, 901)
			for _, k := range []channel.Key{p, q} {
				Expect(node.Storage.TS.CreateChannel(ctx, cesium.Channel{
					Key:      uint32(k),
					Index:    uint32(index),
					DataType: telem.Float64T,
				})).To(Succeed())
			}
			write(ctx, seconds(1, 2, 3), p, q)
			Expect(channel.Purge(ctx, node.DB, node.Storage.TS, []channel.Key{p})).
				To(BeEmpty())
			removed(ctx, p)
			Expect(isClock()).To(BeTrue())
			Expect(values(ctx, q)).To(Equal([]float64{1, 2, 3}))
			Expect(channel.Purge(ctx, node.DB, node.Storage.TS, []channel.Key{q})).
				To(BeEmpty())
			removed(ctx, q)
			ended()
		})
	})
})
