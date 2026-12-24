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
	"encoding/json"
	"io"
	"math"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/spatial"
)

var errRead = errors.New("read failed")

// unreadableTx fails each read.
type unreadableTx struct{ gorp.Tx }

func (unreadableTx) Get([]byte, ...any) ([]byte, io.Closer, error) {
	return nil, nil, errRead
}

func (unreadableTx) OpenIterator(kv.IteratorOptions) (kv.Iterator, error) {
	return nil, errRead
}

// heldGraph returns an Arc that holds g.
func heldGraph(g graph.Graph) arc.Arc {
	return arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
		Name:   "graph",
		Source: arc.Source{Variant: arc.GraphSource{Graph: g}},
	}}}
}

// rawOf returns the text that a holds.
func rawOf(a arc.Arc) string {
	GinkgoHelper()
	src, ok := a.Base().Source.Variant.(arc.TextSource)
	Expect(ok).To(BeTrue())
	return src.Text.Materialize().Raw
}

var _ = Describe("ConvertGraph", func() {
	convert := func(ctx SpecContext, a *arc.Arc) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ConvertGraph(ctx, tx, a)
		})
	}

	It("Should not change an Arc that holds text", func(ctx SpecContext) {
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Source: arc.Source{Variant: arc.TextSource{}},
		}}}
		Expect(convert(ctx, &a)).To(Succeed())
		Expect(a.Base().Source.Variant).To(Equal(arc.TextSource{}))
	})

	It("Should write the path of a channel in a folder", func(ctx SpecContext) {
		folder := channeltestutil.UniqueChannelName()
		src := createIn(ctx, folder, channeltestutil.UniqueChannelName())
		dst := createIn(ctx, "", channeltestutil.UniqueChannelName())
		a := heldGraph(graph.Graph{
			Nodes: graph.Nodes{{Key: "a"}, {Key: "b"}},
			Edges: graph.Edges{{
				Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "b", Param: ir.DefaultInputParam},
				Kind:   ir.EdgeKindContinuous,
			}},
			Inputs: map[string]msgpack.EncodedJSON{
				"a": {"type": "on", "channel": float64(src.Key())},
				"b": {"type": "write", "channel": float64(dst.Key())},
			},
		})
		Expect(convert(ctx, &a)).To(Succeed())
		Expect(rawOf(a)).To(Equal(folder + "." + src.Name + " -> " + dst.Name + "\n"))
	})

	It("Should write a comparison with a wired constant that sets a status",
		func(ctx SpecContext) {
			ch := createIn(ctx, "", channeltestutil.UniqueChannelName())
			a := heldGraph(graph.Graph{
				Nodes: graph.Nodes{{Key: "p"}, {Key: "c"}, {Key: "gt"}, {Key: "s"}},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "p", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "gt", Param: "a"},
						Kind:   ir.EdgeKindContinuous,
					},
					{
						Source: ir.Handle{Node: "c", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "gt", Param: "b"},
						Kind:   ir.EdgeKindContinuous,
					},
					{
						Source: ir.Handle{Node: "gt", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "s", Param: ir.DefaultInputParam},
						Kind:   ir.EdgeKindContinuous,
					},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"p":  {"type": "on", "channel": float64(ch.Key())},
					"c":  {"type": "constant", "value": float64(500)},
					"gt": {"type": "gt"},
					"s": {
						"type":        "status.set",
						"key_or_name": "alarm",
						"variant":     "error",
						"message":     "Pressure high",
					},
				},
			})
			Expect(convert(ctx, &a)).To(Succeed())
			Expect(rawOf(a)).To(Equal("import ( status )\n\n" + ch.Name +
				" -> gt(b=500) -> status.set(" +
				`key_or_name="alarm", message="Pressure high", variant="error")` + "\n"))
		})

	It("Should write a float that JSON cannot hold as text in the comment",
		func(ctx SpecContext) {
			a := heldGraph(graph.Graph{
				Nodes: graph.Nodes{{
					Key:      "a",
					Position: spatial.XY{X: math.Inf(1), Y: math.NaN()},
				}},
				Inputs: map[string]msgpack.EncodedJSON{
					"a": {"type": "select", "bound": math.Inf(-1)},
				},
			})
			Expect(convert(ctx, &a)).To(MatchError(graph.ErrNoText))
			Expect(rawOf(a)).To(SatisfyAll(
				ContainSubstring(`"x": "Infinity"`),
				ContainSubstring(`"y": "NaN"`),
				ContainSubstring(`"bound": "-Infinity"`),
			))
		})

	It("Should return an error for a graph with no text form that JSON cannot hold",
		func(ctx SpecContext) {
			a := heldGraph(graph.Graph{
				Nodes: graph.Nodes{{Key: "a"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"a": {"type": "select", "bound": make(chan int)},
				},
			})
			Expect(convert(ctx, &a)).To(MatchError(ContainSubstring("chan int")))
			Expect(a.Base().Source.Variant).To(BeAssignableToTypeOf(arc.GraphSource{}))
		})

	It("Should keep a graph that reads a channel that does not exist as a comment",
		func(ctx SpecContext) {
			a := heldGraph(graph.Graph{
				Nodes: graph.Nodes{{Key: "a"}, {Key: "b"}},
				Edges: graph.Edges{{
					Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "b", Param: ir.DefaultInputParam},
					Kind:   ir.EdgeKindContinuous,
				}},
				Inputs: map[string]msgpack.EncodedJSON{
					"a": {"type": "on", "channel": float64(1 << 30)},
					"b": {"type": "write", "channel": float64(1<<30 + 1)},
				},
			})
			Expect(convert(ctx, &a)).To(MatchError(graph.ErrNoText))
			Expect(rawOf(a)).To(HavePrefix("// This Arc was a graph"))
		})

	It("Should keep the graph and return the error when storage fails",
		func(ctx SpecContext) {
			ch := createIn(ctx, "", channeltestutil.UniqueChannelName())
			a := heldGraph(graph.Graph{
				Nodes: graph.Nodes{{Key: "a"}, {Key: "b"}},
				Edges: graph.Edges{{
					Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "b", Param: ir.DefaultInputParam},
					Kind:   ir.EdgeKindContinuous,
				}},
				Inputs: map[string]msgpack.EncodedJSON{
					"a": {"type": "on", "channel": float64(ch.Key())},
					"b": {"type": "write", "channel": float64(ch.Key())},
				},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ConvertGraph(ctx, unreadableTx{Tx: tx}, &a)
			})).To(MatchError(errRead))
			Expect(a.Base().Source.Variant).To(BeAssignableToTypeOf(arc.GraphSource{}))
		})

	It("Should keep a graph with no text form as a comment", func(ctx SpecContext) {
		g := graph.Graph{
			Functions: ir.Functions{{
				Key:  "f",
				Body: ir.Body{Raw: "{ return 1 < 2 && 3 > 2 }"},
			}},
			Nodes:  graph.Nodes{{Key: "a"}},
			Inputs: map[string]msgpack.EncodedJSON{"a": {"type": "select"}},
		}
		a := heldGraph(g)
		Expect(convert(ctx, &a)).To(MatchError(graph.ErrNoText))
		raw := rawOf(a)
		Expect(raw).To(ContainSubstring("{ return 1 < 2 && 3 > 2 }"))
		lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
		Expect(lines[0]).To(HavePrefix("// This Arc was a graph"))
		var kept graph.Graph
		Expect(json.Unmarshal([]byte(strings.Join(lo.Map(
			lines[1:],
			func(l string, _ int) string { return strings.TrimPrefix(l, "// ") },
		), "\n")), &kept)).To(Succeed())
		Expect(kept.Functions[0].Body.Raw).To(Equal(g.Functions[0].Body.Raw))
		Expect(kept.Inputs).To(HaveKey("a"))
	})
})
