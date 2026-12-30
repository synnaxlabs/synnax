// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

// storeGraph stores an Arc whose graph holds fns, and returns its key.
func storeGraph(ctx context.Context, n testutil.Node, fns ir.Functions) svcarc.Key {
	GinkgoHelper()
	statuses := MustSucceed(status.OpenService(ctx, status.ServiceConfig{DB: n.DB}))
	Expect(MustSucceed(svcarc.OpenTable(ctx, svcarc.TableConfig{
		DB: n.DB, Status: statuses,
	})).Close()).To(Succeed())
	Expect(statuses.Close()).To(Succeed())
	isRoot := func(_ gorp.Context, d *directory.Directory) (bool, error) {
		return d.Parent == nil, nil
	}
	var root directory.Directory
	Expect(gorp.BindValue(gorp.NewRetrieve[directory.Key, *directory.Directory]().
		Where(gorp.Match(isRoot)), &root).
		Exec(ctx, n.DB)).To(Succeed())
	a := svcarc.Arc{Variant: svcarc.AutomationArc{Base: svcarc.Base{
		Key:       uuid.New(),
		Name:      "graph",
		Directory: &root.Key,
		Source: svcarc.Source{Variant: svcarc.GraphSource{Graph: graph.Graph{
			Functions: fns,
		}}},
	}}}
	Expect(gorp.WrapWriter[svcarc.Key, *svcarc.Arc](n.DB).Set(ctx, &a)).To(Succeed())
	return a.Base().Key
}

// bodiesOf returns the body of each graph function of the Arc with key, which the
// upgrade writes as text when it can.
func bodiesOf(ctx context.Context, n testutil.Node, key svcarc.Key) []string {
	GinkgoHelper()
	var a svcarc.Arc
	Expect(gorp.BindValue(gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().
		Where(gorp.MatchKeys[svcarc.Key, *svcarc.Arc](key)), &a).
		Exec(ctx, n.DB)).To(Succeed())
	switch src := a.Base().Source.Variant.(type) {
	case svcarc.TextSource:
		return graphBodies(src.Text.Materialize().Raw)
	case svcarc.GraphSource:
		return lo.Map(src.Graph.Functions, func(f ir.Function, _ int) string {
			return f.Body.Raw
		})
	}
	Fail("unexpected source")
	return nil
}

// keptStatuses returns each status that reports an old name kept in text.
func keptStatuses(ctx context.Context, n testutil.Node) []status.Status[any] {
	GinkgoHelper()
	isKept := func(_ gorp.Context, s *status.Status[any]) (bool, error) {
		return s.Message == "Kept an old channel name in text", nil
	}
	var statuses []status.Status[any]
	Expect(gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]]().
		Where(gorp.Match(isKept)), &statuses).
		Exec(ctx, n.DB)).To(Succeed())
	return statuses
}

