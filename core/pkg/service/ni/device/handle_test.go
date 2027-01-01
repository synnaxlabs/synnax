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
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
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

var _ = Describe("A scanned handle", func() {
	It("Should stay when a person names the device", func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		svc := MustOpen(device.OpenService(ctx, hardware.Config{
			DB:     env.DB,
			Status: env.Status,
		}))
		tx := DeferClose(env.DB.OpenTx())
		d := device.Device{
			Key:  uuid.New(),
			Rack: env.Rack.EmbeddedKey,
			Name: "NI 9205", Handle: "cdaq1mod3",
			Serial:       new(uuid.New().String()),
			ResourceName: "cDAQ1Mod3",
			Model:        "NI 9205",
		}
		w := svc.NewWriter(tx)
		Expect(w.Create(ctx, &d)).To(Succeed())
		Expect(w.Apply(ctx, d.Key, device.NewSetAction(
			device.SetPayload{Path: []string{"name"}, Value: "Chamber inputs"},
		))).To(Succeed())
		var stored device.Device
		Expect(svc.NewRetrieve().Where(device.MatchKeys(d.Key)).Entry(&stored).
			Exec(ctx, tx)).To(Succeed())
		Expect(stored.Name).To(Equal("Chamber inputs"))
		Expect(stored.Handle).To(Equal("cdaq1mod3"))
	})
})
