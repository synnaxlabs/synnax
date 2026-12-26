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
	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *chassis.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(chassis.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	newChassis := func() chassis.Chassis {
		return chassis.Chassis{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXIe-1071",
			ResourceName: "PXI2",
			Model:        "PXIe-1071",
		}
	}

	svctestutil.ItPublishesEntries(
		"chassis",
		func() svctestutil.Entries[chassis.Chassis, chassis.Action, chassis.Writer] {
			return svctestutil.Entries[chassis.Chassis, chassis.Action, chassis.Writer]{
				Signals:   env,
				Channel:   "sy_ni_chassis",
				NewWriter: svc.NewWriter,
				New:       newChassis,
				SetName: func(name string) chassis.Action {
					return chassis.NewSetAction(
						chassis.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)
})
