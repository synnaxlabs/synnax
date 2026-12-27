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
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Project", func() {
	var (
		env            *racktestutil.Services
		holders        *master.Service
		svc            *slave.Service
		tx             gorp.Tx
		stand3, stand4 project.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{
			DB: env.DB,
		}))
		cfg := hardware.Config{DB: env.DB, Status: env.Status}
		holders = MustOpen(master.OpenService(ctx, cfg))
		svc = MustOpen(slave.OpenService(ctx, cfg))
		tx = DeferClose(env.DB.OpenTx())
		createProject := func(name string) project.Key {
			GinkgoHelper()
			p := project.Project{Name: name}
			Expect(projects.NewWriter(tx).Create(ctx, &p)).To(Succeed())
			return p.Key
		}
		stand3, stand4 = createProject("stand_3"), createProject("stand_4")
	})

	createMaster := func(ctx context.Context, p *project.Key) master.Key {
		GinkgoHelper()
		h := master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "EtherCAT " + uuid.New().String(),
			Interface: "e" + uuid.New().String()[:8],
			Project:   p,
		}
		Expect(holders.NewWriter(tx).Create(ctx, &h)).To(Succeed())
		return h.Key
	}
	newSlave := func(in master.Key, p *project.Key) slave.Slave {
		return slave.Slave{
			Rack:        env.Rack.EmbeddedKey,
			Name:        "EL3102 " + uuid.New().String(),
			Serial:      1001,
			VendorID:    2,
			ProductCode: 0x0C1E3052,
			Master:      in,
			Project:     p,
		}
	}
	create := func(ctx context.Context, in master.Key, p *project.Key) slave.Slave {
		GinkgoHelper()
		d := newSlave(in, p)
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
		return d
	}
	apply := func(ctx context.Context, key slave.Key, acts ...slave.Action) error {
		return svc.NewWriter(tx).Apply(ctx, key, acts...)
	}
	projectOf := func(ctx context.Context, key slave.Key) *project.Key {
		GinkgoHelper()
		var d slave.Slave
		Expect(svc.NewRetrieve().
			Where(slave.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, tx)).To(Succeed())
		return d.Project
	}
	set := func(field string, value any) slave.Action {
		return slave.NewSetAction(
			slave.SetPayload{Path: []string{field}, Value: value},
		)
	}
	removeProject := slave.NewRemoveAction(slave.RemovePayload{Key: "project"})
	refuse := func(h master.Key) OmegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"project: must be the project of ethercat_master %s", h,
			)),
		)
	}

	It("Should create a slave in the project of its master", func(ctx SpecContext) {
		in := createMaster(ctx, &stand3)
		d := create(ctx, in, nil)
		Expect(d.Project).To(Equal(&stand3))
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand3))
	})

	It("Should refuse a new slave in another project than its master", func(
		ctx SpecContext,
	) {
		in := createMaster(ctx, &stand3)
		d := newSlave(in, &stand4)
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(refuse(in))
	})

	It("Should give a slave the project of the master that it moves to", func(
		ctx SpecContext,
	) {
		from, to := createMaster(ctx, &stand3), createMaster(ctx, &stand4)
		d := create(ctx, from, nil)
		Expect(apply(ctx, d.Key, set("master", to))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4))
	})

	It("Should keep a slave in the project of its master", func(ctx SpecContext) {
		in := createMaster(ctx, &stand3)
		d := create(ctx, in, nil)
		Expect(apply(ctx, d.Key, set("project", stand4))).To(refuse(in))
		Expect(apply(ctx, d.Key, removeProject)).To(refuse(in))
	})

	It("Should let a slave of a Core-wide master have its own project", func(
		ctx SpecContext,
	) {
		in := createMaster(ctx, nil)
		d := create(ctx, in, &stand3)
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand3))
		Expect(apply(ctx, d.Key, set("project", stand4))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4))
		Expect(apply(ctx, d.Key, removeProject)).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(BeNil())
	})

	It("Should let one write set the master and the project of the master", func(
		ctx SpecContext,
	) {
		from, to := createMaster(ctx, &stand3), createMaster(ctx, &stand4)
		d := create(ctx, from, nil)
		Expect(apply(ctx, d.Key, set("master", to), set("project", stand4))).
			To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4))
	})

	It("Should refuse one write that sets the master and another project", func(
		ctx SpecContext,
	) {
		from, to := createMaster(ctx, nil), createMaster(ctx, &stand4)
		d := create(ctx, from, nil)
		Expect(apply(ctx, d.Key, set("master", to), set("project", stand3))).
			To(refuse(to))
		Expect(projectOf(ctx, d.Key)).To(BeNil())
	})

	It("Should keep the project of a slave that moves to a Core-wide master", func(
		ctx SpecContext,
	) {
		from, to := createMaster(ctx, &stand3), createMaster(ctx, nil)
		d := create(ctx, from, nil)
		Expect(apply(ctx, d.Key, set("master", to))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand3))
	})

	It("Should let one write move a slave to a Core-wide master and a project", func(
		ctx SpecContext,
	) {
		from, to := createMaster(ctx, &stand3), createMaster(ctx, nil)
		d := create(ctx, from, nil)
		Expect(apply(ctx, d.Key, set("master", to), set("project", stand4))).
			To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4))
	})

	Describe("FollowMaster", func() {
		It("Should move only the slaves of the master", func(ctx SpecContext) {
			in, other := createMaster(ctx, nil), createMaster(ctx, nil)
			loose := create(ctx, in, nil)
			placed := create(ctx, in, &stand4)
			elsewhere := create(ctx, other, nil)
			Expect(svc.FollowMaster(ctx, tx, in, stand3)).To(Succeed())
			Expect(projectOf(ctx, loose.Key)).To(Equal(&stand3))
			Expect(projectOf(ctx, placed.Key)).To(Equal(&stand3))
			Expect(projectOf(ctx, elsewhere.Key)).To(BeNil())
		})

		It("Should refuse a project that is not the project of the master", func(
			ctx SpecContext,
		) {
			in := createMaster(ctx, &stand3)
			create(ctx, in, nil)
			Expect(svc.FollowMaster(ctx, tx, in, stand4)).To(refuse(in))
		})
	})
})
