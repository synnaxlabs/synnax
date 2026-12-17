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
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

// storeGraphArc stores, as a v0.62 Core left it, an Arc that holds g, with a task that
// starts on its own and runs it. It returns the keys of the Arc and the task.
func storeGraphArc(
	ctx context.Context,
	n testutil.Node,
	g graph.Graph,
) (svcarc.Key, task.Key) {
	GinkgoHelper()
	storeArcs(ctx, n, nil, nil)
	a := svcarc.Arc{Variant: svcarc.AutomationArc{Base: svcarc.Base{
		Key:    uuid.New(),
		Name:   "Pressure",
		Source: svcarc.Source{Variant: svcarc.GraphSource{Graph: g}},
	}}}
	Expect(gorp.WrapWriter[svcarc.Key, *svcarc.Arc](n.DB).Set(ctx, &a)).To(Succeed())
	Expect(MustSucceed(arctask.OpenService(ctx, arctask.ServiceConfig{DB: n.DB})).
		Close()).To(Succeed())
	chain := taskversions.NewMigrations(taskversions.MigrationsConfig{})
	markTaskChain(ctx, n.DB, chain[len(chain)-1].Key())
	cfg := arctask.Config{ArcKey: a.Base().Key}
	cfg.Key, cfg.AutoStart = uuid.New(), true
	Expect(gorp.WrapWriter[uuid.UUID, *arctask.Config](n.DB).Set(ctx, &cfg)).
		To(Succeed())
	Expect(gorp.WrapWriter[task.Key, *task.Task](n.DB).Set(ctx, &task.Task{
		Key:  cfg.Key,
		Name: "Pressure task",
		Type: arctask.Type,
	})).To(Succeed())
	return a.Base().Key, cfg.Key
}

// graphOf returns a graph of nodes, keyed by their place, each with the params of its
// entry in inputs, and joined by edges from each output to the input of the next node.
func graphOf(inputs ...msgpack.EncodedJSON) graph.Graph {
	g := graph.Graph{Inputs: make(map[string]msgpack.EncodedJSON, len(inputs))}
	for i, in := range inputs {
		key := string(rune('a' + i))
		g.Nodes = append(g.Nodes, graph.Node{Key: key})
		g.Inputs[key] = in
		if i > 0 {
			prev := string(rune('a' + i - 1))
			g.Edges = append(g.Edges, graph.Edge{
				Key:    prev + key,
				Source: ir.Handle{Node: prev, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: key, Param: ir.DefaultInputParam},
				Kind:   ir.EdgeKindContinuous,
			})
		}
	}
	return g
}

var _ = Describe("Graph upgrade", func() {
	It("Should write a graph Arc as text", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		chs := storeV062(ctx, n, []string{"pressure", "vent"}, nil)
		key, tk := storeGraphArc(ctx, n, graphOf(
			msgpack.EncodedJSON{"type": "on", "channel": chs[0].Key()},
			msgpack.EncodedJSON{"type": "write", "channel": chs[1].Key()},
		))
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).To(Equal("pressure -> vent\n"))
		var cfg arctask.Config
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *arctask.Config]().
			Where(gorp.MatchKeys[uuid.UUID, *arctask.Config](tk)), &cfg).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(cfg.AutoStart).To(BeTrue())
		Expect(taskStatuses(ctx, l.Status, n, tk)).To(BeEmpty())
	})

	It("Should keep a graph with no text form as a comment, and stop its task",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"pressure"}, nil)
			key, tk := storeGraphArc(ctx, n, graphOf(
				msgpack.EncodedJSON{"type": "select"},
			))
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(
				HavePrefix("// This Arc was a graph with no text form."),
			)
			var cfg arctask.Config
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *arctask.Config]().
				Where(gorp.MatchKeys[uuid.UUID, *arctask.Config](tk)), &cfg).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(cfg.AutoStart).To(BeFalse())
			stats := taskStatuses(ctx, l.Status, n, tk)
			Expect(stats).To(HaveLen(1))
			Expect(stats[0].Name).To(Equal("Pressure task"))
			Expect(stats[0].Variant).To(Equal(status.VariantError))
			Expect(stats[0].Message).To(Equal("Graph Arc not converted"))
			Expect(
				stats[0].Description,
			).To(ContainSubstring("node a (select) has no edges"))
			Expect(stats[0].Details.Running).To(BeFalse())
		})
})

// taskStatuses returns the statuses that the task with key owns.
func taskStatuses(
	ctx context.Context,
	statuses *status.Service,
	n testutil.Node,
	key task.Key,
) []task.Status {
	GinkgoHelper()
	var out []task.Status
	Expect(statuses.NewRetrieve[task.StatusDetails]().
		Where(status.MatchOwners[task.StatusDetails](task.Task{Key: key}.ResourceID())).
		Entries(&out).
		Exec(ctx, n.DB)).To(Succeed())
	return out
}
