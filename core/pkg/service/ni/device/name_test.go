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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[device.Key, *device.Device] {
	env := racktestutil.OpenServices(ctx)
	svc := MustOpen(device.OpenService(ctx, hardware.Config{
		DB:     env.DB,
		Status: env.Status,
	}))
	return svctestutil.Names[device.Key, *device.Device]{
		DB:   env.DB,
		Kind: "an NI device",
		New: func(name string) *device.Device {
			return &device.Device{
				Key:          uuid.New(),
				Rack:         env.Rack.EmbeddedKey,
				Name:         name,
				Serial:       new(uuid.New().String()),
				ResourceName: uuid.New().String(),
				Model:        "PXI-6255",
			}
		},
		Name: func(e *device.Device) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *device.Device,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *device.Device,
			name string,
		) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, device.NewSetAction(
				device.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v2.NewNameMigration(env.Status),
		EmptyName:            "NI device",
	}
})
