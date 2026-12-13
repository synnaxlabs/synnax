// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: applies that delete the output of a calculation with a hidden channel",
	Ordered, ContinueOnFailure, func() {
		var (
			layer *service.Layer
			db    *gorp.DB
			apply freighter.UnaryHandler[apiimpact.ApplyRequest, apiimpact.Response]
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			layer = MustOpenContext(svclayer.Open(ctx, node))
			svc, binder := openRoutes(db, layer)
			apply = svc.ApplyHandler(binder)
		})

		createChannel := func(ctx SpecContext, dt telem.DataType) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: dt,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		// createCalc creates a calculation with expression and ops, and returns it with
		// its output.
		createCalc := func(
			ctx SpecContext,
			expression string,
			ops ...calculation.Operation,
		) (calculation.Calculation, channel.Channel) {
			GinkgoHelper()
			out := createChannel(ctx, telem.Float32T)
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: expression,
				Operations: ops,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Calculation.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			return c, out
		}
		createUser := func(ctx SpecContext, objects ...resource.ID) user.User {
			GinkgoHelper()
			u := MustSucceed(rbactestutil.CreateUser(
				ctx,
				db,
				layer.RBAC,
				layer.User,
				user.User{Name: uuid.New().String()},
			))
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				layer.RBAC,
				layer.User,
				u.Key,
				[]access.Action{
					access.ActionRetrieve,
					access.ActionUpdate,
					access.ActionDelete,
				},
				objects...,
			))
			return u
		}
		refused := func(hidden channel.Channel) types.GomegaMatcher {
			return SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("a record that it cannot retrieve")),
				Not(MatchError(ContainSubstring(hidden.Key().String()))),
				Not(MatchError(ContainSubstring(hidden.Name))),
			)
		}
		deleteOf := func(ch channel.Channel) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.DeleteChange{
				Records: []resource.ID{channel.ResourceID(ch.Key())},
			}}
		}
		// expectRemain checks whether out and the calculation c both remain.
		expectRemain := func(
			ctx SpecContext,
			out channel.Channel,
			c calculation.Calculation,
			remain bool,
		) {
			GinkgoHelper()
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(out.Key())).
				Exists(ctx, db)).To(Equal(remain), "whether the output remains")
			Expect(layer.Calculation.NewRetrieve().
				Where(calculation.MatchKeys(c.Key)).
				Exists(ctx, db)).To(Equal(remain), "whether the calculation remains")
		}
		// grant creates a user that may act on out and c, and on x, which c reads.
		grant := func(
			ctx SpecContext,
			x, out channel.Channel,
			c calculation.Calculation,
		) user.User {
			GinkgoHelper()
			return createUser(
				ctx,
				channel.ResourceID(x.Key()),
				channel.ResourceID(out.Key()),
				calculation.ResourceID(c.Key),
			)
		}
		// fixture is a calculation c with output out that links hidden, and a user u
		// that may act on c, out, and each other channel of c.
		type fixture struct {
			hidden, out channel.Channel
			c           calculation.Calculation
			u           user.User
		}
		readsHidden := func(ctx SpecContext) fixture {
			GinkgoHelper()
			x := createChannel(ctx, telem.Float32T)
			y := createChannel(ctx, telem.Float32T)
			c, out := createCalc(ctx, "return "+x.Name+" + "+y.Name)
			return fixture{hidden: y, out: out, c: c, u: grant(ctx, x, out, c)}
		}
		resetsHidden := func(ctx SpecContext) fixture {
			GinkgoHelper()
			x := createChannel(ctx, telem.Float32T)
			r := createChannel(ctx, telem.BooleanT)
			reset := r.Key()
			c, out := createCalc(
				ctx,
				"return "+x.Name+" * 2",
				calculation.Operation{Variant: calculation.AvgOperation{
					Window: calculation.Window{Reset: &reset, Duration: telem.Second},
				}},
			)
			return fixture{hidden: r, out: out, c: c, u: grant(ctx, x, out, c)}
		}

		DescribeTable(
			"Should delete the output and its calculation on an apply with no token "+
				"and no picks, and show no entry",
			func(ctx SpecContext, setup func(SpecContext) fixture) {
				f := setup(ctx)
				res := MustSucceed(apply(AuthedCtx(ctx, f.u), apiimpact.ApplyRequest{
					Change: deleteOf(f.out),
				}))
				deleted, ok := res.Variant.(apiimpact.DeleteResponse)
				Expect(ok).To(BeTrue())
				Expect(deleted.Plan.Entries).To(BeEmpty())
				Expect(deleted.Plan.Records).
					To(ConsistOf(channel.ResourceID(f.out.Key())))
				expectRemain(ctx, f.out, f.c, false)
			},
			Entry("a calculation that reads a hidden channel", readsHidden),
			Entry("a calculation that a hidden channel resets", resetsHidden),
		)

		DescribeTable("Should refuse an apply with a guessed token of a delete of the "+
			"output, and keep the output and its calculation",
			func(ctx SpecContext, setup func(SpecContext) fixture) {
				f := setup(ctx)
				Expect(apply(AuthedCtx(ctx, f.u), apiimpact.ApplyRequest{
					Change: deleteOf(f.out),
					Token:  "00",
				})).Error().To(refused(f.hidden))
				expectRemain(ctx, f.out, f.c, true)
			},
			Entry("a calculation that reads a hidden channel", readsHidden),
			Entry("a calculation that a hidden channel resets", resetsHidden),
		)

		DescribeTable(
			"Should refuse an apply with the token of the full plan of a delete of "+
				"the output, and keep the output and its calculation",
			func(ctx SpecContext, setup func(SpecContext) fixture) {
				f := setup(ctx)
				full := MustSucceed(layer.Impact.Plan(
					ctx,
					db,
					[]resource.ID{channel.ResourceID(f.out.Key())},
					impact.PlanOptions{},
				))
				Expect(full.Entries).ToNot(BeEmpty())
				Expect(apply(AuthedCtx(ctx, f.u), apiimpact.ApplyRequest{
					Change: deleteOf(f.out),
					Token:  full.Token,
				})).Error().To(refused(f.hidden))
				expectRemain(ctx, f.out, f.c, true)
			},
			Entry("a calculation that reads a hidden channel", readsHidden),
			Entry("a calculation that a hidden channel resets", resetsHidden),
		)
	},
)
