// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package graph_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A folder that is gone before the graph reads its change", func() {
	It("Should still reconcile the other folders of the batch", func(ctx SpecContext) {
		s := openServices(ctx)
		g := s.openGraph(ctx)
		write := func(f func(tx gorp.Tx) error) {
			GinkgoHelper()
			Expect(s.db.WithTx(ctx, f)).To(Succeed())
		}
		folder := func(name string) group.Group {
			GinkgoHelper()
			f := group.Group{Name: name, Scope: resource.TypeChannel}
			write(func(tx gorp.Tx) error {
				return s.groups.NewWriter(tx).Create(ctx, &f)
			})
			return f
		}
		rename := func(f group.Group, name string) {
			GinkgoHelper()
			write(func(tx gorp.Tx) error {
				return s.groups.NewWriter(tx).Apply(
					ctx,
					f.Key,
					group.NewSetAction(group.SetPayload{
						Path: []string{"name"}, Value: name,
					}),
				)
			})
		}
		create := func(name string, f group.Group) {
			GinkgoHelper()
			write(func(tx gorp.Tx) error {
				return s.channel.NewWriter(tx).Create(ctx, &channel.Channel{
					Name:     name,
					DataType: telem.Int64T,
					Virtual:  true,
					Group:    &f.Key,
				})
			})
		}
		gate, gone, stand := folder("gone_gate"), folder("gone"), folder("gone_stand")
		create("gone_y", stand)
		created := waitForBatch(g, "gone_held")
		create("gone_held", gate)
		Eventually(created, 2*time.Second).Should(BeClosed())
		inspected := waitForBatch(g, "gone_calc")
		calc := MustSucceed(s.calcs.Create(ctx, calctestutil.Calculation{
			Handle:     "gone_calc",
			DataType:   telem.Int64T,
			Expression: "return gone_stand.gone_y + 1",
		}))
		Eventually(inspected, 2*time.Second).Should(BeClosed())
		owner := calculation.ResourceID(
			MustSucceed(s.calcs.CalculationOf(ctx, calc.Key())).Key,
		)
		statuses := func() []calculation.Status {
			GinkgoHelper()
			var res []calculation.Status
			Expect(s.status.NewRetrieve[struct{}]().
				Where(status.MatchOwners[struct{}](owner)).
				Entries(&res).
				Exec(ctx, s.db)).To(Succeed())
			return res
		}

		// The rename of the gate holds the graph, so the changes after it are one
		// batch.
		held, release := holdGraph(g, "gone_held")
		DeferCleanup(release)
		rename(gate, "gone_gate_2")
		Eventually(held, 2*time.Second).Should(BeClosed())
		rename(gone, "gone_2")
		rename(stand, "gone_stand_2")
		write(func(tx gorp.Tx) error {
			return s.groups.NewWriter(tx).Delete(ctx, gone.Key)
		})
		Expect(statuses()).To(BeEmpty())
		release()
		Eventually(statuses, 2*time.Second, 10*time.Millisecond).ShouldNot(BeEmpty())
	})
})
