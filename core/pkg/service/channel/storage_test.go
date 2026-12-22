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
	"strings"
	"uuid"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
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

// writeIndex writes samples of an index channel of key to ts alone, which gives key
// storage.
func writeIndex(ctx context.Context, ts *cesium.DB, key channel.Key) {
	GinkgoHelper()
	w := MustSucceed(ts.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{uint32(key)},
		Types: cesiumtestutil.Types(cesiumtestutil.Channel{
			Key:      uint32(key),
			IsIndex:  true,
			DataType: telem.TimestampT,
		}),
		Clock: uint32(key),
		Start: telem.SecondTS,
	}))
	MustSucceed2(w.Write(ctx, telem.UnaryFrame(
		uint32(key),
		telem.NewSeriesSecondsTSV(1, 2, 3),
	), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
}

// liveKey matches a stored key of storage that is key and has no delete in progress.
func liveKey(key channel.Key) types.GomegaMatcher {
	return SatisfyAll(HaveField("Key", uint32(key)), HaveField("Deleted", BeFalse()))
}

var _ = Describe("Storage", func() {
	var node testutil.Node
	BeforeEach(func(ctx SpecContext) { node = testutil.NewNode(ctx) })
	pendingDrops := func(ctx context.Context, r gorp.Snapshot) []channel.PendingDrop {
		GinkgoHelper()
		var found []channel.PendingDrop
		Expect(
			gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *channel.PendingDrop](), &found).
				Exec(ctx, r),
		).To(Succeed())
		return found
	}
	createIndex := func(ctx SpecContext, svc *channel.Service) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	keptData := func(ctx context.Context) (status.Status[any], error) {
		var st status.Status[any]
		err := gorp.BindValue(gorp.NewRetrieve[status.Key, *status.Status[any]]().
			Where(gorp.MatchKeys[status.Key, *status.Status[any]]("channel_kept_data")),
			&st).
			Exec(ctx, node.DB)
		return st, err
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
			ch := createIndex(ctx, stopped)
			writeIndex(ctx, node.Storage.TS, ch.Key())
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
			ch := createIndex(ctx, svc)
			writeIndex(ctx, node.Storage.TS, ch.Key())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(svc.NewWriter(tx).Delete(ctx, ch.Key(), false)).To(Succeed())
				saved := pendingDrops(ctx, tx)
				Expect(saved).To(HaveLen(1))
				Expect(saved[0].Keys).To(ConsistOf(ch.Key()))
				return nil
			})).To(Succeed())
			Eventually(pendingDrops).WithArguments(ctx, node.DB).Should(BeEmpty())
			Expect(node.Storage.TS.Keys()).ToNot(ContainElement(liveKey(ch.Key())))
		})

		It("Should save no pending drop when the delete's transaction does not commit",
			func(ctx SpecContext) {
				svc := openService(ctx, node)
				ch := createIndex(ctx, svc)
				writeIndex(ctx, node.Storage.TS, ch.Key())
				aborted := errors.New("aborted")
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					Expect(svc.NewWriter(tx).Delete(ctx, ch.Key(), false)).To(Succeed())
					return aborted
				})).To(MatchError(aborted))
				Expect(pendingDrops(ctx, node.DB)).To(BeEmpty())
				Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(ch.Key())))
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
				Dirname:           "data",
				Version:           "0.0.0",
				KVFS:              vfs.NewMem(),
				TSFS:              xfs.NewMem(),
				PointerLogEnabled: new(true),
				LogFileSize:       8 << 20,
				ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
					return []cesium.ChannelKey{uint32(clock)}, nil
				},
			}
			// The Core wrote data on a clock that storage picked, then committed the
			// delete of data and crashed before its storage delete.
			crashed := MustSucceed(storage.OpenLayer(ctx, cfg))
			stop := StartRun(crashed.Run)
			crashed.TS.SetRecordedClocks(nil)
			w := MustSucceed(crashed.TS.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(data)}}},
				Types: map[cesium.ChannelKey]telem.DataType{
					uint32(data): telem.Float64T,
				},
				Start: telem.SecondTS,
			}))
			Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{uint32(clock)}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{uint32(clock), uint32(data)},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV(1.0, 2.0, 3.0),
				},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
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
				key := distchannel.NewKey(node.Identity.HostKey, 900)
				writeIndex(ctx, node.Storage.TS, key)
				svc := openService(ctx, node)
				ch := createIndex(ctx, svc)
				Expect(ch.LocalKey).To(BeNumerically(">", 900))
			})

		DescribeTable("Should start the clock keys of a store with no clock counter "+
			"above each key that its records and storage hold",
			func(ctx SpecContext, recorded, stored channel.Key) {
				createStored(ctx, node.DB, channel.Channel{
					Name:        channeltestutil.UniqueChannelName(),
					Leaseholder: recorded.Lease(),
					LocalKey:    recorded.LocalKey(),
					DataType:    telem.TimestampT,
					IsIndex:     true,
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
			recorded := createIndex(ctx, svc)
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

	// failingStorage returns a node whose time-series engine runs on a file system that
	// can fail, and that file system.
	failingStorage := func(ctx SpecContext) (testutil.Node, *FaultyFS) {
		GinkgoHelper()
		tsFS := WrapFaultyFS(xfs.NewMem())
		store := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname: "data",
			Version: "0.0.0",
			KVFS:    vfs.NewMem(),
			TSFS:    tsFS,
		}))
		StartRun(store.Run)
		return testutil.NewNode(ctx, distribution.LayerConfig{Storage: store}), tsFS
	}
	failedDrops := func(ctx SpecContext, node testutil.Node) []status.Status[any] {
		GinkgoHelper()
		var raised []status.Status[any]
		Expect(
			gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]](), &raised).
				Exec(ctx, node.DB),
		).To(Succeed())
		return lo.Filter(raised, func(st status.Status[any], _ int) bool {
			return strings.HasPrefix(st.Key, "channel_drop_failed/")
		})
	}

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
		Expect(failedDrops(ctx, node)).To(ConsistOf(SatisfyAll(
			HaveField("Key", "channel_drop_failed/"+drop.Key.String()),
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Failed to delete the data of deleted channels"),
			HaveField("Description", SatisfyAll(
				ContainSubstring(fmt.Sprintf("channels %d.", key)),
				ContainSubstring(ErrFault.Error()),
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
			Expect(failedDrops(ctx, node)).To(BeEmpty())
		})

	It("Should keep a pending drop whose storage delete fails at runtime, and raise "+
		"its status", func(ctx SpecContext) {
		node, tsFS := failingStorage(ctx)
		svc := openService(ctx, node)
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		writeIndex(ctx, node.Storage.TS, ch.Key())
		tsFS.SetOptions(WithFailWriteAt())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		Eventually(failedDrops).WithArguments(ctx, node).
			Should(ConsistOf(HaveField(
				"Description",
				ContainSubstring(fmt.Sprintf("channels %d.", ch.Key())),
			)))
		tsFS.SetOptions()
		Expect(pendingDrops(ctx, node.DB)).To(HaveLen(1))
		Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(ch.Key())))
	})
})
