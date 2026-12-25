// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env     *svctestutil.Signals
		masters *master.Service
		svc     *slave.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		masters = MustOpen(master.OpenService(ctx, hardware.Config{
			DB:     env.Node.DB,
			Status: env.Status,
		}))
		svc = MustOpen(slave.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	create := func(ctx context.Context) slave.Slave {
		GinkgoHelper()
		m := master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Bus",
			Interface: "e" + uuid.New().String()[:8],
		}
		s := slave.Slave{
			Rack:        env.Rack.EmbeddedKey,
			Name:        "EL3102",
			Serial:      1001,
			VendorID:    2,
			ProductCode: 0x0C1E3052,
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := masters.NewWriter(tx).Create(ctx, &m); err != nil {
				return err
			}
			s.Master = m.Key
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return masters.NewWriter(tx).Delete(ctx, m.Key)
			})).To(Succeed())
		})
		return s
	}

	It("Should publish create and dispatched actions with their dispatch key", func(
		ctx SpecContext,
	) {
		acts := env.OpenStreamer(ctx, "sy_ethercat_slave_action_set")
		s := create(ctx)
		svctestutil.ExpectDispatchedActions(acts, s.Key, func(name string) error {
			return env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).WithDispatchKey("dk-1").Apply(
					ctx,
					s.Key,
					slave.NewSetAction(slave.SetPayload{
						Path:  []string{"name"},
						Value: name,
					}),
				)
			})
		})
	})

	It("Should publish a create when a channel that a slave holds is deleted", func(
		ctx SpecContext,
	) {
		s := create(ctx)
		svctestutil.ExpectCreateOnChannelDelete(
			ctx,
			env,
			"sy_ethercat_slave_action_set",
			func(ch channel.Key) *slave.Slave {
				s.ReadBindings = []slave.ReadBinding{{Index: 0x6000, Channel: ch}}
				return &s
			},
		)
	})
})
