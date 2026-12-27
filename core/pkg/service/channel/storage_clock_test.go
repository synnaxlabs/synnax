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
	"fmt"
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
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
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
				Instrumentation: alamos.New("storage", alamos.WithLogger(logger)),
				TSFS:            tsFS,
				Clock:           now,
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
				if err := w.Create(ctx, &data[i]); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		Expect(svc.Close()).To(Succeed())
		index, a, b = ix.Key(), data[0].Key(), data[1].Key()
	})
	// open opens a writer of one group of float64 keys with no index, from the second
	// at.
	open := func(ctx SpecContext, at telem.TimeStamp, keys ...channel.Key) *cesium.Writer {
		GinkgoHelper()
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: channel.Keys(keys).Uint32()}},
			Types: lo.SliceToMap(
				keys,
				func(k channel.Key) (cesium.ChannelKey, telem.DataType) {
					return uint32(k), telem.Float64T
				},
			),
			Start: at * telem.SecondTS,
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
			return k.Key == uint32(clock) && len(k.Users) > 0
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
	removed := func(keys ...channel.Key) {
		GinkgoHelper()
		for _, k := range keys {
			Expect(node.Storage.TS.Keys()).ToNot(ContainElement(liveKey(k)))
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

	Describe("A delete of channels", func() {
		It("Should keep the clock while a channel uses it, and delete it with the "+
			"last one, one delete after the other", func(ctx SpecContext) {
			write(ctx, seconds(1, 2, 3), a, b)
			svc, _ := start(ctx)
			deleteChannels(ctx, svc, a)
			Eventually(pendingDrops).WithArguments(ctx, node.DB).Should(BeEmpty())
			removed(a)
			Expect(isClock()).To(BeTrue())
			Expect(values(ctx, b)).To(Equal([]float64{1, 2, 3}))
			deleteChannels(ctx, svc, b)
			ended()
			removed(b)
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
			Eventually(pendingDrops).WithArguments(ctx, node.DB).Should(BeEmpty())
			removed(a, b)
			ended()
		})

		It("Should keep an index channel after a delete of the channel that it times",
			func(ctx SpecContext) {
				ix := index
				data := distchannel.NewKey(node.Identity.HostKey, 901)
				writeTimed(ctx, node.Storage.TS, ix, data, telem.SecondTS)
				drop := channel.PendingDrop{Key: uuid.New(), Keys: []channel.Key{data}}
				Expect(gorp.WrapWriter[uuid.UUID, *channel.PendingDrop](node.DB).
					Set(ctx, &drop)).To(Succeed())
				start(ctx)
				Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
				removed(data)
				Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(ix)))
				Expect(MustSucceed(node.Storage.TS.Read(
					ctx,
					telem.TimeRangeMax,
					uint32(ix),
				)).Get(uint32(ix)).Len()).To(Equal(int64(3)))
			})

		It("Should delete nothing and keep the note when the lookup of what holds the "+
			"clock fails, and end the clock at the next start", func(ctx SpecContext) {
			write(ctx, seconds(1, 2, 3), a, b)
			svc, stop := start(ctx)
			deleteChannels(ctx, svc, a)
			Eventually(pendingDrops).WithArguments(ctx, node.DB).Should(BeEmpty())
			retired := gorp.WrapWriter[channel.Key, *channel.RetiredClock](node.DB)
			Expect(retired.Set(ctx, &channel.RetiredClock{Key: clock})).To(Succeed())
			corrupt[channel.RetiredClock](ctx, node.DB, clock)
			deleteChannels(ctx, svc, b)
			Eventually(failedDrops).WithArguments(ctx, node.DB).Should(HaveLen(1))
			Expect(pendingDrops(ctx, node.DB)).To(HaveLen(1))
			Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(b)))
			Expect(isClock()).To(BeTrue())
			stop()
			Expect(retired.Delete(ctx, clock)).To(Succeed())
			start(ctx)
			Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
			Expect(failedDrops(ctx, node.DB)).To(BeEmpty())
			removed(b)
			ended()
		})

		It("Should keep the drop of a channel that only an unreadable part holds, and "+
			"delete it at the next start once the part reads", func(ctx SpecContext) {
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
			// Storage cannot tell whether b holds the stamps of other keys, so it keeps
			// b.
			svc, stop := start(ctx)
			deleteChannels(ctx, svc, a, b)
			Eventually(failedDrops).WithArguments(ctx, node.DB).Should(HaveLen(1))
			Expect(pendingDrops(ctx, node.DB)).To(HaveLen(1))
			removed(a)
			Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(b)))
			stop()
			tsFS.SetOptions()
			start(ctx)
			Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
			Expect(failedDrops(ctx, node.DB)).To(BeEmpty())
			removed(a, b)
			// The drop of a ended at the first start, so storage tries the removal of a
			// again only at its next delete or its next Open. The clock waits for a.
			Expect(
				node.Storage.TS.WaitRemoved(ctx, []cesium.ChannelKey{uint32(clock)}),
			).
				To(SatisfyAll(
					Satisfy(func(err error) bool {
						return errors.Is(err, cesium.ErrRemoveFailed)
					}),
					MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", a))),
				))
			Expect(node.Storage.TS.Delete([]cesium.ChannelKey{uint32(a)})).To(Succeed())
			ended()
		})

		It("Should end the clock at the start after a crash between the commit of "+
			"a delete and its storage delete", func(ctx SpecContext) {
			write(ctx, seconds(1, 2, 3), a, b)
			stopped := MustSucceed(channel.OpenService(ctx, cfg))
			deleteChannels(ctx, stopped, a, b)
			Expect(stopped.Close()).To(Succeed())
			Expect(pendingDrops(ctx, node.DB)).ToNot(BeEmpty())
			Expect(isClock()).To(BeTrue())
			start(ctx)
			Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
			removed(a, b)
			ended()
		})
	})

	Describe("Purge", func() {
		It("Should keep the clock while a kept channel uses it, and remove it with "+
			"the last one", func(ctx SpecContext) {
			p := distchannel.NewKey(node.Identity.HostKey, 900)
			q := distchannel.NewKey(node.Identity.HostKey, 901)
			write(ctx, seconds(1, 2, 3), p, q)
			Expect(channel.Purge(ctx, node.DB, node.Storage.TS, []channel.Key{p})).
				To(BeEmpty())
			removed(p)
			Expect(isClock()).To(BeTrue())
			Expect(values(ctx, q)).To(Equal([]float64{1, 2, 3}))
			Expect(channel.Purge(ctx, node.DB, node.Storage.TS, []channel.Key{q})).
				To(BeEmpty())
			removed(q)
			ended()
		})
	})
})

