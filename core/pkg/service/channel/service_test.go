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
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	DescribeTable("Should fail to open without", func(
		ctx SpecContext,
		remove func(*channel.ServiceConfig),
		message string,
	) {
		node := testutil.NewNode(ctx)
		cfg, _ := serviceConfig(ctx, node, node.DB)
		remove(&cfg)
		Expect(channel.OpenService(ctx, cfg)).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(message)),
		))
	},
		Entry("a time-series database", func(c *channel.ServiceConfig) {
			c.TS = nil
		}, "ts: must be non-nil"),
		Entry("a folder service", func(c *channel.ServiceConfig) {
			c.Group = nil
		}, "group: must be non-nil"),
		Entry("a framer", func(c *channel.ServiceConfig) {
			c.Framer = nil
		}, "framer: must be non-nil"),
	)

	Describe("Observe", func() {
		It("Should notify when a channel is created", func(ctx SpecContext) {
			var called atomic.Bool
			disconnect := svc.Observe().OnChange(
				func(context.Context, gorp.TxReader[channel.Key, *channel.Channel]) {
					called.Store(true)
				},
			)
			defer disconnect()
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float64T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Eventually(called.Load).Should(BeTrue())
		})
	})

	Describe("Changes", func() {
		It("Should return the channel that a commit creates", func(ctx SpecContext) {
			var names []string
			DeferCleanup(
				db.Observe().OnChange(func(ctx context.Context, c gorp.Commit) {
					for ch := range svc.Changes(c) {
						names = append(names, ch.Value.Name)
					}
				}),
			)
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float64T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Expect(names).To(Equal([]string{ch.Name}))
		})
	})
})

var _ = Describe("Idempotency", func() {
	It("Should record the keys of a create in the index", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		rec := gorp.IdempotencyRecord[channel.Key]{
			Keys: []channel.Key{9},
			Hash: []byte{1},
		}
		Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
		Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
	})
})