var _ = Describe("Text upgrade", func() {
	// storeMetrics stores a v0.62 channel named Metrics beside the Metrics folder, so
	// the upgrade renames it to Metrics_2.
	storeMetrics := func(ctx context.Context, n testutil.Node) {
		GinkgoHelper()
		storeV062(
			ctx,
			n,
			[]string{channelv1.MetricsFolder},
			func([]channelv1.Channel) {},
			folder(channelv1.MetricsFolder),
		)
	}

	It("Should report the kept reference of each graph function when two bodies keep "+
		"one at the same place", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeMetrics(ctx, n)
		storeGraph(ctx, n, ir.Functions{
			{Key: "a", Body: ir.Body{Raw: "{ return Metrics * }"}},
			{Key: "b", Body: ir.Body{Raw: "{ return Metrics * }"}},
		})
		MustOpenContext(layer.Open(ctx, n))
		Expect(keptStatuses(ctx, n)).To(HaveLen(2))
	})

	It("Should delete each staged text site once it reports them", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeMetrics(ctx, n)
		storeGraph(ctx, n, ir.Functions{
			{Key: "f", Body: ir.Body{Raw: "{ return Metrics * }"}},
		})
		MustOpenContext(layer.Open(ctx, n))
		Expect(keptStatuses(ctx, n)).To(HaveLen(1))
		Expect(channelv1.StagedTextSites(n.DB)).To(BeEmpty())
	})

	It("Should write the new name in quotes when a sibling function holds it, as "+
		"v0.62 bound each body with every function of the graph in scope", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeMetrics(ctx, n)
		key := storeGraph(ctx, n, ir.Functions{
			{Key: "Metrics_2", Body: ir.Body{Raw: "{ return 1.0 }"}},
			{Key: "f", Body: ir.Body{Raw: "{ return Metrics * 2 }"}},
		})
		MustOpenContext(layer.Open(ctx, n))
		Expect(bodiesOf(ctx, n, key)[1]).To(Equal("{ return 'Metrics_2' * 2 }"))
		Expect(keptStatuses(ctx, n)).To(BeEmpty())
	})

	It("Should report a kept reference of an Arc by the name of the Arc, and of a "+
		"graph by its function too", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeMetrics(ctx, n)
		storeArcs(ctx, n, []string{"x := Metrics * 1.0\nMetrics := 2.0"}, nil)
		storeGraph(ctx, n, ir.Functions{{
			Key:  "f",
			Body: ir.Body{Raw: "{\n\ty := Metrics * 1.0\n\tMetrics := 2.0\n}"},
		}})
		MustOpenContext(layer.Open(ctx, n))
		const why = "because a symbol that the text declares later also holds that " +
			"name. To use the symbol, declare it above that line. To use the channel, " +
			"rename the symbol, then write the new name, or its path when the " +
			"channel is in a folder."
		Expect(keptStatuses(ctx, n)).To(ConsistOf(
			HaveField("Description", `The upgrade renamed channel "Metrics" to `+
				`"Metrics_2", but the text of Arc "text" still reads the old name at `+
				`line 1, column 6, `+why),
			HaveField("Description", `The upgrade renamed channel "Metrics" to `+
				`"Metrics_2", but the text of function "f" of Arc "graph" still `+
				`reads the old name at line 2, column 7, `+why),
		))
	})

	DescribeTable("Should write the new name into a graph body beside a function "+
		"that has no body yet", func(ctx SpecContext, fns ir.Functions, want string) {
		n := testutil.NewNode(ctx)
		storeMetrics(ctx, n)
		key := storeGraph(ctx, n, fns)
		MustOpenContext(layer.Open(ctx, n))
		Expect(bodiesOf(ctx, n, key)[1]).To(Equal(want))
		Expect(keptStatuses(ctx, n)).To(BeEmpty())
	},
		Entry("a later input named like that function", ir.Functions{
			{Key: "g"},
			{
				Key:     "f",
				Inputs:  types.Params{{Name: "g", Type: types.F64()}},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
				Body:    ir.Body{Raw: "{ return Metrics * g }"},
			},
		}, "{ return Metrics_2 * g }"),
		Entry("a second function under that key", ir.Functions{
			{Key: "g"},
			{Key: "g", Body: ir.Body{Raw: "{ return Metrics }"}},
		}, "{ return Metrics_2 }"),
	)

	It("Should open a v0.62 store that holds a graph function whose input holds the "+
		"key of its function", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeMetrics(ctx, n)
		// v0.62 reported this graph as a diagnostic when it compiled it.
		key := storeGraph(ctx, n, ir.Functions{{
			Key:     "scale",
			Inputs:  types.Params{{Name: "scale", Type: types.F64()}},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			Body:    ir.Body{Raw: "{ return Metrics * scale }"},
		}})
		MustOpenContext(layer.Open(ctx, n))
		Expect(bodiesOf(ctx, n, key)).To(Equal([]string{"{ return Metrics * scale }"}))
		Expect(keptStatuses(ctx, n)).To(HaveLen(1))
	})
})
