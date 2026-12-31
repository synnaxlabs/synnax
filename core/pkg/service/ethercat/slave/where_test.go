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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Where", Ordered, func() {
	var (
		v       vectors.Vectors[slave.Slave, slave.Where]
		whereDB *gorp.DB
		svc     *slave.Service
	)
	v = MustSucceed(vectors.Read[slave.Slave, slave.Where]("ethercat_slaves"))

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		whereDB = env.DB
		MustOpen(master.OpenService(ctx, hardware.Config{
			DB:     whereDB,
			Status: env.Status,
		}))
		svc = MustOpen(slave.OpenService(ctx, hardware.Config{
			DB:     whereDB,
			Status: env.Status,
		}))
		env.CreateRacks(ctx, vectors.Distinct(v, func(c slave.Slave) rack.Key {
			return c.Rack
		})...)
		masters := lo.UniqBy(lo.MapToSlice(v.Records, func(
			_ string,
			c slave.Slave,
		) master.Master {
			return master.Master{
				Key:       c.Master,
				Rack:      c.Rack,
				Name:      "Bus",
				Interface: "eth0",
			}
		}), func(m master.Master) master.Key { return m.Key })
		for _, m := range masters {
			Expect(whereDB.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewCreate[master.Key, *master.Master]().Entry(&m).
					Exec(ctx, tx)
			})).To(Succeed())
		}
		vectors.Create(ctx, whereDB, v)
	})

	vectors.DescribeCases(
		v,
		slave.MatchWhere,
		func() slave.Retrieve { return svc.NewRetrieve() },
		func() gorp.Snapshot { return whereDB },
	)

	vectors.ItRejectsInvalidLines(slave.MatchWhere, "name")
})
