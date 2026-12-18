// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *master.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(master.OpenService(ctx, master.ServiceConfig{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	It("Should publish master sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_ethercat_master_set")
		deletes := env.OpenStreamer(ctx, "sy_ethercat_master_delete")
		d := master.Master{
			Key:       uuid.New(),
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Bus",
			Interface: "e" + uuid.New().String()[:8],
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[master.Key, *master.Master]().Entry(&d).Exec(ctx, tx)
		})).To(Succeed())
		Expect(svctestutil.ReceiveSetKey(sets)).To(Equal(d.Key))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewDelete[master.Key, *master.Master]().
				Where(gorp.MatchKeys[master.Key, *master.Master](d.Key)).
				Exec(ctx, tx)
		})).To(Succeed())
		Expect(svctestutil.ReceiveDeletedKeys(deletes)).
			To(ContainElement(d.Key))
	})

	It("Should name masters by their key and resource type", func() {
		key := uuid.New()
		Expect(master.ResourceID(key)).To(Equal(resource.ID{
			Type: resource.TypeEtherCATMaster,
			Key:  key.String(),
		}))
	})

	newMaster := func() master.Master {
		return master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Bus",
			Interface: "e" + uuid.New().String()[:8],
		}
	}

	It("Should publish create and dispatched actions with their dispatch key", func(
		ctx SpecContext,
	) {
		m := newMaster()
		acts := env.OpenStreamer(ctx, "sy_ethercat_master_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &m)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, m.Key)
			})).To(Succeed())
		})
		svctestutil.ExpectDispatchedActions(acts, m.Key, func(name string) error {
			return env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).WithDispatchKey("dk-1").Apply(
					ctx,
					m.Key,
					master.NewSetAction(master.SetPayload{
						Path:  []string{"name"},
						Value: name,
					}),
				)
			})
		})
	})
})
