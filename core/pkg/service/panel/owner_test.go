// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel_test

import (
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Tabs of another project", func() {
	var (
		tx    gorp.Tx
		other project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		other = project.Project{Name: uuid.New().String()}
		Expect(projectSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
	})
	createPlot := func(ctx SpecContext, p project.Key) lineplot.LinePlot {
		GinkgoHelper()
		plot := defaults.Fill(lineplot.LinePlot{
			Name:    uuid.New().String(),
			Project: &p,
		})
		Expect(plotSvc.NewWriter(tx).Create(ctx, &plot)).To(Succeed())
		return plot
	}
	plotTab := func(plot lineplot.LinePlot) panel.Tab {
		return panel.Tab{Variant: panel.ResourceTab{
			Key:      uuid.New(),
			Resource: lineplot.ResourceID(plot.Key),
		}}
	}
	createPanel := func(ctx SpecContext, tabs ...panel.Tab) panel.Panel {
		GinkgoHelper()
		p := panel.Panel{
			Name:    uuid.New().String(),
			Root:    leafNode(tabs...),
			Project: &proj.Key,
		}
		Expect(svc.NewWriter(tx).Create(ctx, &p)).To(Succeed())
		return p
	}
	insert := func(tabs ...panel.Tab) panel.Action {
		return panel.NewInsertTabsAction(panel.InsertTabsPayload{Tabs: tabs})
	}
	// foreignTab matches the error of a tab that shows plot, which is in other.
	foreignTab := func(plot lineplot.LinePlot) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"cannot reference lineplot "+plot.Key.String()+" of project "+
					other.Key.String()+" through tabs",
			)),
		)
	}

	It("Should refuse a panel with a tab that shows a plot of another project", func(
		ctx SpecContext,
	) {
		plot := createPlot(ctx, other.Key)
		Expect(svc.NewWriter(tx).Create(ctx, &panel.Panel{
			Name:    "Overview",
			Root:    leafNode(plotTab(plot)),
			Project: &proj.Key,
		})).To(foreignTab(plot))
	})

	DescribeTable("Should refuse the tab in each form that its key can have",
		func(ctx SpecContext, form func(key string) string) {
			plot := createPlot(ctx, other.Key)
			Expect(svc.NewWriter(tx).Create(ctx, &panel.Panel{
				Name: "Overview",
				Root: leafNode(panel.Tab{Variant: panel.ResourceTab{
					Key: uuid.New(),
					Resource: resource.ID{
						Type: resource.TypeLineplot,
						Key:  form(plot.Key.String()),
					},
				}}),
				Project: &proj.Key,
			})).To(foreignTab(plot))
		},
		Entry("upper case", strings.ToUpper),
		Entry("braces", func(key string) string { return "{" + key + "}" }),
	)

	It("Should refuse an insert of a tab that shows a plot of another project", func(
		ctx SpecContext,
	) {
		p := createPanel(ctx, plotTab(createPlot(ctx, proj.Key)))
		plot := createPlot(ctx, other.Key)
		Expect(svc.NewWriter(tx).Apply(ctx, p.Key, insert(plotTab(plot)))).
			To(foreignTab(plot))
	})

	It("Should not check the tab of a plot that another Core has", func(
		ctx SpecContext,
	) {
		// This Core has a plot of the same key in another project, as the plot of the
		// sample project does. It is not the plot that the tab shows.
		plot := createPlot(ctx, other.Key)
		createPanel(ctx, panel.Tab{Variant: panel.ResourceTab{
			Key:      uuid.New(),
			Resource: lineplot.ResourceID(plot.Key),
			Core:     new(uuid.New()),
		}})
	})

	It("Should keep a tab whose plot moves into another project", func(
		ctx SpecContext,
	) {
		moved := createPlot(ctx, proj.Key)
		p := createPanel(ctx, plotTab(moved))
		MustSucceed(plotSvc.NewWriter(tx).Apply(
			ctx,
			moved.Key,
			lineplot.NewSetAction(lineplot.SetPayload{
				Path:  []string{"project"},
				Value: other.Key,
			}),
		))
		Expect(svc.NewWriter(tx).Apply(
			ctx,
			p.Key,
			insert(plotTab(createPlot(ctx, proj.Key))),
		)).To(Succeed())
	})

	It("Should keep the tabs of a panel that moves into another project", func(
		ctx SpecContext,
	) {
		p := createPanel(ctx, plotTab(createPlot(ctx, proj.Key)))
		w := svc.NewWriter(tx)
		Expect(w.Apply(ctx, p.Key, setProject(other.Key))).To(Succeed())
		Expect(w.Apply(ctx, p.Key, insert(plotTab(createPlot(ctx, other.Key))))).
			To(Succeed())
	})

	It("Should check a new tab against the project that the same batch sets", func(
		ctx SpecContext,
	) {
		p := createPanel(ctx)
		Expect(svc.NewWriter(tx).Apply(
			ctx,
			p.Key,
			setProject(other.Key),
			insert(plotTab(createPlot(ctx, other.Key))),
		)).To(Succeed())
	})

	It("Should accept a tab that shows a record with no project", func(
		ctx SpecContext,
	) {
		createPanel(
			ctx,
			panel.Tab{Variant: panel.ResourceTab{
				Key: uuid.New(),
				Resource: resource.ID{
					Type: resource.TypeRange,
					Key:  uuid.New().String(),
				},
			}},
			panel.Tab{Variant: panel.ResourceTab{
				Key:      uuid.New(),
				Resource: lineplot.ResourceID(uuid.New()),
			}},
			panel.Tab{Variant: panel.ResourceTab{
				Key:      uuid.New(),
				Resource: resource.ID{Type: resource.TypeLineplot, Key: "no-uuid"},
			}},
		)
	})
})
