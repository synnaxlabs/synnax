// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	arclang "github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// deployMarker marks the context of the compile that hands a Driver its program.
type deployMarker struct{}

var _ = Describe("Compile keys breaker 2", Ordered, ContinueOnFailure, func() {
	var in, out, other channel.Channel
	createArc := func(ctx SpecContext, b arc.Base) arc.Arc {
		GinkgoHelper()
		return createDeleted(ctx, newAutomation(b))
	}
	textBase := func(name, raw string) arc.Base {
		return arc.Base{
			Name:   name,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		}
	}
	graphBase := func(name string, source, sink channel.Key) arc.Base {
		return arc.Base{
			Name: name,
			Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
				Nodes: graph.Nodes{{Key: "source"}, {Key: "sink"}},
				Edges: graph.Edges{{
					Key:    "edge",
					Source: ir.Handle{Node: "source", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "sink", Param: ir.DefaultInputParam},
				}},
				Inputs: map[string]msgpack.EncodedJSON{
					"source": {"type": "on", "channel": float64(source)},
					"sink":   {"type": "write", "channel": float64(sink)},
				},
			}}},
		}
	}
	retrieveArc := func(ctx context.Context, key arc.Key) arc.Arc {
		GinkgoHelper()
		var a arc.Arc
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&a).
			Exec(ctx, db)).To(Succeed())
		return a
	}
	lists := func(ctx context.Context, key arc.Key) func() [2][]channel.Key {
		return func() [2][]channel.Key {
			b := retrieveArc(ctx, key).Base()
			return [2][]channel.Key{b.Reads, b.Writes}
		}
	}
	var editor uint32 = 9000
	// overwrite replaces the text of the Arc with key by raw.
	overwrite := func(ctx context.Context, key arc.Key, raw string) {
		GinkgoHelper()
		src, ok := retrieveArc(ctx, key).Base().Source.Variant.(arc.TextSource)
		Expect(ok).To(BeTrue())
		editor++
		client := crdt.New(editor)
		client.Load(src.Text.Doc.Inserts, src.Text.Doc.Deletes)
		deletes := client.Delete(0, client.Len())
		inserts := client.Insert(0, raw)
		acts := make([]arc.Action, 0, len(deletes)+len(inserts))
		for _, op := range deletes {
			acts = append(
				acts,
				arc.NewDeleteCharAction(arc.DeleteCharPayload{ID: op.ID}),
			)
		}
		for _, op := range inserts {
			acts = append(acts, arc.NewInsertCharAction(arc.InsertCharPayload{
				ID: op.ID, Origin: op.Origin, Side: op.Side, Char: op.Char,
			}))
		}
		Expect(dispatch(ctx, key, "kb2", acts)).To(Succeed())
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		in = newChannel(ctx, "kb2_in")
		out = newChannel(ctx, "kb2_out")
		other = newChannel(ctx, "kb2_other")
	})

	It("Should name the task of a deployed graph as a use of the channels that its "+
		"nodes read and write", func(ctx SpecContext) {
		key := createArc(ctx, graphBase("kb2_graph", in.Key(), out.Key())).Base().Key
		tk := deploy(ctx, key)
		run(ctx, tk)
		drifted := gorp.NewTarget(arc.DriftTable, tk)
		Expect(uses(ctx, in)).To(ConsistOf(arcTarget(key), drifted))
		Expect(uses(ctx, out)).To(ConsistOf(arcTarget(key), drifted))
	})

	It("Should keep the task as a use of the channel that its running graph reads "+
		"after an edit moves the node to another channel", func(ctx SpecContext) {
		key := createArc(ctx, graphBase("kb2_graph_edit", in.Key(), out.Key())).
			Base().Key
		tk := deploy(ctx, key)
		run(ctx, tk)
		first := retrieveTask(ctx, db, tk).ConfigHash
		Expect(dispatch(ctx, key, "kb2", []arc.Action{
			arc.NewSetNodeInputsAction(arc.SetNodeInputsPayload{
				Key:    "source",
				Inputs: msgpack.EncodedJSON{"channel": float64(other.Key())},
			}),
		})).To(Succeed())
		// The resync of the edit gives the task a new config. The Driver still runs the
		// program that reads kb2_in.
		Eventually(func() string { return retrieveTask(ctx, db, tk).ConfigHash }).
			ShouldNot(Equal(first))
		Expect(uses(ctx, in)).To(ContainElement(gorp.NewTarget(arc.DriftTable, tk)))
	})

	It("Should hold the channels of the Arc's text after an edit and its resync "+
		"land while a Driver takes the older program", func(ctx SpecContext) {
		key := createArc(ctx, textBase("kb2_race", "kb2_in * 2.0 -> kb2_out")).
			Base().Key
		Eventually(lists(ctx, key)).Should(Equal(want(in, out)))
		racing := MustOpen(arc.OpenService(ctx, arc.ServiceConfig{
			DB:               db,
			Table:            arcTable,
			Channel:          channelSvc,
			Group:            groupSvc,
			Task:             taskSvc,
			MatchTasks:       arcTaskSvc.MatchArcs,
			Status:           statusSvc,
			ImEx:             imex.NewService(),
			Calculation:      calculationSvc,
			TaskSyncDebounce: 5 * telem.Millisecond,
			Compile: func(
				ctx context.Context,
				a arc.AutomationArc,
				root *symbol.Symbol,
				opts ...arclang.Option,
			) (arclang.Program, error) {
				var (
					prog arclang.Program
					err  error
				)
				switch src := a.Source.Variant.(type) {
				case arc.TextSource:
					prog, err = arclang.CompileText(
						ctx,
						src.Text.Materialize(),
						root,
						opts...,
					)
				case arc.GraphSource:
					prog, err = arclang.CompileGraph(ctx, src.Graph, root, opts...)
				}
				if ctx.Value(deployMarker{}) == nil {
					return prog, err
				}
				// A user edits the Arc after this compile read it, and the resync of
				// the edit stores its lists before the deploy records its own.
				overwrite(ctx, key, "kb2_other * 2.0 -> kb2_out")
				Eventually(lists(ctx, key)).Should(Equal(want(other, out)))
				Consistently(lists(ctx, key), 300*time.Millisecond).
					Should(Equal(want(other, out)))
				return prog, err
			},
		}))
		StartRun(racing.Run)
		deployCtx := context.WithValue(ctx, deployMarker{}, true)
		MustSucceed(racing.DeployProgram(deployCtx, key, testRack.Key))
		// The Arc's text reads kb2_other, and no compile of that text is pending.
		Consistently(lists(ctx, key), 500*time.Millisecond).
			Should(Equal(want(other, out)))
		Expect(uses(ctx, in)).ToNot(ContainElement(arcTarget(key)))
	})
})
