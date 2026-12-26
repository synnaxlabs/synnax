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
	"encoding/json/jsontext"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env      *svctestutil.Signals
		projects *project.Service
		masters  *master.Service
		svc      *slave.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{
			DB: env.Node.DB,
		}))
		masters = MustOpen(master.OpenService(ctx, hardware.Config{
			DB:     env.Node.DB,
			Status: env.Status,
		}))
		svc = MustOpen(slave.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		masters.OnProjectSet(svc.FollowMaster)
		env.Run()
	})

	create := func(ctx context.Context) slave.Slave {
		GinkgoHelper()
		m := master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Bus " + uuid.New().String(),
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

	It("Should publish the project that a slave takes from its master", func(
		ctx SpecContext,
	) {
		acts := env.OpenStreamer(ctx, "sy_ethercat_slave_action_set")
		s := create(ctx)
		Expect(svctestutil.ReceiveSetKey(acts)).To(Equal(s.Key))
		p := project.Project{Name: uuid.New().String()}
		m := master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Bus " + uuid.New().String(),
			Interface: "e" + uuid.New().String()[:8],
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := projects.NewWriter(tx).Create(ctx, &p); err != nil {
				return err
			}
			m.Project = &p.Key
			return masters.NewWriter(tx).Create(ctx, &m)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return masters.NewWriter(tx).Delete(ctx, m.Key)
			})).To(Succeed())
		})
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk-1").Apply(
				ctx,
				s.Key,
				slave.NewSetAction(
					slave.SetPayload{Path: []string{"master"}, Value: m.Key},
				),
			)
		})).To(Succeed())
		// The frame holds the batch of the edit and then the batch of the Core, and
		// ReceiveJSON returns the last one.
		added := svctestutil.ReceiveJSON[struct {
			Key         slave.Key        `json:"key"`
			DispatchKey string           `json:"dispatch_key"`
			Actions     []jsontext.Value `json:"actions"`
		}](acts)
		Expect(added.Key).To(Equal(s.Key))
		Expect(added.DispatchKey).To(BeEmpty())
		Expect(added.Actions).To(HaveLen(1))
		Expect(string(added.Actions[0])).To(SatisfyAll(
			ContainSubstring(`"project"`),
			ContainSubstring(p.Key.String()),
		))
	})

	It("Should publish the project of a slave that moves with its master", func(
		ctx SpecContext,
	) {
		acts := env.OpenStreamer(ctx, "sy_ethercat_slave_action_set")
		s := create(ctx)
		Expect(svctestutil.ReceiveSetKey(acts)).To(Equal(s.Key))
		p := project.Project{Name: uuid.New().String()}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return projects.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return masters.NewWriter(tx).Apply(ctx, s.Master, master.NewSetAction(
				master.SetPayload{Path: []string{"project"}, Value: p.Key},
			))
		})).To(Succeed())
		moved := svctestutil.ReceiveJSON[struct {
			Key     slave.Key        `json:"key"`
			Actions []jsontext.Value `json:"actions"`
		}](acts)
		Expect(moved.Key).To(Equal(s.Key))
		Expect(moved.Actions).To(HaveLen(1))
		Expect(string(moved.Actions[0])).To(SatisfyAll(
			ContainSubstring(`"project"`),
			ContainSubstring(p.Key.String()),
		))
	})

	It("Should publish a create when a channel that a slave holds is deleted", func(
		ctx SpecContext,
	) {
		acts := env.OpenStreamer(ctx, "sy_ethercat_slave_action_set")
		s := create(ctx)
		// ExpectCreateOnChannelDelete opens its own stream, which would take a late
		// create of s for the one that it expects.
		Expect(svctestutil.ReceiveSetKey(acts)).To(Equal(s.Key))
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
