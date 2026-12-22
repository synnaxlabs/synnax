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
	alamostestutil "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	xfstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("Create rollback", func() {
	var (
		node testutil.Node
		svc  *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		svc = openService(ctx, node)
	})
	newIndex := func() channel.Channel {
		return channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
	}
	stored := func(ctx context.Context, key channel.Key) error {
		_, err := node.Storage.TS.RetrieveChannel(ctx, cesium.ChannelKey(key))
		return err
	}

	It("Should delete the storage channel of a create whose commit fails",
		func(ctx SpecContext) {
			ch := newIndex()
			rollback := errors.New("rollback")
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				gorp.BeforeCommit(tx, func(context.Context) error { return rollback })
				return nil
			})).To(MatchError(rollback))
			Expect(stored(ctx, ch.Key())).To(MatchError(cesium.ErrChannelNotFound))
			again := newIndex()
			again.Name = ch.Name
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &again)
			})).To(Succeed())
			Expect(stored(ctx, again.Key())).To(Succeed())
		})

	It("Should log a failed delete of the storage channel of a rolled back create",
		func(ctx SpecContext) {
			ins, logs := alamostestutil.ObservedInstrumentation(zapcore.ErrorLevel)
			base := DeferClose(storagetestutil.OpenLayer(ctx))
			fsys := xfstestutil.WrapFaultyFS(xfs.NewMem())
			ts := DeferCloseContext(
				MustSucceed(cesium.Open(ctx, "", cesium.WithFS(fsys))),
			)
			StartRun(ts.Run)
			node = testutil.NewNode(ctx, distribution.LayerConfig{
				Storage: &storage.Layer{
					KV:                base.KV,
					TS:                ts,
					Gorp:              base.Gorp,
					PointerLogEnabled: true,
				},
			})
			svc = openService(ctx, node, channel.ServiceConfig{Instrumentation: ins})
			ch := newIndex()
			rollback := errors.New("rollback")
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				gorp.BeforeCommit(tx, func(context.Context) error {
					// A storage delete fails when its entry fails to append to the log.
					fsys.SetOptions(xfstestutil.WithFailWriteAt())
					return rollback
				})
				return nil
			})).To(MatchError(rollback))
			Expect(logs.FilterMessageSnippet("create rolled back").Len()).To(Equal(1))
		})
})
