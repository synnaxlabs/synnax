// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package node_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

type mockNode struct {
	nextCalled int
}

func (m *mockNode) Next(node.Context) { m.nextCalled++ }

func (m *mockNode) IsOutputTruthy(int) bool { return false }

func (m *mockNode) Reset(node.Context) {}

type mockFactory struct {
	returnNode   node.Node
	returnError  error
	nodeType     string
	moduleName   string
	createCalled int
}

func (m *mockFactory) Create(cfg node.Config) (node.Node, error) {
	m.createCalled++
	if cfg.Node.Type != m.nodeType {
		return nil, query.ErrNotFound
	}
	if m.returnError != nil {
		return nil, m.returnError
	}
	return m.returnNode, nil
}

func (m *mockFactory) ModuleName() string { return m.moduleName }

type deprecatedFactory struct{ mockFactory }

func (d *deprecatedFactory) BareNames() []string { return []string{"interval"} }

func newTestConfig(ctx context.Context, nodeType string) node.Config {
	GinkgoHelper()
	g := graph.Graph{
		Nodes:     []graph.Node{{Key: "n1"}},
		Inputs:    map[string]msgpack.EncodedJSON{"n1": {"type": nodeType}},
		Functions: []ir.Function{{Key: nodeType}},
	}
	analyzed, diagnostics := graph.Analyze(ctx, g, symbol.NewRoot(nil, nil))
	Expect(diagnostics).To(HaveNoDiagnostics())
	s := MustSucceed(node.New(analyzed))
	return node.Config{
		Node:  ir.Node{Type: nodeType},
		State: s.Node("n1"),
	}
}

