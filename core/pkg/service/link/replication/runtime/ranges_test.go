// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime_test

import (
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Ranges", func() {
	It("Should copy ranges, and say how many the other Core refuses", func(
		ctx SpecContext,
	) {
		here, other := serveSender(ctx, "Engine"), testutil.Serve(ctx, "Lab")
		here.store(ctx, here.channels(ctx, nil, "p_01"), 1)
		good := ranger.Range{
			Name: "Hot fire", TimeRange: telem.TimeRange{Start: 1, End: 2},
		}
		// An older release stored a range with no start.
		bad := ranger.Range{
			Key: uuid.New(), Name: "No start", TimeRange: telem.TimeRange{End: 2},
		}
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := here.Ranger.NewWriter(tx).Create(ctx, &good); err != nil {
				return err
			}
			return gorp.NewCreate[ranger.Key, *ranger.Range]().
				Entry(&bad).
				Exec(ctx, tx)
		})).To(Succeed())
		to := here.linkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(to))
		Eventually(here.statusOf).WithArguments(ctx, to).
			WithTimeout(20 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Some ranges are not copied"),
				HaveField("Description", SatisfyAll(
					HavePrefix("The other Core refused No start: "),
					HaveSuffix("Change a refused range to send it again."),
				)),
				HaveField("Details.Ranges", uint32(1)),
			))
		var held ranger.Range
		Expect(other.Ranger.NewRetrieve().
			Where(ranger.MatchKeys(good.Key)).
			Entry(&held).
			Exec(ctx, other.DB)).To(Succeed())
		Expect(held.Name).To(Equal("Hot fire"))
	})

	It(
		"Should show an error while the user of the link may not write ranges there",
		func(
			ctx SpecContext,
		) {
			here, other := serveSender(ctx, "Engine"), testutil.Serve(ctx, "Lab")
			as := other.CreateUser(ctx)
			grant := func(types ...resource.Type) {
				GinkgoHelper()
				for _, typ := range types {
					MustSucceed(rbactestutil.Grant(
						ctx, other.DB, other.RBAC, other.User, as, access.AllActions,
						resource.ID{Type: typ},
					))
				}
			}
			// The first grant takes the role that the user has until then.
			grant(
				resource.TypeProject, resource.TypeGroup, resource.TypeChannel,
				resource.TypeFramer,
			)
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			r := ranger.Range{
				Name: "Hot fire", TimeRange: telem.TimeRange{Start: 1, End: 2},
			}
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Ranger.NewWriter(tx).Create(ctx, &r)
			})).To(Succeed())
			to := here.LinkAs(ctx, other, "Lab", as)
			here.apply(ctx, wholeCore(to))
			Eventually(here.statusOf).WithArguments(ctx, to).
				WithTimeout(20 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantError),
					HaveField("Message", "Some ranges are not copied"),
					HaveField("Description", ContainSubstring(
						"The user of the link cannot copy ranges.",
					)),
				))
			here.arrive(ctx, other, keys, 1)
			grant(resource.TypeRange, resource.TypeLabel, resource.TypeColor)
			Eventually(here.statusOf).WithArguments(ctx, to).
				WithTimeout(20*time.Second).
				Should(HaveField("Variant", status.VariantSuccess), here.describeCopies(ctx))
		},
	)
})
