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
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Where", Ordered, func() {
	var (
		v       vectors.Vectors[chassis.Chassis, chassis.Where]
		whereDB *gorp.DB
		svc     *chassis.Service
	)
	v = MustSucceed(vectors.Read[chassis.Chassis, chassis.Where]("ni_chassis"))

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		whereDB = env.DB
		svc = MustOpen(chassis.OpenService(ctx, hardware.Config{
			DB:     whereDB,
			Status: env.Status,
		}))
		env.CreateRacks(ctx, vectors.Distinct(v, func(c chassis.Chassis) rack.Key {
			return c.Rack
		})...)
		for _, c := range v.Records {
			Expect(whereDB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
		}
	})

	vectors.DescribeCases(
		v,
		chassis.MatchWhere,
		func() chassis.Retrieve { return svc.NewRetrieve() },
		func() gorp.Snapshot { return whereDB },
	)

	vectors.ItRejectsInvalidLines(chassis.MatchWhere, "serial")
})
