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
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
)

// storeGraphArc stores, as a v0.62 Core left it, an Arc that holds g, with a task of
// each name that starts on its own and runs it. It returns the keys of the Arc and the
// tasks.
func storeGraphArc(
	ctx context.Context,
	n testutil.Node,
	g graph.Graph,
	tasks ...string,
) (svcarc.Key, []task.Key) {
	GinkgoHelper()
	storeArcs(ctx, n, nil, nil)
	isRoot := func(_ gorp.Context, d *directory.Directory) (bool, error) {
		return d.Parent == nil, nil
	}
	var root directory.Directory
	Expect(gorp.BindValue(gorp.NewRetrieve[directory.Key, *directory.Directory]().
		Where(gorp.Match(isRoot)), &root).
		Exec(ctx, n.DB)).To(Succeed())
	a := svcarc.Arc{Variant: svcarc.AutomationArc{Base: svcarc.Base{
		Key:       uuid.New(),
		Name:      "Pressure",
		Directory: &root.Key,
		Source:    svcarc.Source{Variant: svcarc.GraphSource{Graph: g}},
	}}}
	Expect(gorp.WrapWriter[svcarc.Key, *svcarc.Arc](n.DB).Set(ctx, &a)).To(Succeed())
	Expect(MustSucceed(arctask.OpenService(ctx, arctask.ServiceConfig{DB: n.DB})).
		Close()).To(Succeed())
	chain := taskversions.NewMigrations(taskversions.MigrationsConfig{})
	markTaskChain(ctx, n.DB, chain[len(chain)-1].Key())
	keys := make([]task.Key, len(tasks))
	for i, name := range tasks {
		cfg := arctask.Config{ArcKey: a.Base().Key}
		cfg.Key, cfg.AutoStart = uuid.New(), true
		Expect(gorp.WrapWriter[uuid.UUID, *arctask.Config](n.DB).Set(ctx, &cfg)).
			To(Succeed())
		Expect(gorp.WrapWriter[task.Key, *task.Task](n.DB).Set(ctx, &task.Task{
			Key:  cfg.Key,
			Name: name,
			Type: arctask.Type,
		})).To(Succeed())
		keys[i] = cfg.Key
	}
	return a.Base().Key, keys
}

// autoStarts reports whether the Arc task with key starts on its own.
func autoStarts(ctx context.Context, n testutil.Node, key task.Key) bool {
	GinkgoHelper()
	var cfg arctask.Config
	Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *arctask.Config]().
		Where(gorp.MatchKeys[uuid.UUID, *arctask.Config](key)), &cfg).
		Exec(ctx, n.DB)).To(Succeed())
	return cfg.AutoStart
}

// unconverted is a graph with no text form.
var unconverted = graph.Graph{
	Nodes:  graph.Nodes{{Key: "a"}},
	Inputs: map[string]msgpack.EncodedJSON{"a": {"type": "select"}},
}

var _ = Describe("Graph upgrade", func() {
	It("Should write a graph Arc as text", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"pressure"}, func([]channelv1.Channel) {})
		key, tks := storeGraphArc(ctx, n, graph.Graph{Functions: ir.Functions{{
			Key:     "f",
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			Body:    ir.Body{Raw: "{ return 1.0 }"},
		}}}, "Pressure task")
		l := MustOpenContext(layer.Open(ctx, n))
		raw := sourceOf(ctx, n, key)
		Expect(raw).To(HavePrefix("func f() f64"))
		Expect(graphBodies(raw)).To(Equal([]string{"{ return 1.0 }"}))
		Expect(autoStarts(ctx, n, tks[0])).To(BeTrue())
		Expect(taskStatuses(ctx, l.Status, n, tks[0])).To(BeEmpty())
	})

	It("Should keep a graph with no text form as a comment, and stop each of its "+
		"tasks", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"pressure"}, func([]channelv1.Channel) {})
		key, tks := storeGraphArc(ctx, n, unconverted, "Pressure task", "Vent task")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).To(
			HavePrefix("// This Arc was a graph with no text form."),
		)
		for i, name := range []string{"Pressure task", "Vent task"} {
			Expect(autoStarts(ctx, n, tks[i])).To(BeFalse())
			stats := taskStatuses(ctx, l.Status, n, tks[i])
			Expect(stats).To(HaveLen(1))
			Expect(stats[0].Name).To(Equal(name))
			Expect(stats[0].Variant).To(Equal(status.VariantError))
			Expect(stats[0].Message).To(Equal("Graph Arc not converted"))
			Expect(
				stats[0].Description,
			).To(ContainSubstring("node a (select) has no edges"))
			Expect(stats[0].Details.Running).To(BeFalse())
		}
	})

	It("Should start the Core when a node with no text form has a position that JSON "+
		"cannot hold", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"pressure"}, func([]channelv1.Channel) {})
		g := unconverted
		g.Nodes = graph.Nodes{{Key: "a", Position: spatial.XY{X: math.Inf(1)}}}
		key, tks := storeGraphArc(ctx, n, g, "Pressure task")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).To(ContainSubstring(`"x": "Infinity"`))
		Expect(autoStarts(ctx, n, tks[0])).To(BeFalse())
		Expect(taskStatuses(ctx, l.Status, n, tks[0])).To(HaveLen(1))
	})

	It("Should keep a graph with no text form and no task as a comment",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"pressure"}, func([]channelv1.Channel) {})
			key, _ := storeGraphArc(ctx, n, unconverted)
			MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(
				HavePrefix("// This Arc was a graph with no text form."),
			)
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
