// Copyright 2027 Synnax Labs, Inc.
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
	"uuid"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Storage", func() {
	var node testutil.Node
	BeforeEach(func(ctx SpecContext) { node = testutil.NewNode(ctx) })
	keptData := func(ctx context.Context) (status.Status[any], error) {
		return storedStatus(ctx, node.DB, "channel_kept_data")
	}

	Describe("Run", func() {
		It("Should return an error from a second Run", func(ctx SpecContext) {
			svc := openService(ctx, node)
			Expect(svc.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
		It("Should not close while Run runs", func(ctx SpecContext) {
			svc := openService(ctx, node)
			Expect(svc.Close()).To(MatchError(ContainSubstring("while Run runs")))
		})
		It("Should return an error from a Run after Close", func(ctx SpecContext) {
			cfg, _ := serviceConfig(ctx, node, node.DB)
			svc := MustSucceed(channel.OpenService(ctx, cfg))
			Expect(svc.Close()).To(Succeed())
			Expect(svc.Run(ctx)).To(MatchError(ContainSubstring("after close")))
		})
		It("Should run a delete that Run did not run at the next start", func(
			ctx SpecContext,
		) {
			cfg, _ := serviceConfig(ctx, node, node.DB)
			stopped := MustSucceed(channel.OpenService(ctx, cfg))
			ch := createTyped(ctx, node.DB, stopped, telem.Float64T)
			writeSamples(ctx, node.Storage.TS, ch.Key())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return stopped.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
			Expect(stopped.Close()).To(Succeed())
			Expect(pendingDrops(ctx, node.DB)).To(HaveLen(1))
			Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(ch.Key())))
			StartRun(MustOpen(channel.OpenService(ctx, cfg)).Run)
			Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
			Expect(node.Storage.TS.Keys()).ToNot(ContainElement(liveKey(ch.Key())))
		})
	})

	Describe("Delete", func() {
		It("Should save a pending drop with the delete's records, and clear it once "+
			"the storage is gone", func(ctx SpecContext) {
			svc := openService(ctx, node)
			chs := make([]channel.Channel, 2)
			for i := range chs {
				chs[i] = createTyped(ctx, node.DB, svc, telem.Float64T)
				writeSamples(ctx, node.Storage.TS, chs[i].Key())
			}
			names := channeltestutil.Handles(chs)
			stored := ContainElements(liveKey(chs[0].Key()), liveKey(chs[1].Key()))
			neither := Not(ContainElement(
				SatisfyAny(liveKey(chs[0].Key()), liveKey(chs[1].Key())),
			))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(svc.NewWriter(tx).DeleteManyByHandles(ctx, names, false)).
					To(Succeed())
				saved := pendingDrops(ctx, tx)
				Expect(saved).To(HaveLen(1))
				Expect(saved[0].Keys).To(ConsistOf(channel.KeysFromChannels(chs)))
				Expect(node.Storage.TS.Keys()).To(stored)
				return nil
			})).To(Succeed())
			Eventually(pendingDrops).WithArguments(ctx, node.DB).Should(BeEmpty())
			Expect(node.Storage.TS.Keys()).To(neither)
		})

		It("Should save no pending drop when the delete's transaction does not commit",
			func(ctx SpecContext) {
				svc := openService(ctx, node)
				ch := createTyped(ctx, node.DB, svc, telem.Float64T)
				writeSamples(ctx, node.Storage.TS, ch.Key())
				aborted := errors.New("aborted")
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					Expect(svc.NewWriter(tx).Delete(ctx, ch.Key(), false)).To(Succeed())
					return aborted
				})).To(MatchError(aborted))
				Consistently(node.Storage.TS.Keys).
					Should(ContainElement(liveKey(ch.Key())))
				Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
			})
	})

	Describe("Open", func() {
		It("Should drop the storage of a pending drop left by a crash, then clear it",
			func(ctx SpecContext) {
				key := distchannel.NewKey(node.Identity.HostKey, 900)
				writeIndex(ctx, node.Storage.TS, key)
				Expect(gorp.WrapWriter[uuid.UUID, *channel.PendingDrop](node.DB).Set(
					ctx,
					&channel.PendingDrop{Key: uuid.New(), Keys: []channel.Key{key}},
				)).To(Succeed())
				openService(ctx, node)
				Expect(node.Storage.TS.Keys()).ToNot(ContainElement(liveKey(key)))
				Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
				Expect(keptData(ctx)).Error().To(MatchError(query.ErrNotFound))
			})

		It("Should end the clock with no channel that a pending drop left by a crash "+
			"ends", func(ctx SpecContext) {
			clock := distchannel.NewKey(7, 9)
			data := distchannel.NewKey(1, 900)
			cfg := storage.LayerConfig{
				Dirname:     "data",
				Version:     "0.0.0",
				KVFS:        vfs.NewMem(),
				TSFS:        xfs.NewMem(),
				LogFileSize: 8 << 20,
				ClockKeys:   clockKeys(clock),
			}
			// The Core wrote data on a clock that storage picked, then committed the
			// delete of data and crashed before its storage delete.
			crashed := MustSucceed(storage.OpenLayer(ctx, cfg))
			stop := StartRun(crashed.Run)
			crashed.TS.SetRecordedClocks(nil)
			Expect(writeSamples(ctx, crashed.TS, data)).To(Equal(clock))
			Expect(gorp.WrapWriter[uuid.UUID, *channel.PendingDrop](crashed.Gorp).Set(
				ctx,
				&channel.PendingDrop{Key: uuid.New(), Keys: []channel.Key{data}},
			)).To(Succeed())
			stop()
			Expect(crashed.Close(ctx)).To(Succeed())
			store := MustOpenContext(storage.OpenLayer(ctx, cfg))
			StartRun(store.Run)
			node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
			svcCfg, _ := serviceConfig(ctx, node, node.DB)
			StartRun(MustOpen(channel.OpenService(ctx, svcCfg)).Run)
			Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
			Expect(node.Storage.TS.Keys()).ToNot(ContainElement(
				SatisfyAny(liveKey(data), liveKey(clock)),
			))
		})

		It("Should give a new channel a key above each key that storage holds",
			func(ctx SpecContext) {
				key := distchannel.NewKey(node.Identity.HostKey+2, 900)
				writeIndex(ctx, node.Storage.TS, key)
				svc := openService(ctx, node)
				Expect(
					createTyped(ctx, node.DB, svc, telem.Float64T).Key(),
				).To(Equal(key + 1))
			})

		It("Should give a new channel no key of a deleted index that kept data uses",
			func(ctx SpecContext) {
				// New keys start above the keys of the host, so only a key of another
				// node can clash. The index has the higher key, so the key of the data
				// channel alone does not protect it.
				data := distchannel.NewKey(node.Identity.HostKey+2, 60_000)
				index := distchannel.NewKey(node.Identity.HostKey+2, 60_001)
				writeTimed(ctx, node.Storage.TS, index, data, telem.SecondTS)
				// The data channel uses index as its clock, so Cesium keeps it.
				Expect(node.Storage.TS.Delete([]cesium.ChannelKey{uint32(index)})).
					To(Succeed())
				cfg, _ := serviceConfig(ctx, node, node.DB)
				svc := MustOpen(channel.OpenService(ctx, cfg))
				Expect(createTyped(ctx, node.DB, svc, telem.Int64T).Key()).
					To(BeNumerically(">", index))
			})

		DescribeTable("Should start the clock keys of a store with no clock counter "+
			"above each key that its records and storage hold",
			func(ctx SpecContext, recorded, stored channel.Key) {
				createStored(ctx, node.DB, channel.Channel{
					Handle:   channeltestutil.UniqueChannelName(),
					RawKey:   recorded,
					DataType: telem.Float64T,
				})
				writeIndex(ctx, node.Storage.TS, stored)
				openService(ctx, node)
				lease := MustSucceed(distchannel.NewClockLease(
					distchannel.ClockLeaseConfig{
						ErrorHandler: func(err error) { Fail(err.Error()) },
					},
				))
				lease.Bind(node.Channel)
				Expect(lease.Take(ctx, 1)).
					To(Equal(distchannel.Keys{max(recorded, stored) + 1}))
			},
			Entry(
				"when a record with no data holds the highest key",
				distchannel.NewKey(3, 5),
				distchannel.NewKey(2, 9),
			),
			Entry(
				"when storage holds the highest key",
				distchannel.NewKey(2, 9),
				distchannel.NewKey(4, 9),
			),
		)

		It("Should warn of data with no channel record, and clear the warning once "+
			"none is left", func(ctx SpecContext) {
			cfg, _ := serviceConfig(ctx, node, node.DB)
			reopen := func() {
				GinkgoHelper()
				Expect(MustSucceed(channel.OpenService(ctx, cfg)).Close()).To(Succeed())
			}
			svc := MustSucceed(channel.OpenService(ctx, cfg))
			recorded := createTyped(ctx, node.DB, svc, telem.Float64T)
			Expect(svc.Close()).To(Succeed())
			key := distchannel.NewKey(node.Identity.HostKey, 900)
			writeIndex(ctx, node.Storage.TS, key)
			reopen()
			st := MustSucceed(keptData(ctx))
			Expect(st.Variant).To(Equal(status.VariantWarning))
			Expect(st.Message).To(Equal("Found data with no channel"))
			Expect(st.Description).To(SatisfyAll(
				ContainSubstring(fmt.Sprintf("channels %d (", key)),
				ContainSubstring("restore the channel records from a backup"),
				ContainSubstring(fmt.Sprintf("synnax purge %d.", key)),
				Not(ContainSubstring(fmt.Sprintf("%d", recorded.Key()))),
			))
			Expect(node.Storage.TS.Delete([]cesium.ChannelKey{uint32(key)})).
				To(Succeed())
			reopen()
			Expect(keptData(ctx)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should raise no warning for a clock with no channel, and lease no key up "+
			"to it", func(ctx SpecContext) {
			clock := distchannel.NewKey(7, 9)
			var cfg channel.ServiceConfig
			node, cfg = openNodeWithClock(ctx, clock)
			StartRun(MustOpen(channel.OpenService(ctx, cfg)).Run)
			Expect(keptData(ctx)).Error().To(MatchError(query.ErrNotFound))
			lease := MustSucceed(distchannel.NewClockLease(
				distchannel.ClockLeaseConfig{
					ErrorHandler: func(err error) { Fail(err.Error()) },
				},
			))
			lease.Bind(node.Channel)
			Expect(lease.Take(ctx, 1)).To(Equal(distchannel.Keys{clock + 1}))
		})

		It("Should raise no warning for a channel directory that holds no data and "+
			"has no channel record", func(ctx SpecContext) {
			key := distchannel.NewKey(1, 950)
			cfg := storage.LayerConfig{
				Dirname: "data",
				Version: "0.0.0",
				KVFS:    vfs.NewMem(),
				TSFS:    xfs.NewMem(),
			}
			// An older Core wrote a directory with only metadata for a virtual channel.
			Expect(MustSucceed(storage.OpenLayer(ctx, cfg)).Close(ctx)).To(Succeed())
			Expect(oldlayout.Write(
				MustSucceed(cfg.TSFS.Sub(path.Join("data", "cesium"))),
				oldlayout.Key{Channel: oldlayout.Channel{
					Key:      cesium.ChannelKey(key),
					DataType: telem.Float32T,
					Virtual:  true,
					Version:  3,
				}},
			)).To(Succeed())
			store := MustOpenContext(storage.OpenLayer(ctx, cfg))
			StartRun(store.Run)
			node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
			Expect(node.Storage.TS.Keys()).To(ContainElement(SatisfyAll(
				HaveField("Key", uint32(key)),
				HaveField("Size", BeZero()),
				HaveField("Deleted", BeFalse()),
			)))
			svcCfg, _ := serviceConfig(ctx, node, node.DB)
			Expect(MustSucceed(channel.OpenService(ctx, svcCfg)).Close()).To(Succeed())
			Expect(keptData(ctx)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	It("Should keep a pending drop whose storage delete fails at open, raise one "+
		"status for it at each start, and leave its keys out of the warning", func(
		ctx SpecContext,
	) {
		node, tsFS := failingStorage(ctx)
		key := distchannel.NewKey(node.Identity.HostKey, 900)
		writeIndex(ctx, node.Storage.TS, key)
		drop := channel.PendingDrop{Key: uuid.New(), Keys: []channel.Key{key}}
		Expect(
			gorp.WrapWriter[uuid.UUID, *channel.PendingDrop](node.DB).Set(ctx, &drop),
		).
			To(Succeed())
		tsFS.SetOptions(WithFailWriteAt())
		cfg, _ := serviceConfig(ctx, node, node.DB)
		for range 2 {
			Expect(MustSucceed(channel.OpenService(ctx, cfg)).Close()).To(Succeed())
		}
		tsFS.SetOptions()
		Expect(pendingDrops(ctx, node.DB)).To(HaveLen(1))
		Expect(failedDrops(ctx, node.DB)).To(ConsistOf(SatisfyAll(
			HaveField("Key", "channel_drop_failed/"+drop.Key.String()),
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Failed to delete the data of deleted channels"),
			HaveField("Description", SatisfyAll(
				ContainSubstring(fmt.Sprintf("channels %d.", key)),
				MatchRegexp("(?i)"+ErrFault.Error()),
			)),
		)))
		Expect(keptData(ctx)).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should remove the status of a failed drop once its storage delete succeeds",
		func(ctx SpecContext) {
			key := distchannel.NewKey(node.Identity.HostKey, 900)
			writeIndex(ctx, node.Storage.TS, key)
			drop := channel.PendingDrop{Key: uuid.New(), Keys: []channel.Key{key}}
			Expect(gorp.WrapWriter[uuid.UUID, *channel.PendingDrop](node.DB).
				Set(ctx, &drop)).To(Succeed())
			Expect(gorp.WrapWriter[status.Key, *status.Status[any]](node.DB).Set(
				ctx,
				&status.Status[any]{
					Key:     "channel_drop_failed/" + drop.Key.String(),
					Variant: status.VariantError,
					Message: "Failed to delete the data of deleted channels",
				},
			)).To(Succeed())
			openService(ctx, node)
			Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
			Expect(failedDrops(ctx, node.DB)).To(BeEmpty())
		})

	It("Should keep a pending drop whose storage delete fails at runtime, raise its "+
		"status, and finish a later commit", func(ctx SpecContext) {
		node, tsFS := failingStorage(ctx)
		svc := openService(ctx, node)
		ch := createTyped(ctx, node.DB, svc, telem.Float64T)
		writeSamples(ctx, node.Storage.TS, ch.Key())
		// A Core always has readers of the commits, which order their delivery.
		DeferCleanup(node.DB.Observe().OnChange(func(context.Context, gorp.Commit) {}))
		tsFS.SetOptions(WithFailWriteAt())
		Eventually(async(func() error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})
		})).Should(Receive(BeNil()))
		Eventually(failedDrops).WithArguments(ctx, node.DB).
			Should(ConsistOf(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Failed to delete the data of deleted channels"),
				HaveField("Description", SatisfyAll(
					ContainSubstring(fmt.Sprintf("channels %d.", ch.Key())),
					MatchRegexp("(?i)"+ErrFault.Error()),
				)),
			)))
		tsFS.SetOptions()
		Eventually(async(func() channel.Channel {
			return createTyped(ctx, node.DB, svc, telem.Float64T)
		})).Should(Receive())
		Expect(pendingDrops(ctx, node.DB)).To(HaveLen(1))
		Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(ch.Key())))
	})
})

