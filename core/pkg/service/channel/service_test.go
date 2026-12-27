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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	Describe("NewRetrieve", func() {
		It(
			"Should retrieve a channel created through the service",
			func(ctx SpecContext) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				var retrieved channel.Channel
				Expect(svc.NewRetrieve().Where(
					channel.MatchKeys(ch.Key()),
				).Entry(&retrieved).Exec(ctx, db)).To(Succeed())
				Expect(retrieved.Name).To(Equal(ch.Name))
			},
		)
	})

	Describe("Observe", func() {
		It("Should return a non-nil observable", func() {
			obs := svc.Observe()
			Expect(obs).ToNot(BeNil())
		})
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
