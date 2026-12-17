// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Retrieve", func() {
	var (
		retrieveDB *gorp.DB
		svc        *master.Service
		breaker    master.Master
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		retrieveDB = env.DB
		svc = MustOpen(master.OpenService(ctx, master.ServiceConfig{
			DB:     retrieveDB,
			Status: env.Status,
		}))
		created := lo.Map([]string{"Valve", "amber", "Breaker"}, func(
			name string,
			_ int,
		) master.Master {
			return master.Master{
				Key:       uuid.New(),
				Rack:      env.Rack.EmbeddedKey,
				Name:      name,
				Interface: "eth0",
			}
		})
		Expect(retrieveDB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[master.Key, master.Master]().
				Entries(&created).
				Exec(ctx, tx)
		})).To(Succeed())
		breaker = created[2]
	})
	names := func(ctx SpecContext, q master.Retrieve) []string {
		GinkgoHelper()
		var res []master.Master
		Expect(q.Entries(&res).Exec(ctx, retrieveDB)).To(Succeed())
		return lo.Map(res, func(m master.Master, _ int) string { return m.Name })
	}

	DescribeTable(
		"Should walk the masters by name, ignoring case",
		func(ctx SpecContext, dir gorp.Direction, expected []string) {
			q := svc.NewRetrieve().OrderBy(master.OrderByName(dir))
			Expect(names(ctx, q)).To(Equal(expected))
		},
		Entry("ascending", gorp.DirectionAsc, []string{"amber", "Breaker", "Valve"}),
		Entry("descending", gorp.DirectionDesc, []string{"Valve", "Breaker", "amber"}),
	)

	DescribeTable(
		"Should start strictly past the name and key",
		func(ctx SpecContext, dir gorp.Direction, expected []string) {
			o := master.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			Expect(names(ctx, svc.NewRetrieve().OrderBy(o))).To(Equal(expected))
		},
		Entry("ascending", gorp.DirectionAsc, []string{"Valve"}),
		Entry("descending", gorp.DirectionDesc, []string{"amber"}),
	)
})