var _ = Describe("Node", func() {
	Describe("CompoundFactory", func() {
		It("Should try factories in order", func(ctx SpecContext) {
			factory1 := &mockFactory{nodeType: "type1"}
			factory2 := &mockFactory{nodeType: "type2", returnNode: &mockNode{}}
			factory3 := &mockFactory{nodeType: "type3"}
			compound := node.CompoundFactory{factory1, factory2, factory3}
			n := MustSucceed(compound.Create(newTestConfig(ctx, "type2")))
			Expect(n).ToNot(BeNil())
			Expect(factory1.createCalled).To(Equal(1))
			Expect(factory2.createCalled).To(Equal(1))
			Expect(factory3.createCalled).To(Equal(0))
		})

		It("Should return NotFound when no factory matches", func(ctx SpecContext) {
			factory1 := &mockFactory{nodeType: "type1"}
			factory2 := &mockFactory{nodeType: "type2"}
			compound := node.CompoundFactory{factory1, factory2}
			Expect(
				compound.Create(newTestConfig(ctx, "unknown")),
			).Error().
				To(MatchError(query.ErrNotFound))
			Expect(factory1.createCalled).To(Equal(1))
			Expect(factory2.createCalled).To(Equal(1))
		})

		It("Should stop on first non-NotFound error", func(ctx SpecContext) {
			expectedErr := errors.New("factory error")
			factory1 := &mockFactory{nodeType: "type1"}
			factory2 := &mockFactory{nodeType: "type2", returnError: expectedErr}
			factory3 := &mockFactory{nodeType: "type3"}
			compound := node.CompoundFactory{factory1, factory2, factory3}
			Expect(
				compound.Create(newTestConfig(ctx, "type2")),
			).Error().
				To(MatchError(expectedErr))
			Expect(factory1.createCalled).To(Equal(1))
			Expect(factory2.createCalled).To(Equal(1))
			Expect(factory3.createCalled).To(Equal(0))
		})

		It("Should handle empty factory list", func(ctx SpecContext) {
			compound := node.CompoundFactory{}
			Expect(
				compound.Create(newTestConfig(ctx, "test")),
			).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should handle single factory", func(ctx SpecContext) {
			factory := &mockFactory{nodeType: "test", returnNode: &mockNode{}}
			compound := node.CompoundFactory{factory}
			n := MustSucceed(compound.Create(newTestConfig(ctx, "test")))
			Expect(n).ToNot(BeNil())
			Expect(factory.createCalled).To(Equal(1))
		})

		It("Should try all factories when all return NotFound", func(ctx SpecContext) {
			factory1 := &mockFactory{nodeType: "type1"}
			factory2 := &mockFactory{nodeType: "type2"}
			factory3 := &mockFactory{nodeType: "type3"}
			compound := node.CompoundFactory{factory1, factory2, factory3}
			Expect(
				compound.Create(newTestConfig(ctx, "unknown")),
			).Error().
				To(MatchError(query.ErrNotFound))
			Expect(factory1.createCalled).To(Equal(1))
			Expect(factory2.createCalled).To(Equal(1))
			Expect(factory3.createCalled).To(Equal(1))
		})

		It("Should return first successful match", func(ctx SpecContext) {
			expectedNode := &mockNode{}
			factory1 := &mockFactory{nodeType: "type1"}
			factory2 := &mockFactory{nodeType: "test", returnNode: expectedNode}
			factory3 := &mockFactory{nodeType: "test", returnNode: &mockNode{}}
			compound := node.CompoundFactory{factory1, factory2, factory3}
			n := MustSucceed(compound.Create(newTestConfig(ctx, "test")))
			Expect(n).To(Equal(expectedNode))
			Expect(factory3.createCalled).To(Equal(0))
		})

		It(
			"Should strip module prefix from qualified node type",
			func(ctx SpecContext) {
				factory := &mockFactory{
					nodeType:   "interval",
					moduleName: "time",
					returnNode: &mockNode{},
				}
				compound := node.CompoundFactory{factory}
				n := MustSucceed(
					compound.Create(newTestConfig(ctx, "time.interval")),
				)
				Expect(n).ToNot(BeNil())
				Expect(factory.createCalled).To(Equal(1))
			},
		)

		It(
			"Should match a program function by its full type before splitting",
			func(ctx SpecContext) {
				fnNode := &mockNode{}
				host := &mockFactory{nodeType: "f", returnNode: &mockNode{}}
				program := &mockFactory{nodeType: "lib.m.f", returnNode: fnNode}
				compound := node.CompoundFactory{host, program}
				n := MustSucceed(compound.Create(newTestConfig(ctx, "lib.m.f")))
				Expect(n).To(Equal(fnNode))
				Expect(host.createCalled).To(Equal(1))
			},
		)

		It(
			"Should not split the module prefix after a program function fails",
			func(ctx SpecContext) {
				expectedErr := errors.New("factory error")
				program := &mockFactory{nodeType: "lib.m.f", returnError: expectedErr}
				host := &mockFactory{nodeType: "f", returnNode: &mockNode{}}
				compound := node.CompoundFactory{program, host}
				Expect(
					compound.Create(newTestConfig(ctx, "lib.m.f")),
				).Error().
					To(MatchError(expectedErr))
				Expect(host.createCalled).To(Equal(0))
			},
		)

		DescribeTable(
			"Should run a node with a referenced argument",
			func(sourceType string, runsWithNoValue bool) {
				state := MustSucceed(node.New(ir.IR{Nodes: ir.Nodes{
					{
						Key:  "source",
						Type: sourceType,
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
					},
					{
						Key:  "call",
						Type: "f",
						Inputs: types.Params{{
							Name:  "count",
							Type:  types.VarRef(types.I32(), "source"),
							Value: int32(0),
						}},
					},
				}}))
				inner := &mockNode{}
				compound := node.CompoundFactory{
					&mockFactory{nodeType: "f", returnNode: inner},
				}
				n := MustSucceed(compound.Create(node.Config{
					Node:  ir.Node{Key: "call", Type: "f"},
					State: state.Node("call"),
				}))
				n.Next(node.Context{})
				Expect(inner.nextCalled == 1).To(Equal(runsWithNoValue))
				*state.Node("source").Output(0) = telem.NewSeriesV[int32](5)
				before := inner.nextCalled
				n.Next(node.Context{})
				Expect(inner.nextCalled).To(Equal(before + 1))
			},
			Entry("only when a computed argument has a value", "expression", false),
			Entry("also when a variable has no value", "variable", true),
			Entry(
				"also when a stateful variable has no value", "stateful_variable", true,
			),
		)

		It("Should leave bare node types unchanged", func(ctx SpecContext) {
			factory := &mockFactory{nodeType: "set_authority", returnNode: &mockNode{}}
			compound := node.CompoundFactory{factory}
			n := MustSucceed(compound.Create(newTestConfig(ctx, "set_authority")))
			Expect(n).ToNot(BeNil())
			Expect(factory.createCalled).To(Equal(1))
		})

		It(
			"Should route qualified types to the correct module when member names collide",
			func(ctx SpecContext) {
				controlNode := &mockNode{}
				statusNode := &mockNode{}
				controlFactory := &mockFactory{
					nodeType:   "set",
					moduleName: "control",
					returnNode: controlNode,
				}
				statusFactory := &mockFactory{
					nodeType:   "set",
					moduleName: "status",
					returnNode: statusNode,
				}
				compound := node.CompoundFactory{statusFactory, controlFactory}

				n := MustSucceed(
					compound.Create(newTestConfig(ctx, "control.set")),
				)
				Expect(n).To(Equal(controlNode))
				Expect(controlFactory.createCalled).To(Equal(1))
				Expect(statusFactory.createCalled).To(Equal(0))
			},
		)

		DescribeTable(
			"Should give a qualified member only to its module",
			func(ctx SpecContext, moduleFirst bool) {
				moduleNode := &mockNode{}
				program := &mockFactory{nodeType: "set", returnNode: &mockNode{}}
				status := &mockFactory{
					nodeType:   "set",
					moduleName: "status",
					returnNode: moduleNode,
				}
				compound := node.CompoundFactory{program, status}
				if moduleFirst {
					compound = node.CompoundFactory{status, program}
				}
				n := MustSucceed(compound.Create(newTestConfig(ctx, "status.set")))
				Expect(n).To(BeIdenticalTo(moduleNode))
			},
			Entry("with the module last", false),
			Entry("with the module first", true),
		)

		DescribeTable(
			"Should give a bare type only to factories without a module",
			func(ctx SpecContext, moduleFirst bool) {
				programNode := &mockNode{}
				program := &mockFactory{nodeType: "set", returnNode: programNode}
				status := &mockFactory{
					nodeType:   "set",
					moduleName: "status",
					returnNode: &mockNode{},
				}
				compound := node.CompoundFactory{program, status}
				if moduleFirst {
					compound = node.CompoundFactory{status, program}
				}
				n := MustSucceed(compound.Create(newTestConfig(ctx, "set")))
				Expect(n).To(BeIdenticalTo(programNode))
				Expect(status.createCalled).To(Equal(0))
			},
			Entry("with the module last", false),
			Entry("with the module first", true),
		)

		It(
			"Should not find a qualified member of a module with no factory",
			func(ctx SpecContext) {
				program := &mockFactory{nodeType: "set", returnNode: &mockNode{}}
				compound := node.CompoundFactory{program}
				Expect(
					compound.Create(newTestConfig(ctx, "status.set")),
				).Error().
					To(MatchError(query.ErrNotFound))
			},
		)

		It("Should give a listed bare name to its module", func(ctx SpecContext) {
			moduleNode := &mockNode{}
			time := &deprecatedFactory{mockFactory{
				nodeType:   "interval",
				moduleName: "time",
				returnNode: moduleNode,
			}}
			compound := node.CompoundFactory{time}
			n := MustSucceed(compound.Create(newTestConfig(ctx, "interval")))
			Expect(n).To(BeIdenticalTo(moduleNode))
		})

		DescribeTable(
			"Should prefer a factory without a module over a listed bare name",
			func(ctx SpecContext, moduleFirst bool) {
				programNode := &mockNode{}
				program := &mockFactory{nodeType: "interval", returnNode: programNode}
				time := &deprecatedFactory{mockFactory{
					nodeType:   "interval",
					moduleName: "time",
					returnNode: &mockNode{},
				}}
				compound := node.CompoundFactory{program, time}
				if moduleFirst {
					compound = node.CompoundFactory{time, program}
				}
				n := MustSucceed(compound.Create(newTestConfig(ctx, "interval")))
				Expect(n).To(BeIdenticalTo(programNode))
			},
			Entry("with the module last", false),
			Entry("with the module first", true),
		)

		It(
			"Should not give a module a bare name it does not list",
			func(ctx SpecContext) {
				time := &deprecatedFactory{mockFactory{
					nodeType:   "format",
					moduleName: "time",
					returnNode: &mockNode{},
				}}
				compound := node.CompoundFactory{time}
				Expect(
					compound.Create(newTestConfig(ctx, "format")),
				).Error().
					To(MatchError(query.ErrNotFound))
				Expect(time.createCalled).To(Equal(0))
			},
		)
	})

	Describe("Config", func() {
		It("Should hold node configuration", func(ctx SpecContext) {
			irNode := ir.Node{Key: "test", Type: "constant"}
			g := graph.Graph{
				Nodes: []graph.Node{{Key: "test"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"test": {"type": "constant"},
				},
				Functions: []ir.Function{{Key: "constant"}},
			}
			analyzed, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			cfg := node.Config{
				Node:  irNode,
				State: MustSucceed(node.New(analyzed)).Node("test"),
			}
			Expect(cfg.Node.Key).To(Equal("test"))
			Expect(cfg.Node.Type).To(Equal("constant"))
			Expect(cfg.State).ToNot(BeNil())
		})
	})
})
