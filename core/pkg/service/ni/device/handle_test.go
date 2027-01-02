// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[device.Key, *device.Device] {
	env := racktestutil.OpenServices(ctx)
	svc := MustOpen(device.OpenService(ctx, hardware.Config{
		DB:     env.DB,
		Status: env.Status,
	}))
	tx := DeferClose(env.DB.OpenTx())
	return svctestutil.Handles[device.Key, *device.Device]{
		Tx: tx,
		New: func(name string, h handle.Handle) *device.Device {
			return &device.Device{
				Key:  uuid.New(),
				Rack: env.Rack.EmbeddedKey,
				Name: name, Handle: h,
				Serial:       new(uuid.New().String()),
				ResourceName: uuid.New().String(),
				Model:        "PXI-6255",
			}
		},
		Handle: func(e *device.Device) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *device.Device, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		CreateLater: func(ctx context.Context, e *device.Device) error {
			return svc.NewWriter(tx).WithHandlesLater().Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key device.Key,
			field string,
			value any,
		) error {
			return svc.NewWriter(tx).Apply(ctx, key, device.NewSetAction(
				device.SetPayload{Path: []string{field}, Value: value},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*device.Device, error) {
			match, err := device.MatchWhere(device.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []device.Device
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
		Rack:        env.Rack.EmbeddedKey,
	}
})

var _ = Describe("The handle of a scanned device", func() {
	const model = "NI 9205"
	var (
		env     *racktestutil.Services
		holders *chassis.Service
		svc     *device.Service
		tx      gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		cfg := hardware.Config{DB: env.DB, Status: env.Status}
		holders = MustOpen(chassis.OpenService(ctx, cfg))
		svc = MustOpen(device.OpenService(ctx, cfg))
		tx = DeferClose(env.DB.OpenTx())
	})

	// scan creates the device that a scan finds in the chassis in on the rack.
	scan := func(
		ctx context.Context,
		on rack.Key,
		in *chassis.Key,
		alias string,
	) device.Device {
		GinkgoHelper()
		d := device.Device{
			Rack:         on,
			Name:         "NI " + model,
			Serial:       new(uuid.New().String()),
			ResourceName: uuid.New().String(),
			Model:        model,
			Alias:        alias,
			Chassis:      in,
		}
		Expect(svc.NewWriter(tx).WithRenameIfTaken(true).Create(ctx, &d)).To(Succeed())
		return d
	}
	set := func(ctx context.Context, d device.Device, field, value string) device.Device {
		GinkgoHelper()
		Expect(svc.NewWriter(tx).Apply(ctx, d.Key, device.NewSetAction(
			device.SetPayload{Path: []string{field}, Value: value},
		))).To(Succeed())
		var stored device.Device
		Expect(svc.NewRetrieve().Where(device.MatchKeys(d.Key)).Entry(&stored).
			Exec(ctx, tx)).To(Succeed())
		return stored
	}
	// otherRack creates a second rack with the name "Stand B".
	otherRack := func(ctx context.Context) rack.Key {
		GinkgoHelper()
		r := rack.Rack{Name: "Stand B"}
		Expect(env.Rack.NewWriter(tx).Create(ctx, &r)).To(Succeed())
		return r.Key
	}

	It("Should follow the first name that a person gives", func(ctx SpecContext) {
		d := scan(ctx, env.Rack.EmbeddedKey, nil, "cDAQ1Mod3")
		Expect(d.Handle).To(Equal("cdaq1mod3"))
		d = set(ctx, d, "name", "Thrust load cells")
		Expect(d.Handle).To(Equal("thrust_load_cells"))
		Expect(d.Alias).To(Equal("cDAQ1Mod3"))
	})

	It("Should follow when a create numbered the scanned name", func(ctx SpecContext) {
		scan(ctx, env.Rack.EmbeddedKey, nil, "cDAQ1Mod2")
		d := scan(ctx, env.Rack.EmbeddedKey, nil, "cDAQ1Mod3")
		Expect(d.Name).To(Equal("NI " + model + " (1)"))
		Expect(d.Handle).To(Equal("cdaq1mod3"))
		Expect(set(ctx, d, "name", "Thrust load cells").Handle).
			To(Equal("thrust_load_cells"))
	})

	It("Should follow each later name", func(ctx SpecContext) {
		d := scan(ctx, env.Rack.EmbeddedKey, nil, "cDAQ1Mod3")
		set(ctx, d, "name", "Thrust load cells")
		Expect(set(ctx, d, "name", "Chamber inputs").Handle).To(Equal("chamber_inputs"))
	})

	It("Should stay when a person set it", func(ctx SpecContext) {
		d := scan(ctx, env.Rack.EmbeddedKey, nil, "cDAQ1Mod3")
		set(ctx, d, "handle", "load_cells")
		Expect(set(ctx, d, "name", "Thrust load cells").Handle).To(Equal("load_cells"))
	})

	It("Should stay when only the alias changes", func(ctx SpecContext) {
		d := scan(ctx, env.Rack.EmbeddedKey, nil, "cDAQ1Mod3")
		Expect(set(ctx, d, "alias", "cDAQ2Mod3").Handle).To(Equal("cdaq1mod3"))
	})

	It("Should follow when it has the name of the rack", func(ctx SpecContext) {
		scan(ctx, env.Rack.EmbeddedKey, nil, "cDAQ1Mod3")
		d := scan(ctx, otherRack(ctx), nil, "cDAQ1Mod3")
		Expect(d.Handle).To(Equal("cdaq1mod3_stand_b"))
		Expect(set(ctx, d, "name", "Thrust load cells").Handle).
			To(Equal("thrust_load_cells"))
	})

	It("Should follow with the name of the rack that its chassis has", func(
		ctx SpecContext,
	) {
		stand := otherRack(ctx)
		hold := func(on rack.Key) chassis.Chassis {
			GinkgoHelper()
			c := chassis.Chassis{
				Rack:         on,
				Name:         "NI cDAQ-9178",
				Serial:       uuid.New().String(),
				ResourceName: uuid.New().String(),
				Model:        "cDAQ-9178",
				Alias:        "cDAQ1",
			}
			Expect(holders.NewWriter(tx).WithRenameIfTaken(true).Create(ctx, &c)).
				To(Succeed())
			return c
		}
		hold(env.Rack.EmbeddedKey)
		in := hold(stand)
		Expect(in.Handle).To(Equal("cdaq1_stand_b"))
		d := scan(ctx, stand, &in.Key, "cDAQ1Mod3")
		Expect(d.Handle).To(Equal("cdaq1mod3_stand_b"))
		Expect(set(ctx, d, "name", "Thrust load cells").Handle).
			To(Equal("thrust_load_cells_stand_b"))
	})
})
