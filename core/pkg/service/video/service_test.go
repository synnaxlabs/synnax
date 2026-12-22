// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package video_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ServiceConfig", func() {
	Describe("Validate", func() {
		It("Should succeed when all required fields are set", func() {
			cfg := video.ServiceConfig{
				DB:   db,
				ImEx: imex.NewService(),
			}
			Expect(cfg.Validate()).To(Succeed())
		})

		It("Should fail when DB is nil", func() {
			cfg := video.ServiceConfig{
				ImEx: imex.NewService(),
			}
			Expect(cfg.Validate()).To(MatchError(ContainSubstring("db")))
		})

		It("Should fail when ImEx is nil", func() {
			cfg := video.ServiceConfig{
				DB: db,
			}
			Expect(cfg.Validate()).To(MatchError(ContainSubstring("imex")))
		})
	})

	Describe("Override", func() {
		It("Should prefer the other config's fields when set", func() {
			initial := video.ServiceConfig{}
			other := video.ServiceConfig{
				DB:   db,
				ImEx: imex.NewService(),
			}
			merged := initial.Override(other)
			Expect(merged.DB).To(BeIdenticalTo(other.DB))
			Expect(merged.ImEx).To(BeIdenticalTo(other.ImEx))
		})

		It("Should preserve the receiver's fields when other's are nil", func() {
			initial := video.ServiceConfig{
				DB:   db,
				ImEx: imex.NewService(),
			}
			merged := initial.Override(video.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(initial.DB))
			Expect(merged.ImEx).To(BeIdenticalTo(initial.ImEx))
		})
	})
})

var _ = Describe("OpenService", func() {
	It(
		"Should fail when ServiceConfig is missing required fields",
		func(ctx SpecContext) {
			Expect(video.OpenService(ctx, video.ServiceConfig{DB: db})).Error().To(
				MatchError(ContainSubstring("imex")),
			)
		},
	)

	It(
		"Should register itself with the configured ImEx registry on open",
		func(ctx SpecContext) {
			v := video.Video{Project: &proj.Key, Name: "auto-registered"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &v)
			})).To(Succeed())
			env := MustSucceed(imexSvc.Export(ctx, db, v.ResourceID()))
			Expect(env.Type).To(Equal("video"))
		},
	)

	It("Should wire up signals when a provider is configured", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: node.DB,
		}))
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: node.DB,
		}))
		groups := channeltestutil.OpenGroups(ctx, node.DB)
		channelSvc := channeltestutil.OpenService(ctx, node, statusSvc, groups)
		sigs := MustSucceed(signals.New(signals.Config{
			DB:      node.DB,
			Channel: channelSvc,
			Framer:  node.Framer,
		}))
		MustOpen(video.OpenService(ctx, video.ServiceConfig{
			DB:      node.DB,
			ImEx:    imex.NewService(),
			Signals: sigs,
		}))
		for _, name := range []string{"sy_video_set", "sy_video_delete"} {
			var ch channel.Channel
			Expect(channelSvc.NewRetrieve().Where(channel.MatchNames(name)).
				Entry(&ch).Exec(ctx, node.DB)).To(Succeed())
			Expect(ch.Virtual).To(BeTrue())
			Expect(channelSvc.IsBuiltin(ch.Key())).To(BeTrue())
		}
	})
})

var _ = Describe("Idempotency", func() {
	It("Should record the keys of a create in the index", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		rec := gorp.IdempotencyRecord[video.Key]{
			Keys: []video.Key{uuid.New()},
			Hash: []byte{1},
		}
		Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
		Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
	})
})
