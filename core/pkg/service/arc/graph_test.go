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
	"io"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
)

var errRead = errors.New("read failed")

// unreadableTx fails each read after the first left reads.
type unreadableTx struct {
	gorp.Tx
	left int
}

func (t *unreadableTx) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	if t.left--; t.left < 0 {
		return nil, nil, errRead
	}
	return t.Tx.Get(key, opts...)
}

func (t *unreadableTx) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if t.left--; t.left < 0 {
		return nil, errRead
	}
	return t.Tx.OpenIterator(opts)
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
		Expect(a.Base().Reads).To(Equal([]channel.Key{src.Key()}))
		Expect(a.Base().Writes).To(Equal([]channel.Key{dst.Key()}))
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

	DescribeTable("Should not change a graph that no text replaces",
		func(ctx SpecContext, g graph.Graph, problem string, compiles bool) {
			a := heldGraph(g)
			err := convert(ctx, &a)
			Expect(err).To(SatisfyAll(
				MatchError(graph.ErrNoText), MatchError(ContainSubstring(problem)),
			))
			Expect(errors.Is(err, arc.ErrGraphCompile)).To(Equal(!compiles))
			Expect(a).To(Equal(heldGraph(g)))
		},
		Entry("with a node that no edge feeds",
			graph.Graph{
				Nodes:  graph.Nodes{{Key: "a"}},
				Inputs: map[string]msgpack.EncodedJSON{"a": {"type": "select"}},
			}, "missing required input", false),
		Entry("with a write that no edge feeds, which a text would leave out",
			graph.Graph{
				Nodes: graph.Nodes{{Key: "a"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"a": {"type": "write", "channel": float64(1 << 30)},
				},
			}, "the graph does not compile", false),
		Entry("with a channel that does not exist",
			graph.Graph{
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
			}, "the graph does not compile", false),
	)

	It("Should not change a graph that compares two channels", func(ctx SpecContext) {
		channels := make([]float64, 2)
		for i := range channels {
			ch := createIn(ctx, "", channeltestutil.UniqueChannelName())
			channels[i] = float64(ch.Key())
		}
		edge := func(from, to, param string) graph.Edge {
			return graph.Edge{
				Key:    from,
				Source: ir.Handle{Node: from, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: to, Param: param},
				Kind:   ir.EdgeKindContinuous,
			}
		}
		a := heldGraph(graph.Graph{
			Nodes: graph.Nodes{{Key: "a"}, {Key: "b"}, {Key: "ge"}, {Key: "s"}},
			Edges: graph.Edges{
				edge("a", "ge", ir.LHSInputParam), edge("b", "ge", ir.RHSInputParam),
				edge("ge", "s", ir.DefaultInputParam),
			},
			Inputs: map[string]msgpack.EncodedJSON{
				"a":  {"type": "on", "channel": channels[0]},
				"b":  {"type": "on", "channel": channels[1]},
				"ge": {"type": "ge"},
				"s": {
					"type": "status.set", "key_or_name": "alarm", "variant": "error",
					"message": "Pressure high",
				},
			},
		})
		err := convert(ctx, &a)
		Expect(err).To(MatchError(ContainSubstring("edges feed 2 params of node ge")))
		Expect(err).ToNot(MatchError(arc.ErrGraphCompile))
		Expect(a.Base().Source.Variant).To(BeAssignableToTypeOf(arc.GraphSource{}))
	})

	// functionGraph returns a graph that compares the output of a function with body
	// and the channel ch.
	functionGraph := func(body string, ch channel.Channel) graph.Graph {
		edge := func(from, to, param string) graph.Edge {
			return graph.Edge{
				Key:    from,
				Source: ir.Handle{Node: from, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: to, Param: param},
				Kind:   ir.EdgeKindContinuous,
			}
		}
		return graph.Graph{
			Functions: ir.Functions{{
				Key: "f",
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.F32()},
				},
				Body: ir.Body{Raw: body},
			}},
			Nodes: graph.Nodes{{Key: "a"}, {Key: "b"}, {Key: "ge"}, {Key: "s"}},
			Edges: graph.Edges{
				edge("a", "ge", ir.LHSInputParam), edge("b", "ge", ir.RHSInputParam),
				edge("ge", "s", ir.DefaultInputParam),
			},
			Inputs: map[string]msgpack.EncodedJSON{
				"a":  {"type": "f"},
				"b":  {"type": "on", "channel": float64(ch.Key())},
				"ge": {"type": "ge"},
				"s": {
					"type": "status.set", "key_or_name": "alarm", "variant": "error",
					"message": "Pressure high",
				},
			},
		}
	}

	It("Should not change the functions of a graph that compiles", func(
		ctx SpecContext,
	) {
		ch := createIn(ctx, "", channeltestutil.UniqueChannelName())
		body := "{ return " + ch.Name + " }"
		a := heldGraph(functionGraph(body, ch))
		err := convert(ctx, &a)
		Expect(err).To(MatchError(ContainSubstring("edges feed 2 params of node ge")))
		Expect(err).ToNot(MatchError(arc.ErrGraphCompile))
		Expect(a).To(Equal(heldGraph(functionGraph(body, ch))))
	})

	It("Should name no channel that the graph does not use", func(ctx SpecContext) {
		ch := createIn(ctx, "", channeltestutil.UniqueChannelName())
		folder := channeltestutil.UniqueChannelName()
		other := createIn(ctx, folder, channeltestutil.UniqueChannelName())
		a := heldGraph(functionGraph("{ return "+other.Name+" }", ch))
		Expect(convert(ctx, &a)).To(SatisfyAll(
			MatchError(arc.ErrGraphCompile), storedHint(other.Name, folder),
		))
	})

	It("Should not change a graph whose text does not compile", func(
		ctx SpecContext,
	) {
		ch := createIn(ctx, "", channeltestutil.UniqueChannelName())
		g := graph.Graph{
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
		}
		a := heldGraph(g)
		err := convert(ctx, &a)
		Expect(err).To(SatisfyAll(
			MatchError(graph.ErrNoText),
			MatchError(ContainSubstring("its text does not compile")),
		))
		Expect(err).ToNot(MatchError(arc.ErrGraphCompile))
		Expect(a).To(Equal(heldGraph(g)))
	})

	It("Should keep the graph and return the error when any of its reads fails",
		func(ctx SpecContext) {
			src := createIn(ctx, "", channeltestutil.UniqueChannelName())
			dst := createIn(ctx, "", channeltestutil.UniqueChannelName())
			g := graph.Graph{
				Functions: ir.Functions{{
					Key: "f",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.F32()},
					},
					Body: ir.Body{Raw: "{ return " + src.Name + " }"},
				}},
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
			}
			convertAfter := func(a *arc.Arc, reads int) (left int, err error) {
				err = db.WithTx(ctx, func(tx gorp.Tx) error {
					failing := &unreadableTx{Tx: tx, left: reads}
					defer func() { left = failing.left }()
					return svc.ConvertGraph(ctx, failing, a)
				})
				return left, err
			}
			a := heldGraph(g)
			const enough = 1000
			reads := enough - MustSucceed(convertAfter(&a, enough))
			Expect(rawOf(a)).ToNot(BeEmpty())
			Expect(reads).To(BeNumerically(">", 0))
			for n := range reads {
				a = heldGraph(g)
				_, err := convertAfter(&a, n)
				Expect(err).To(MatchError(errRead), "read %d of %d", n+1, reads)
				Expect(a).To(Equal(heldGraph(g)))
			}
		})
})
