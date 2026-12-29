// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = openEnv(ctx) })

	Describe("OpenService", func() {
		DescribeTable("Should refuse a config with a field that is not valid",
			func(ctx SpecContext, message string, change func(*remote.ServiceConfig)) {
				cfg := remote.ServiceConfig{
					DB:          e.db,
					Git:         e.git,
					Status:      e.status,
					Secret:      e.secrets,
					Certificate: e.certs,
					Rack:        testutil.CoreRack,
				}
				change(&cfg)
				Expect(remote.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(message)))
			},
			Entry("no database", "db: must be non-nil", func(c *remote.ServiceConfig) {
				c.DB = nil
			}),
			Entry("no Git", "git: must be non-nil", func(c *remote.ServiceConfig) {
				c.Git = nil
			}),
			Entry(
				"no status",
				"status: must be non-nil",
				func(c *remote.ServiceConfig) { c.Status = nil },
			),
			Entry(
				"no secret",
				"secret: must be non-nil",
				func(c *remote.ServiceConfig) { c.Secret = nil },
			),
			Entry(
				"no certificate",
				"certificate: must be non-nil",
				func(c *remote.ServiceConfig) { c.Certificate = nil },
			),
			Entry("no rack", "rack: must be non-zero", func(c *remote.ServiceConfig) {
				c.Rack = 0
			}),
			Entry("an interval below zero", "interval: must be positive",
				func(c *remote.ServiceConfig) { c.Interval = -1 },
			),
		)
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[remote.Key]{
				Keys: []remote.Key{uuid.New()},
				Hash: []byte{1},
			}
			tx := DeferClose(e.db.OpenTx())
			Expect(e.svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(e.svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Observe", func() {
		It("Should tell of a create, a change, and a delete", func(ctx SpecContext) {
			var changed []gorp.ChangeKind
			DeferCleanup(e.svc.Observe().OnChange(func(
				_ context.Context,
				r gorp.TxReader[remote.Key, *remote.Remote],
			) {
				for c := range r {
					changed = append(changed, c.Kind)
				}
			}))
			r := e.create(ctx, newRemote(address, remote.TokenAuth{
				TLS:      systemRoots,
				Username: "rig",
				Token:    e.secret(ctx, "token"),
			}))
			Expect(e.apply(ctx, r.Key, set("branch", "stand-3"))).To(Succeed())
			Expect(e.write(ctx, func(w remote.Writer) error {
				return w.Delete(ctx, r.Key)
			})).To(Succeed())
			Expect(changed).To(Equal([]gorp.ChangeKind{
				gorp.ChangeCreate, gorp.ChangeUpdate, gorp.ChangeDelete,
			}))
		})
	})

	Describe("Resources", func() {
		It("Should name the remote by its address", func(ctx SpecContext) {
			r := e.create(ctx, newRemote(address, remote.TokenAuth{
				TLS:      systemRoots,
				Username: "rig",
				Token:    e.secret(ctx, "token"),
			}))
			id := r.ResourceID()
			Expect(id).To(Equal(resource.ID{
				Type: resource.TypeGitRemote,
				Key:  r.Key.String(),
			}))
			Expect(e.svc.Resources().Retrieve(ctx, e.db, []resource.ID{id})).
				To(Equal([]resource.Resource{{ID: id, Name: r.URL}}))
			Expect(MustSucceed(e.svc.Resources().Search(
				ctx,
				e.db,
				search.Query[resource.ID]{Term: "fridge"},
			)).Keys).To(ConsistOf(id))
		})

		It("Should refuse a key that is no UUID", func(ctx SpecContext) {
			Expect(e.svc.Resources().Retrieve(ctx, e.db, []resource.ID{{
				Type: resource.TypeGitRemote,
				Key:  "rig",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})
})
