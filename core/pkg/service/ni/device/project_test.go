// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Project", func() {
	var (
		env            *racktestutil.Services
		holders        *chassis.Service
		svc            *device.Service
		tx             gorp.Tx
		stand3, stand4 project.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{
			DB: env.DB,
		}))
		cfg := hardware.Config{DB: env.DB, Status: env.Status}
		holders = MustOpen(chassis.OpenService(ctx, cfg))
		svc = MustOpen(device.OpenService(ctx, cfg))
		tx = DeferClose(env.DB.OpenTx())
		createProject := func(name string) project.Key {
			GinkgoHelper()
			p := project.Project{Name: name}
			Expect(projects.NewWriter(tx).Create(ctx, &p)).To(Succeed())
			return p.Key
		}
		stand3, stand4 = createProject("stand_3"), createProject("stand_4")
	})

	createChassis := func(ctx context.Context, p *project.Key) chassis.Key {
		GinkgoHelper()
		h := chassis.Chassis{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXIe-1071 " + uuid.New().String(),
			Serial:       uuid.New().String(),
			ResourceName: uuid.New().String(),
			Model:        "PXIe-1071",
			Project:      p,
		}
		Expect(holders.NewWriter(tx).Create(ctx, &h)).To(Succeed())
		return h.Key
	}
	newDevice := func(in *chassis.Key, p *project.Key) device.Device {
		return device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXI-6255 " + uuid.New().String(),
			Serial:       new(uuid.New().String()),
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
			Chassis:      in,
			Project:      p,
		}
	}
	create := func(ctx context.Context, in *chassis.Key, p *project.Key) device.Device {
		GinkgoHelper()
		d := newDevice(in, p)
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
		return d
	}
	apply := func(ctx context.Context, key device.Key, acts ...device.Action) error {
		return svc.NewWriter(tx).Apply(ctx, key, acts...)
	}
	projectOf := func(ctx context.Context, key device.Key) *project.Key {
		GinkgoHelper()
		var d device.Device
		Expect(svc.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, tx)).To(Succeed())
		return d.Project
	}
	set := func(field string, value any) device.Action {
		return device.NewSetAction(
			device.SetPayload{Path: []string{field}, Value: value},
		)
	}
	removeProject := device.NewRemoveAction(device.RemovePayload{Key: "project"})
	refuse := func(h chassis.Key) OmegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"project: must be the project of ni_chassis %s", h,
			)),
		)
	}

	It("Should create a device in the project of its chassis", func(ctx SpecContext) {
		in := createChassis(ctx, &stand3)
		d := create(ctx, &in, nil)
		Expect(d.Project).To(Equal(&stand3))
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand3))
	})

	It("Should refuse a new device in another project than its chassis", func(
		ctx SpecContext,
	) {
		in := createChassis(ctx, &stand3)
		d := newDevice(&in, &stand4)
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(refuse(in))
	})

	It("Should give a device the project of the chassis that it moves to", func(
		ctx SpecContext,
	) {
		from, to := createChassis(ctx, &stand3), createChassis(ctx, &stand4)
		d := create(ctx, &from, nil)
		Expect(apply(ctx, d.Key, set("chassis", to))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4))
	})

	It("Should keep a device in the project of its chassis", func(ctx SpecContext) {
		in := createChassis(ctx, &stand3)
		d := create(ctx, &in, nil)
		Expect(apply(ctx, d.Key, set("project", stand4))).To(refuse(in))
		Expect(apply(ctx, d.Key, removeProject)).To(refuse(in))
	})

	It("Should let a device of a Core-wide chassis have its own project", func(
		ctx SpecContext,
	) {
		in := createChassis(ctx, nil)
		d := create(ctx, &in, &stand3)
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand3))
		Expect(apply(ctx, d.Key, set("project", stand4))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4))
		Expect(apply(ctx, d.Key, removeProject)).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(BeNil())
	})

	It("Should let one write set the chassis and the project of the chassis", func(
		ctx SpecContext,
	) {
		from, to := createChassis(ctx, &stand3), createChassis(ctx, &stand4)
		d := create(ctx, &from, nil)
		Expect(apply(ctx, d.Key, set("chassis", to), set("project", stand4))).
			To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4))
	})

	It("Should refuse one write that sets the chassis and another project", func(
		ctx SpecContext,
	) {
		from, to := createChassis(ctx, nil), createChassis(ctx, &stand4)
		d := create(ctx, &from, nil)
		Expect(apply(ctx, d.Key, set("chassis", to), set("project", stand3))).
			To(refuse(to))
		Expect(projectOf(ctx, d.Key)).To(BeNil())
	})

	It("Should keep the project of a device that moves to a Core-wide chassis", func(
		ctx SpecContext,
	) {
		from, to := createChassis(ctx, &stand3), createChassis(ctx, nil)
		d := create(ctx, &from, nil)
		Expect(apply(ctx, d.Key, set("chassis", to))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand3))
	})

	It("Should let one write move a device to a Core-wide chassis and a project", func(
		ctx SpecContext,
	) {
		from, to := createChassis(ctx, &stand3), createChassis(ctx, nil)
		d := create(ctx, &from, nil)
		Expect(apply(ctx, d.Key, set("chassis", to), set("project", stand4))).
			To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4))
	})

	It("Should keep the project of a device that leaves its chassis", func(
		ctx SpecContext,
	) {
		in := createChassis(ctx, &stand3)
		d := create(ctx, &in, nil)
		Expect(apply(ctx, d.Key, device.NewRemoveAction(
			device.RemovePayload{Key: "chassis"},
		))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand3))
	})

	It("Should let a device with no chassis have its own project", func(
		ctx SpecContext,
	) {
		d := create(ctx, nil, &stand3)
		Expect(apply(ctx, d.Key, set("project", stand4))).To(Succeed())
		Expect(projectOf(ctx, d.Key)).To(Equal(&stand4))
	})

	Describe("FollowChassis", func() {
		It("Should move only the devices of the chassis", func(ctx SpecContext) {
			in, other := createChassis(ctx, nil), createChassis(ctx, nil)
			loose := create(ctx, &in, nil)
			placed := create(ctx, &in, &stand4)
			elsewhere := create(ctx, &other, nil)
			Expect(svc.FollowChassis(ctx, tx, in, stand3)).To(Succeed())
			Expect(projectOf(ctx, loose.Key)).To(Equal(&stand3))
			Expect(projectOf(ctx, placed.Key)).To(Equal(&stand3))
			Expect(projectOf(ctx, elsewhere.Key)).To(BeNil())
		})

		It("Should refuse a project that is not the project of the chassis", func(
			ctx SpecContext,
		) {
			in := createChassis(ctx, &stand3)
			create(ctx, &in, nil)
			Expect(svc.FollowChassis(ctx, tx, in, stand4)).To(refuse(in))
		})
	})
})
