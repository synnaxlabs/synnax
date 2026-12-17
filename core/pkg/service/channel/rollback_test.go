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
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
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
	create := func(ctx context.Context, chs *[]channel.Channel) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, chs)
		})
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

	It("Should delete only the storage channels that a failed create made",
		func(ctx SpecContext) {
			created := []channel.Channel{newIndex()}
			Expect(create(ctx, &created)).To(Succeed())
			first := created[0]
			made := distchannel.NewKey(first.Leaseholder, first.LocalKey+1)
			taken := distchannel.NewKey(first.Leaseholder, first.LocalKey+2)
			Expect(node.Storage.TS.CreateChannel(ctx, cesium.Channel{
				Key:      cesium.ChannelKey(taken),
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			Expect(create(ctx, &[]channel.Channel{newIndex(), newIndex()})).
				To(MatchError(ContainSubstring("already exists")))
			Expect(stored(ctx, made)).To(MatchError(cesium.ErrChannelNotFound))
			Expect(stored(ctx, taken)).To(Succeed())
		})
})
