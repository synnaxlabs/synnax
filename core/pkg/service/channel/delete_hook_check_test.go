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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	xfstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete hook", func() {
	index := func() channel.Channel {
		return channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
	}
	// A stored channel is in Cesium only through its data, so a spec that deletes the
	// storage of an index writes these stamps to it first.
	indexStamps := telem.NewSeriesSecondsTSV(1, 2)
	writeStamps := func(ctx SpecContext, ts *cesium.DB, ch channel.Channel) {
		GinkgoHelper()
		key := cesium.ChannelKey(ch.Key())
		Expect(commitFrame(
			ctx,
			ts,
			key,
			telem.SecondTS,
			telem.UnaryFrame(key, indexStamps),
		)).To(Succeed())
	}

	It("Should finish a later commit after a storage delete that fails", func(
		ctx SpecContext,
	) {
		base := DeferClose(storagetestutil.OpenLayer(ctx))
		fsys := xfstestutil.WrapFaultyFS(xfs.NewMem())
		ts := DeferCloseContext(MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fsys))))
		StartRun(ts.Run)
		node := testutil.NewNode(ctx, distribution.LayerConfig{
			Storage: &storage.Layer{
				KV:                base.KV,
				TS:                ts,
				Gorp:              base.Gorp,
				PointerLogEnabled: true,
			},
		})
		cfg, _ := serviceConfig(ctx, node, node.DB)
		svc := MustOpen(channel.OpenService(ctx, cfg))
		StartRun(svc.Run)
		// A Core always has readers of Observe, which order the delivery of commits.
		DeferCleanup(node.DB.Observe().OnChange(func(context.Context, gorp.Commit) {}))
		ch := index()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		writeStamps(ctx, ts, ch)
		// A storage delete fails only when its intent fails to append to the log.
		fsys.SetOptions(xfstestutil.WithFailWriteAt())
		deleted := make(chan error, 1)
		go func() {
			deleted <- node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})
		}()
		Eventually(deleted).Should(Receive(BeNil()))
		// The status shows that the storage delete ran, and failed, before the fault
		// goes.
		Eventually(func(g Gomega) {
			var errs []status.Status[any]
			g.Expect(cfg.Status.NewRetrieve[any]().
				Where(status.MatchVariants[any](status.VariantError)).
				Entries(&errs).
				Exec(ctx, node.DB)).To(Succeed())
			g.Expect(errs).To(ContainElement(HaveField(
				"Message",
				"Failed to delete the data of deleted channels",
			)))
		}).Should(Succeed())
		fsys.SetOptions()
		later := index()
		created := make(chan error, 1)
		go func() {
			created <- node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &later)
			})
		}()
		Eventually(created).Should(Receive(BeNil()))
	})

	It("Should keep the storage of an index whose delete is refused in a "+
		"transaction that commits", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		svc := openService(ctx, node)
		idx := index()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &idx)
		})).To(Succeed())
		data := channel.Channel{
			Name:       channeltestutil.UniqueChannelName(),
			DataType:   telem.Int64T,
			LocalIndex: idx.LocalKey,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		writeStamps(ctx, node.Storage.TS, idx)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			Expect(svc.NewWriter(tx).Delete(ctx, idx.Key(), false)).To(MatchError(
				gorp.RestrictError{
					Target:    gorp.NewTarget("channel", idx.Key()),
					Holder:    gorp.NewTarget("channel", data.Key()),
					Reference: "index",
				},
			))
			return nil
		})).To(Succeed())
		key := cesium.ChannelKey(idx.Key())
		fr := MustSucceed(node.Storage.TS.Read(ctx, telem.TimeRangeMax, key))
		Expect(fr.Get(key).Data()).To(Equal(indexStamps.Data))
	})
})
