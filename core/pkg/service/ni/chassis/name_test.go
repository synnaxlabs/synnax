// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ni/chassis/versions/v1"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[chassis.Key, *chassis.Chassis] {
	env := racktestutil.OpenServices(ctx)
	svc := MustOpen(chassis.OpenService(ctx, hardware.Config{
		DB:     env.DB,
		Status: env.Status,
	}))
	return svctestutil.Names[chassis.Key, *chassis.Chassis]{
		DB:   env.DB,
		Kind: "an NI chassis",
		New: func(name string) *chassis.Chassis {
			return &chassis.Chassis{
				Key:          uuid.New(),
				Rack:         env.Rack.EmbeddedKey,
				Name:         name,
				Serial:       uuid.New().String(),
				ResourceName: uuid.New().String(),
				Model:        "PXIe-1071",
			}
		},
		Name: func(e *chassis.Chassis) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *chassis.Chassis,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *chassis.Chassis,
			name string,
		) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, chassis.NewSetAction(
				chassis.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v1.NewNameMigration(env.Status),
		EmptyName:            "NI chassis",
	}
})