// A group with no index continues the clock of its channels' kept data, unless the
// channel service records that clock as a channel that can hold stamps of its own.
var _ = Describe("Recorded clocks", func() {
	fresh := distchannel.NewKey(7, 9)
	var node testutil.Node
	BeforeEach(func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{
				TSFS:      xfs.NewMem(),
				ClockKeys: clockKeys(fresh),
			},
		))
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
	})
	// create creates an index channel and a data channel on it in one transaction.
	create := func(ctx context.Context, svc *channel.Service) (index, data channel.Key) {
		GinkgoHelper()
		ix := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
		}
		d := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			if err := w.Create(ctx, &ix); err != nil {
				return err
			}
			return w.Create(ctx, &d)
		})).To(Succeed())
		return ix.Key(), d.Key()
	}
	write := func(ctx SpecContext, index, data channel.Key) {
		GinkgoHelper()
		writeTimed(ctx, node.Storage.TS, index, data, telem.SecondTS)
	}

	It("Should record an index channel that a create commits", func(ctx SpecContext) {
		svc := openService(ctx, node)
		index, data := create(ctx, svc)
		write(ctx, index, data)
		Expect(clockOf(ctx, node.Storage.TS, data)).To(Equal(fresh))
	})

	It(
		"Should record the index channels in the table when it opens",
		func(ctx SpecContext) {
			cfg, _ := serviceConfig(ctx, node, node.DB)
			svc := MustSucceed(channel.OpenService(ctx, cfg))
			index, data := create(ctx, svc)
			Expect(svc.Close()).To(Succeed())
			write(ctx, index, data)
			node.Storage.TS.SetRecordedClocks(nil)
			StartRun(MustOpen(channel.OpenService(ctx, cfg)).Run)
			Expect(clockOf(ctx, node.Storage.TS, data)).To(Equal(fresh))
		},
	)

	It(
		"Should record both index channels of two concurrent creates",
		func(ctx SpecContext) {
			svc := openService(ctx, node)
			var (
				wg      sync.WaitGroup
				indexes [2]channel.Key
				data    [2]channel.Key
			)
			for i := range indexes {
				wg.Go(func() {
					defer GinkgoRecover()
					indexes[i], data[i] = create(ctx, svc)
				})
			}
			wg.Wait()
			for i := range indexes {
				write(ctx, indexes[i], data[i])
				Expect(clockOf(ctx, node.Storage.TS, data[i])).To(Equal(fresh))
			}
		},
	)

	Describe("a channel of timestamps that is no index", func() {
		var (
			svc        *channel.Service
			kept, data channel.Key
		)
		BeforeEach(func(ctx SpecContext) {
			svc = openService(ctx, node)
			kept = createTyped(ctx, node.DB, svc, telem.TimestampT).Key()
			data = createTyped(ctx, node.DB, svc, telem.Float64T).Key()
			write(ctx, kept, data)
			Expect(gorp.WrapWriter[channel.Key, *channel.RetiredClock](node.DB).
				Set(ctx, &channel.RetiredClock{
					Key: kept, Users: channel.Keys{data},
				})).To(Succeed())
		})
		// retype makes kept a channel of int64 and creates one of timestamps, which
		// makes the service read the table again.
		retype := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ChangeDataType(ctx, kept, telem.Int64T)
			})).To(Succeed())
			createTyped(ctx, node.DB, svc, telem.TimestampT)
		}

		It("Should record one that a create commits", func(ctx SpecContext) {
			Expect(clockOf(ctx, node.Storage.TS, data)).To(Equal(fresh))
		})

		It("Should record one that changes its data type", func(ctx SpecContext) {
			retype(ctx)
			Expect(clockOf(ctx, node.Storage.TS, data)).To(Equal(fresh))
		})

		DescribeTable("Should leave the stamps of its channels at a delete", func(
			ctx SpecContext, change func(SpecContext),
		) {
			change(ctx)
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, kept, false)
			})).To(Succeed())
			Eventually(func() []channel.PendingDrop {
				return pendingDrops(ctx, node.DB)
			}).Should(BeEmpty())
			read := MustSucceed(
				node.Storage.TS.Read(ctx, telem.TimeRangeMax, uint32(data)),
			)
			Expect(read.Len()).To(Equal(int64(3)))
		},
			Entry("of one of timestamps", func(SpecContext) {}),
			Entry("of one with a changed data type", retype),
		)
	})

	It(
		"Should stop recording an index channel that a delete takes",
		func(ctx SpecContext) {
			svc := openService(ctx, node)
			index, data := create(ctx, svc)
			_, other := create(ctx, svc)
			write(ctx, index, other)
			Expect(clockOf(ctx, node.Storage.TS, other)).To(Equal(fresh))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				if err := w.Delete(ctx, data, false); err != nil {
					return err
				}
				return w.Delete(ctx, index, false)
			})).To(Succeed())
			Expect(clockOf(ctx, node.Storage.TS, other)).To(Equal(index))
		},
	)

	It("Should keep the clock when the delete of its last user ends it", func(
		ctx SpecContext,
	) {
		cfg, _ := serviceConfig(ctx, node, node.DB)
		svc := MustOpen(channel.OpenService(ctx, cfg))
		data := createTyped(ctx, node.DB, svc, telem.Float64T)
		Expect(writeSamples(ctx, node.Storage.TS, data.Key())).To(Equal(fresh))
		Expect(node.Storage.TS.Clocks(
			ctx,
			[]cesium.ChannelKey{uint32(data.Key())},
			telem.TimeRange{},
		)).To(Equal([]cesium.ChannelKey{uint32(fresh)}))
		// The record of the clock goes past the service, and before Run starts.
		record := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			RawKey:   fresh,
			DataType: telem.TimestampT,
		}
		Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
			Entry(&record).
			Exec(ctx, node.DB)).To(Succeed())
		StartRun(svc.Run)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, data.Key(), false)
		})).To(Succeed())
		Eventually(pendingDrops).WithArguments(ctx, node.DB).Should(BeEmpty())
		Eventually(node.Storage.TS.Keys).
			ShouldNot(ContainElement(HaveField("Key", uint32(data.Key()))))
		// The clock keeps its stamps with no user left.
		Expect(node.Storage.TS.Keys()).To(ContainElement(SatisfyAll(
			liveKey(fresh),
			HaveField("Users", BeEmpty()),
			HaveField("Size", BeNumerically(">", 0)),
		)))
	})
})
