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
	"crypto/rand"
	"fmt"
	"strings"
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

// noFolder returns a matcher for text that holds each of texts, names none of folders,
// and offers no folder rename.
func noFolder(folders []string, texts ...OmegaMatcher) OmegaMatcher {
	matchers := make([]OmegaMatcher, 0, 1+len(texts)+len(folders))
	matchers = append(matchers, Not(ContainSubstring("rename the folder")))
	matchers = append(matchers, texts...)
	for _, folder := range folders {
		matchers = append(matchers, Not(ContainSubstring(folder)))
	}
	return SatisfyAll(matchers...)
}

// hintText returns a matcher for the hint on a bare name name that only channels in
// folders hold.
func hintText(name string) OmegaMatcher {
	return ContainSubstring(fmt.Sprintf(
		"channels in folders have the name %q. read one by its path",
		name,
	))
}

var _ = Describe("Check: the stored text of a calculation that reads a bare name",
	Ordered, ContinueOnFailure, func() {
		var (
			db        *gorp.DB
			svc       *channel.Service
			groups    *group.Service
			statusSvc *status.Service
			calcs     calctestutil.Creator
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			s := openServices(ctx)
			db, svc, groups = s.db, s.channel, s.groups
			statusSvc, calcs = s.status, s.calcs
			s.openGraph(ctx)
		})
		readable := func() string { return "east_" + strings.ToLower(rand.Text()) }
		spaced := func() string { return "Stand " + rand.Text() }
		// holders creates a channel with name in a new folder of each of folders, and a
		// top-level channel with name when top. It returns the top-level channel, or a
		// zero channel when not top.
		holders := func(
			ctx SpecContext,
			name string,
			top bool,
			folders ...string,
		) channel.Channel {
			GinkgoHelper()
			var topLevel channel.Channel
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				for _, f := range folders {
					g := group.Group{Name: f, Scope: resource.TypeChannel}
					if err := groups.NewWriter(tx).Create(ctx, &g); err != nil {
						return err
					}
					ch := channel.Channel{
						Handle:     name,
						DataType: telem.Int64T,
						Virtual:  true,
						Group:    &g.Key,
					}
					if err := w.Create(ctx, &ch); err != nil {
						return err
					}
				}
				if !top {
					return nil
				}
				topLevel = channel.Channel{
					Handle:     name,
					DataType: telem.Int64T,
					Virtual:  true,
				}
				return w.Create(ctx, &topLevel)
			})).To(Succeed())
			return topLevel
		}
		calc := func(name, expression string) calctestutil.Calculation {
			return calctestutil.Calculation{
				Name:       name,
				DataType:   telem.Int64T,
				Expression: expression,
			}
		}
		statusText := func(ctx SpecContext, output channel.Key) func() string {
			return func() string {
				c := MustSucceed(calcs.CalculationOf(ctx, output))
				var statuses []calculation.Status
				Expect(statusSvc.NewRetrieve[struct{}]().
					Where(status.MatchOwners[struct{}](calculation.ResourceID(c.Key))).
					Entries(&statuses).
					Exec(ctx, db)).To(Succeed())
				if len(statuses) == 0 {
					return ""
				}
				return statuses[0].Message + "\n" + statuses[0].Description
			}
		}

		DescribeTable(
			"Should refuse to create a calculation of a bare name that only channels "+
				"in folders hold, with no folder named",
			func(ctx SpecContext, place ...func() string) {
				name := "st_" + strings.ToLower(rand.Text())
				folders := make([]string, len(place))
				for i, p := range place {
					folders[i] = p()
				}
				holders(ctx, name, false, folders...)
				Expect(calcs.Create(ctx, calc(name+"_calc", "return "+name+" + 1"))).
					Error().To(MatchError(noFolder(folders, hintText(name))))
			},
			Entry("two folders whose paths need no quotes", readable, readable),
			Entry("two folders whose paths need quotes", spaced, spaced),
			Entry(
				"a folder whose path needs quotes and one whose path needs none",
				spaced,
				readable,
			),
		)

		It("Should give a calculation whose top-level channel is renamed a status "+
			"with the hint and no folder named", func(ctx SpecContext) {
			name := "st_" + strings.ToLower(rand.Text())
			folders := []string{readable(), spaced()}
			top := holders(ctx, name, true, folders...)
			c := MustSucceed(calcs.Create(
				ctx,
				calc("out_"+strings.ToLower(rand.Text()), "return "+name+" + 1"),
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Rename(ctx, top.Key(), "gone_"+strings.ToLower(rand.Text()), false)
			})).To(Succeed())
			Eventually(statusText(ctx, c.Key()), 2*time.Second, 10*time.Millisecond).
				Should(noFolder(folders, hintText(name)))
		})

		It("Should give a calculation whose top-level channel is renamed to a near "+
			"name a status with the hint and no near name", func(ctx SpecContext) {
			name := "st_" + strings.ToLower(rand.Text())
			folders := []string{readable(), spaced()}
			top := holders(ctx, name, true, folders...)
			c := MustSucceed(
				calcs.Create(ctx, calc(name+"_calc", "return "+name+" + 1")),
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ChangeHandle(ctx, top.Key(), name+"_2", false)
			})).To(Succeed())
			Eventually(statusText(ctx, c.Key()), 2*time.Second, 10*time.Millisecond).
				Should(noFolder(
					folders,
					hintText(name),
					Not(ContainSubstring(name+"_2")),
					Not(ContainSubstring(name+"_calc")),
				))
		})

		It("Should refuse to create a calculation of a bare name that no channel "+
			"holds, with the similar names hint and no similar name", func(
			ctx SpecContext,
		) {
			name := "st_" + strings.ToLower(rand.Text())
			holders(ctx, name+"_2", true)
			output := "out_" + strings.ToLower(rand.Text())
			Expect(calcs.Create(ctx, calc(output, "return "+name+" + 1"))).Error().
				To(MatchError(SatisfyAll(
					ContainSubstring(fmt.Sprintf(
						"no channel has the name %q. open it in the editor to see "+
							"similar names",
						name,
					)),
					Not(ContainSubstring(name+"_2")),
				)))
		})

		It("Should refuse to create a calculation of a bare name that no channel "+
			"holds or nears, with no channel hint", func(ctx SpecContext) {
			name := "neither_" + strings.ToLower(rand.Text())
			output := "out_" + strings.ToLower(rand.Text())
			Expect(calcs.Create(ctx, calc(output, "return "+name+" + 1"))).Error().
				To(MatchError(SatisfyAll(
					ContainSubstring(name),
					Not(ContainSubstring("did you mean")),
					Not(ContainSubstring("channels in folders")),
					Not(ContainSubstring("no channel has the name")),
					Not(ContainSubstring("open it in the editor")),
				)))
		})

		It("Should refuse an edit from the path of a read channel to its bare name, "+
			"which a top-level channel holds, with no folder named", func(
			ctx SpecContext,
		) {
			name := "st_" + strings.ToLower(rand.Text())
			plant := readable()
			holders(ctx, name, true, plant)
			c := MustSucceed(calcs.Create(
				ctx,
				calc(name+"_calc", "return "+plant+"."+name+" + 1"),
			))
			record := MustSucceed(calcs.CalculationOf(ctx, c.Key()))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := calcs.Calculation.NewWriter(tx).Apply(
					ctx,
					record.Key,
					calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
						Expression: "return " + name + " + 1",
					}),
				)
				return err
			})).To(MatchError(noFolder(
				[]string{plant},
				ContainSubstring(fmt.Sprintf(
					"%q now reads a channel that is not in a folder, but it read a "+
						"channel in a folder before",
					name,
				)),
				ContainSubstring(
					"open it in the editor to see the channel and how to fix it",
				),
			)))
		})
	})
