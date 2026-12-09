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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Retrieve", func() {
	var (
		retrieveDB *gorp.DB
		svc        *chassis.Service
		breaker    chassis.Chassis
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		retrieveDB = env.DB
		svc = MustOpen(chassis.OpenService(ctx, chassis.ServiceConfig{
			DB:     retrieveDB,
			Status: env.Status,
		}))
		created := lo.Map([]string{"Valve", "amber", "Breaker"}, func(
			name string,
			_ int,
		) chassis.Chassis {
			return chassis.Chassis{
				Rack:         env.Rack.EmbeddedKey,
				Name:         name,
				Serial:       uuid.New().String(),
				ResourceName: uuid.New().String(),
				Model:        "PXIe-1071",
			}
		})
		Expect(retrieveDB.WithTx(ctx, func(tx gorp.Tx) error {
			for i := range created {
				if err := svc.NewWriter(tx).Create(ctx, &created[i]); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		breaker = created[2]
	})
	names := func(ctx SpecContext, q chassis.Retrieve) []string {
		GinkgoHelper()
		var res []chassis.Chassis
		Expect(q.Entries(&res).Exec(ctx, retrieveDB)).To(Succeed())
		return lo.Map(res, func(c chassis.Chassis, _ int) string { return c.Name })
	}

	Describe("MatchNames", func() {
		It("Should keep the chassis with the given names", func(ctx SpecContext) {
			q := svc.NewRetrieve().Where(chassis.MatchNames("Valve", "amber"))
			Expect(names(ctx, q)).To(ConsistOf("Valve", "amber"))
		})

		It("Should match the name in its exact case", func(ctx SpecContext) {
			q := svc.NewRetrieve().Where(chassis.MatchNames("AMBER"))
			Expect(names(ctx, q)).To(BeEmpty())
		})
	})

	Describe("OrderBy", func() {
		DescribeTable(
			"Should walk the chassis by name, ignoring case",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				q := svc.NewRetrieve().OrderBy(chassis.OrderByName(dir))
				Expect(names(ctx, q)).To(Equal(expected))
			},
			Entry(
				"ascending",
				gorp.DirectionAsc,
				[]string{"amber", "Breaker", "Valve"},
			),
			Entry(
				"descending",
				gorp.DirectionDesc,
				[]string{"Valve", "Breaker", "amber"},
			),
		)

		DescribeTable(
			"Should start strictly past the name and key",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				o := chassis.OrderByNameAfter(dir, breaker.Name, breaker.Key)
				Expect(names(ctx, svc.NewRetrieve().OrderBy(o))).To(Equal(expected))
			},
			Entry("ascending", gorp.DirectionAsc, []string{"Valve"}),
			Entry("descending", gorp.DirectionDesc, []string{"amber"}),
		)
	})
})
