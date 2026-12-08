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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Retrieve", func() {
	var (
		retrieveDB *gorp.DB
		svc        *slave.Service
		breaker    slave.Slave
	)
	BeforeEach(func(ctx SpecContext) {
		retrieveDB = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(retrieveDB.Run)
		MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: retrieveDB, NameRules: channeltestutil.NameRules()},
		))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: retrieveDB}))
		stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: retrieveDB}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: retrieveDB}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:      retrieveDB,
			HostKey: 1,
			Status:  stat,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, retrieveDB, roleSvc),
			),
		}))
		MustOpen(master.OpenService(ctx, master.ServiceConfig{
			DB:     retrieveDB,
			Status: stat,
		}))
		svc = MustOpen(slave.OpenService(ctx, slave.ServiceConfig{
			DB:     retrieveDB,
			Status: stat,
		}))
		bus := master.Master{
			Key:       uuid.New(),
			Rack:      racks.EmbeddedKey,
			Name:      "Bus",
			Interface: "eth0",
		}
		Expect(retrieveDB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[master.Key, master.Master]().Entry(&bus).Exec(ctx, tx)
		})).To(Succeed())
		var serial uint64
		created := lo.Map([]string{"Valve", "amber", "Breaker"}, func(
			name string,
			_ int,
		) slave.Slave {
			serial++
			return slave.Slave{
				Key:    uuid.New(),
				Rack:   racks.EmbeddedKey,
				Name:   name,
				Serial: serial,
				Master: bus.Key,
			}
		})
		Expect(retrieveDB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[slave.Key, slave.Slave]().
				Entries(&created).
				Exec(ctx, tx)
		})).To(Succeed())
		breaker = created[2]
	})
	names := func(ctx SpecContext, q slave.Retrieve) []string {
		GinkgoHelper()
		var res []slave.Slave
		Expect(q.Entries(&res).Exec(ctx, retrieveDB)).To(Succeed())
		return lo.Map(res, func(s slave.Slave, _ int) string { return s.Name })
	}

	DescribeTable(
		"Should walk the slaves by name, ignoring case",
		func(ctx SpecContext, dir gorp.Direction, expected []string) {
			q := svc.NewRetrieve().OrderBy(slave.OrderByName(dir))
			Expect(names(ctx, q)).To(Equal(expected))
		},
		Entry("ascending", gorp.DirectionAsc, []string{"amber", "Breaker", "Valve"}),
		Entry("descending", gorp.DirectionDesc, []string{"Valve", "Breaker", "amber"}),
	)

	DescribeTable(
		"Should start strictly past the name and key",
		func(ctx SpecContext, dir gorp.Direction, expected []string) {
			o := slave.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			Expect(names(ctx, svc.NewRetrieve().OrderBy(o))).To(Equal(expected))
		},
		Entry("ascending", gorp.DirectionAsc, []string{"Valve"}),
		Entry("descending", gorp.DirectionDesc, []string{"amber"}),
	)
})