var _ = Describe("Stored samples", func() {
	var (
		node testutil.Node
		svc  *channel.Service
		data channel.Channel
	)
	// write commits series to data at timestamps, in the type of series.
	write := func(ctx SpecContext, timestamps, series telem.Series) {
		GinkgoHelper()
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(data.Key())}}},
			Types: map[cesium.ChannelKey]telem.DataType{
				uint32(data.Key()): series.DataType,
			},
			Start: timestamps.ValueAt[telem.TimeStamp](0),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{w.Clocks()[0], uint32(data.Key())},
			[]telem.Series{timestamps, series},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		svc = openService(ctx, node)
		data = createTyped(ctx, node.DB, svc, telem.Float32T)
	})

	It("Should return the types of the stored samples of a channel in a time range",
		func(ctx SpecContext) {
			write(ctx, telem.NewSeriesSecondsTSV(1, 2), telem.NewSeriesV[float32](1, 2))
			write(ctx, telem.NewSeriesSecondsTSV(3, 4), telem.NewSeriesV("a", "b"))
			Expect(svc.DataTypes(ctx, data.Key(), telem.TimeRangeMax)).
				To(Equal([]telem.DataType{telem.Float32T, telem.StringT}))
			Expect(svc.DataTypes(
				ctx,
				data.Key(),
				(3 * telem.SecondTS).Range(5*telem.SecondTS),
			)).To(Equal([]telem.DataType{telem.StringT}))
		},
	)

	It("Should return the time ranges of the stored samples of a channel", func(
		ctx SpecContext,
	) {
		const s = telem.SecondTS
		Expect(svc.TimesWithData(ctx, data.Key(), telem.TimeRangeMax)).To(BeEmpty())
		write(ctx, telem.NewSeriesSecondsTSV(1, 2), telem.NewSeriesV[float32](1, 2))
		write(ctx, telem.NewSeriesSecondsTSV(5, 6), telem.NewSeriesV[float32](3, 4))
		Expect(svc.TimesWithData(ctx, data.Key(), (2 * s).Range(10*s))).To(
			Equal([]telem.TimeRange{(2 * s).Range(2*s + 1), (5 * s).Range(6*s + 1)}),
		)
	})

	DescribeTable("Should return the end of what a delete left",
		func(ctx SpecContext, begin, end int, expected telem.TimeStamp) {
			Expect(svc.End(data.Key())).To(BeZero())
			for _, second := range []telem.TimeStamp{1, 2, 8} {
				write(ctx, telem.NewSeriesSecondsTSV(second),
					telem.NewSeriesV(float32(second)))
			}
			Expect(svc.End(data.Key())).To(Equal(8*telem.SecondTS + 1))
			Expect(node.Framer.DeleteTimeRange(
				ctx, channel.Keys{data.Key()}, telem.NewRangeSeconds(begin, end),
			)).To(Succeed())
			Expect(svc.End(data.Key())).To(Equal(expected))
		},
		Entry("of older samples", 0, 2, 8*telem.SecondTS+1),
		Entry("of the newest samples", 3, 9, 2*telem.SecondTS+1),
		Entry("of all samples", 0, 9, telem.TimeStamp(0)),
	)

	It("Should return each unit of the stored samples of a channel once", func(
		ctx SpecContext,
	) {
		write := func(second telem.TimeStamp, unit uint16) {
			GinkgoHelper()
			w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(data.Key())}}},
				Types: map[cesium.ChannelKey]telem.DataType{
					uint32(data.Key()): telem.Float32T,
				},
				Units: map[cesium.ChannelKey]uint16{uint32(data.Key()): unit},
				Start: second * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{w.Clocks()[0], uint32(data.Key())},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(second), telem.NewSeriesV[float32](1),
				},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		Expect(svc.StoredUnits(ctx, data.Key(), telem.TimeRangeMax)).To(BeEmpty())
		write(1, 0)
		write(2, 4)
		write(3, 0)
		Expect(svc.StoredUnits(ctx, data.Key(), telem.TimeRangeMax)).
			To(Equal([]channel.UnitKey{0, 4}))
		Expect(svc.StoredUnits(
			ctx,
			data.Key(),
			(2 * telem.SecondTS).Range(3*telem.SecondTS),
		)).To(Equal([]channel.UnitKey{4}))
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(svc.StoredUnits(ended, data.Key(), telem.TimeRangeMax)).Error().
			To(MatchError(context.Canceled))
	})

	It("Should return no types for a channel with no stored samples", func(
		ctx SpecContext,
	) {
		Expect(svc.DataTypes(ctx, data.Key(), telem.TimeRangeMax)).To(BeEmpty())
	})
})
