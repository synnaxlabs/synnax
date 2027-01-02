// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package chassis_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	ctx SpecContext,
) svctestutil.Handles[chassis.Key, *chassis.Chassis] {
	env := racktestutil.OpenServices(ctx)
	svc := MustOpen(chassis.OpenService(ctx, hardware.Config{
		DB:     env.DB,
		Status: env.Status,
	}))
	tx := DeferClose(env.DB.OpenTx())
	return svctestutil.Handles[chassis.Key, *chassis.Chassis]{
		Tx: tx,
		New: func(name string, h handle.Handle) *chassis.Chassis {
			return &chassis.Chassis{
				Key:  uuid.New(),
				Rack: env.Rack.EmbeddedKey,
				Name: name, Handle: h,
				Serial:       uuid.New().String(),
				ResourceName: uuid.New().String(),
				Model:        "PXIe-1071",
			}
		},
		Handle: func(e *chassis.Chassis) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *chassis.Chassis, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		CreateLater: func(ctx context.Context, e *chassis.Chassis) error {
			return svc.NewWriter(tx).WithHandlesLater().Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key chassis.Key,
			field string,
			value any,
		) error {
			return svc.NewWriter(tx).Apply(ctx, key, chassis.NewSetAction(
				chassis.SetPayload{Path: []string{field}, Value: value},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*chassis.Chassis, error) {
			match, err := chassis.MatchWhere(chassis.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []chassis.Chassis
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
		Rack:        env.Rack.EmbeddedKey,
	}
})

var _ = DescribeTable("HandleText", func(name, alias, expected string) {
	Expect(chassis.HandleText(name, "cDAQ-9178", alias)).To(Equal(expected))
},
	Entry("Should be the alias for a scanned name", "NI cDAQ-9178", "cDAQ1", "cDAQ1"),
	Entry(
		"Should be the alias for a numbered scanned name",
		"NI cDAQ-9178 (1)", "cDAQ1", "cDAQ1",
	),
	Entry("Should be the name that a person gave", "Thrust DAQ", "cDAQ1", "Thrust DAQ"),
	Entry(
		"Should be the scanned name when there is no alias",
		"NI cDAQ-9178", "", "NI cDAQ-9178",
	),
)

var _ = Describe("HandleSource", func() {
	It("Should add the name of the rack to the alias", func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		c := &chassis.Chassis{
			Rack: env.Rack.EmbeddedKey, Name: "NI cDAQ-9178", Model: "cDAQ-9178",
			Alias: "cDAQ1",
		}
		racks := gorp.WrapReader[rack.Key, *rack.Rack](env.DB)
		r := MustSucceed(racks.Get(ctx, c.Rack))
		Expect(chassis.HandleSource(ctx, env.DB, c)).
			To(Equal(group.HandleSource{Text: "cDAQ1", IfTaken: r.Name}))
	})
})

var _ = Describe("The handle of a scanned chassis", func() {
	It("Should follow the first name that a person gives", func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		svc := MustOpen(chassis.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		tx := DeferClose(env.DB.OpenTx())
		c := chassis.Chassis{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "NI cDAQ-9178",
			Serial:       uuid.New().String(),
			ResourceName: "cDAQ1",
			Model:        "cDAQ-9178",
			Alias:        "cDAQ1",
		}
		w := svc.NewWriter(tx)
		Expect(w.Create(ctx, &c)).To(Succeed())
		Expect(c.Handle).To(Equal("cdaq1"))
		Expect(w.Apply(ctx, c.Key, chassis.NewSetAction(
			chassis.SetPayload{Path: []string{"name"}, Value: "Thrust DAQ"},
		))).To(Succeed())
		var stored chassis.Chassis
		Expect(svc.NewRetrieve().Where(chassis.MatchKeys(c.Key)).Entry(&stored).
			Exec(ctx, tx)).To(Succeed())
		Expect(stored.Handle).To(Equal("thrust_daq"))
		Expect(stored.Alias).To(Equal("cDAQ1"))
	})
})
