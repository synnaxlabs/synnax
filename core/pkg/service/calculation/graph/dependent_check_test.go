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
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	graph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a calculation that reads another calculation",
	Ordered, ContinueOnFailure, func() {
		var (
			db        *gorp.DB
			svc       *channel.Service
			statusSvc *status.Service
			calcs     calctestutil.Creator
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
				DB: db,
				NameRules: map[resource.Type]group.NameRule{
					resource.TypeChannel: channel.CheckFolderName,
				},
			}))
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
			statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
			svc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
				Channel: node.Channel,
				Framer:  node.Framer,
				TS:      node.Storage.TS,
				DB:      db,
				HostKey: node.Identity.HostKey,
				Status:  statusSvc,
				Group:   groups,
			}))
			calcs = calctestutil.Creator{
				DB:      db,
				Channel: svc,
				Calculation: MustOpen(calculation.OpenService(
					ctx,
					calculation.ServiceConfig{
						DB:      db,
						Channel: svc,
						Framer:  node.Framer,
					},
				)),
			}
			MustOpen(graph.Open(ctx, graph.Config{
				DB:          db,
				Channel:     svc,
				Calculation: calcs.Calculation,
				Status:      statusSvc,
				Group:       groups,
			}))
		})
		calc := func(ctx SpecContext, name, expression string) channel.Channel {
			GinkgoHelper()
			return MustSucceed(calcs.Create(
				ctx,
				calctestutil.Calculation{
					Name:       name,
					DataType:   telem.Int64T,
					Expression: expression,
				},
			))
		}
		setExpression := func(ctx SpecContext, output channel.Key, expression string) {
			GinkgoHelper()
			c := MustSucceed(calcs.CalculationOf(ctx, output))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := calcs.Calculation.NewWriter(tx).Apply(
					ctx,
					c.Key,
					calculation.NewSetAction(calculation.SetPayload{
						Path:  []string{"expression"},
						Value: expression,
					}),
				)
				return err
			})).To(Succeed())
		}
		messages := func(ctx SpecContext, output channel.Key) func() []string {
			return func() []string {
				c := MustSucceed(calcs.CalculationOf(ctx, output))
				var statuses []calculation.Status
				Expect(statusSvc.NewRetrieve[struct{}]().
					Where(status.MatchOwners[struct{}](calculation.ResourceID(c.Key))).
					Entries(&statuses).
					Exec(ctx, db)).To(Succeed())
				found := make([]string, len(statuses))
				for i, s := range statuses {
					found[i] = s.Message
				}
				return found
			}
		}

		It("Should clear the error of a dependent once its upstream is valid "+
			"again", func(ctx SpecContext) {
			src := channel.Channel{
				Name:     "heal_src",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &src)
			})).To(Succeed())
			up := calc(ctx, "heal_up", "return heal_src * 2")
			down := calc(ctx, "heal_down", "return heal_up + 1")
			setExpression(ctx, up.Key(), `return "a"`)
			Eventually(messages(ctx, down.Key()), 5*time.Second, 10*time.Millisecond).
				Should(ContainElement("Failed to compile calculation"))
			setExpression(ctx, up.Key(), "return heal_src * 3")
			Eventually(messages(ctx, down.Key()), 5*time.Second, 10*time.Millisecond).
				ShouldNot(ContainElement("Failed to compile calculation"))
		})
	})
