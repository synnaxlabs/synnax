// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Resources", func() {
	var (
		node     disttestutil.Node
		provider resource.Provider
		creator  calctestutil.Creator
	)
	BeforeEach(func(ctx SpecContext) {
		node = disttestutil.NewNode(ctx)
		channels := openChannels(ctx, node)
		svc := openCalculations(ctx, node, channels)
		provider = svc.Resources()
		creator = calctestutil.Creator{DB: node.DB, Channel: channels, Calculation: svc}
	})

	create := func(ctx SpecContext, name string) calculation.Key {
		GinkgoHelper()
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     name,
			Expression: "return 1",
		}))
		return MustSucceed(creator.CalculationOf(ctx, out.Key())).Key
	}

	Describe("Retrieve", func() {
		It("Should name each calculation after its output", func(ctx SpecContext) {
			pump, valve := create(ctx, "pump_rate"), create(ctx, "valve_rate")
			Expect(provider.Retrieve(ctx, node.DB, []resource.ID{
				calculation.ResourceID(valve),
				calculation.ResourceID(pump),
			})).To(ConsistOf(
				resource.Resource{ID: calculation.ResourceID(pump), Name: "pump_rate"},
				resource.Resource{
					ID:   calculation.ResourceID(valve),
					Name: "valve_rate",
				},
			))
		})

		It("Should show the name of an output that has one", func(ctx SpecContext) {
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "pump_rate",
				Expression: "return 1",
			}))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := creator.Channel.NewWriter(tx).Apply(
					ctx,
					out.Key(),
					channel.NewSetAction(channel.SetPayload{
						Path: []string{"name"}, Value: "Pump rate (rpm)",
					}),
				)
				return err
			})).To(Succeed())
			calc := MustSucceed(creator.CalculationOf(ctx, out.Key()))
			id := calculation.ResourceID(calc.Key)
			Expect(provider.Retrieve(ctx, node.DB, []resource.ID{id})).To(Equal(
				[]resource.Resource{{ID: id, Name: "Pump rate (rpm)"}},
			))
		})

		It("Should leave out an ID that names no calculation", func(ctx SpecContext) {
			pump := create(ctx, "pump_rate")
			Expect(provider.Retrieve(ctx, node.DB, []resource.ID{
				calculation.ResourceID(uuid.New()),
				calculation.ResourceID(pump),
			})).To(ConsistOf(
				resource.Resource{ID: calculation.ResourceID(pump), Name: "pump_rate"},
			))
		})

		It(
			"Should return no records when no ID names a calculation",
			func(ctx SpecContext) {
				Expect(provider.Retrieve(ctx, node.DB, []resource.ID{
					calculation.ResourceID(uuid.New()),
				})).To(BeEmpty())
			},
		)

		DescribeTable(
			"Should refuse a key that is not a calculation key",
			func(ctx SpecContext, key string) {
				Expect(provider.Retrieve(ctx, node.DB, []resource.ID{{
					Type: resource.TypeCalculation,
					Key:  key,
				}})).Error().To(MatchError(validate.ErrValidation))
			},
			Entry("Not a UUID", "pump"),
			Entry("Upper case", "6BA7B810-9DAD-11D1-80B4-00C04FD430C8"),
		)
	})

	It("Should leave every calculation out of Search", func(ctx SpecContext) {
		create(ctx, "pump_rate")
		res := MustSucceed(provider.Search(ctx, node.DB, search.Query[resource.ID]{
			Term:  "pump_rate",
			Limit: 10,
		}))
		Expect(res.Keys).To(BeEmpty())
	})

	It("Should leave every calculation out of List", func(ctx SpecContext) {
		create(ctx, "pump_rate")
		Expect(provider.List(ctx, node.DB, 10, nil)).To(BeEmpty())
	})

	Describe("Placed", func() {
		It("Should return no records with no calculation", func(ctx SpecContext) {
			Expect(provider.Placed(ctx, node.DB)).To(BeEmpty())
		})

		It("Should place and keep each calculation as its output", func(
			ctx SpecContext,
		) {
			stand := createProjects(ctx, node.DB, "stand_3")[0]
			folder := createFolder(ctx, node.DB, stand, "pressure")
			place := func(output channel.Channel) resource.ID {
				GinkgoHelper()
				c := calculation.Calculation{Expression: "return 1"}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := creator.Calculation.NewWriter(tx).
						CreateOutput(ctx, &c, output)
					return err
				})).To(Succeed())
				return calculation.ResourceID(c.Key)
			}
			global := place(channel.Channel{Name: "global_rate"})
			top := place(channel.Channel{Name: "top_rate", Project: &stand.Key})
			kept := place(channel.Channel{Name: "kept_size"})
			inFolder := place(channel.Channel{
				Name: "folder_rate", Group: &folder.Key,
			})
			Expect(provider.Placed(ctx, node.DB)).To(ConsistOf(
				resource.Placed{ID: global, Name: "global_rate"},
				resource.Placed{
					ID:     top,
					Name:   "top_rate",
					Places: []resource.ID{stand.ResourceID()},
				},
				resource.Placed{
					ID:   inFolder,
					Name: "folder_rate",
					Places: []resource.ID{
						group.ResourceID(folder.Key), stand.ResourceID(),
					},
				},
				resource.Placed{
					ID:       kept,
					Name:     "kept_size",
					Internal: true,
				},
			))
		})
	})
})
