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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: the index of a calculated channel across folders",
	Ordered,
	ContinueOnFailure,
	func() {
		var (
			db     *gorp.DB
			svc    *channel.Service
			folder group.Group
			data   channel.Channel
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			cfg, groups := serviceConfig(ctx, node, node.DB)
			svc = MustOpen(channel.OpenService(ctx, cfg))
			folder = MustSucceed(
				groups.CreateOrRetrieve(ctx, "index_move", resource.TypeChannel),
			)
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			data = channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: idx.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
		})
		calculate := func(
			ctx context.Context,
			name string,
			g *group.Key,
		) channel.Channel {
			GinkgoHelper()
			calc := channel.Channel{
				Name:        name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
				Group:       g,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &calc, channel.FreeIndex())
			})).To(Succeed())
			return calc
		}
		// orphan makes a free index for name in the folder g. An older release left one
		// when it deleted a calculated channel.
		orphan := func(ctx context.Context, name string, g *group.Key) channel.Key {
			GinkgoHelper()
			idx := channel.Channel{
				Name:        name + "_time",
				DataType:    telem.TimestampT,
				IsIndex:     true,
				Virtual:     true,
				Leaseholder: node.KeyFree,
				Group:       g,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			return idx.Key()
		}
		move := func(ctx context.Context, g *group.Key, key channel.Key) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetGroup(ctx, g, key)
			})
		}

		It(
			"Should move a calculated channel back to the top level after it was "+
				"made in a folder while a free index of its name was at the top level",
			func(ctx SpecContext) {
				name := UniqueChannelName()
				orphan(ctx, name, nil)
				calc := calculate(ctx, name, &folder.Key)
				Expect(move(ctx, nil, calc.Key())).To(Succeed())
			},
		)

		It("Should move a calculated channel into a folder that holds a free index of "+
			"its name", func(ctx SpecContext) {
			name := UniqueChannelName()
			calc := calculate(ctx, name, nil)
			orphan(ctx, name, &folder.Key)
			Expect(move(ctx, &folder.Key, calc.Key())).To(Succeed())
		})

		It("Should move a renamed calculated channel into a folder that holds a free "+
			"index of the name of its index", func(ctx SpecContext) {
			name := UniqueChannelName()
			calc := calculate(ctx, name, nil)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Rename(ctx, calc.Key(), UniqueChannelName(), false)
			})).To(Succeed())
			orphan(ctx, name, &folder.Key)
			Expect(move(ctx, &folder.Key, calc.Key())).To(Succeed())
		})
	},
)
