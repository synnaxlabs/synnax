// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stratifier_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/stratifier"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
)

// edge builds a continuous dataflow edge between two node keys on default
// parameters.
func edge(src, tgt string) ir.Edge {
	return ir.Edge{
		Source: ir.Handle{Node: src, Param: ir.DefaultOutputParam},
		Target: ir.Handle{Node: tgt, Param: ir.DefaultInputParam},
		Kind:   ir.EdgeKindContinuous,
	}
}

// programOf constructs a minimal IR whose root scope is parallel+always-live
// with all given members in a single catch-all stratum — the shape the
// analyzer emits before stratification. edges becomes IR.Edges.
func programOf(members []ir.Member, edges []ir.Edge) ir.IR {
	nodes := make([]ir.Node, 0)
	collectNodes(members, &nodes)
	root := ir.Scope{
		Mode:     ir.ScopeModeParallel,
		Liveness: ir.LivenessAlways,
	}
	if len(members) > 0 {
		root.Strata = []ir.Members{members}
	}
	return ir.IR{Nodes: nodes, Edges: edges, Root: root}
}

// collectNodes synthesizes a minimal ir.Node for every leaf-node member
// reachable through the given members. Stratification doesn't care about
// node Type or params, only keys.
func collectNodes(members []ir.Member, out *[]ir.Node) {
	for _, m := range members {
		if m.NodeKey != nil {
			*out = append(*out, ir.Node{Key: *m.NodeKey})
			continue
		}
		if m.Scope != nil {
			for _, stratum := range m.Scope.Strata {
				collectNodes(stratum, out)
			}
			collectNodes(m.Scope.Steps, out)
		}
	}
}

// run stratifies prog and returns the resulting root scope. Fails the spec
// on any diagnostic. The program is mutated in place; the returned value is
// prog.Root after stratification.
func run(prog ir.IR) ir.Scope {
	diag := &diagnostics.Diagnostics{}
	diag = stratifier.Stratify(&prog, diag)
	ExpectWithOffset(1, diag).To(HaveNoDiagnostics())
	return prog.Root
}

// stratumOf returns the stratum index of a member identified by its key
// within the given scope's Strata, or -1 if not present.
func stratumOf(s ir.Scope, key string) int {
	for i, stratum := range s.Strata {
		for _, m := range stratum {
			if m.Key() == key {
				return i
			}
		}
	}
	return -1
}

// totalMembers counts the number of members across all strata of the scope.
func totalMembers(s ir.Scope) int {
	var count int
	for _, stratum := range s.Strata {
		count += len(stratum)
	}
	return count
}

var _ = Describe("Stratify", func() {
	Describe("Empty input", func() {
		It("Should return a zero scope when the root is empty", func() {
			prog := ir.IR{}
			root := run(prog)
			Expect(root.IsZero()).To(BeTrue())
		})

		It("Should panic when a non-empty scope has no mode", func() {
			prog := ir.IR{Root: ir.Scope{Key: "main"}}
			Expect(func() {
				Expect(
					stratifier.Stratify(&prog, &diagnostics.Diagnostics{}),
				).To(BeNil())
			}).To(
				PanicWith("scope main has no mode"),
			)
		})

		It("Should preserve a parallel scope with no members", func() {
			root := run(programOf(nil, nil))
			Expect(root.Mode).To(Equal(ir.ScopeModeParallel))
			Expect(root.Strata).To(BeEmpty())
		})
	})

	Describe("Flat parallel scope", func() {
		It("Should place a single source node in phase 0", func() {
			root := run(programOf([]ir.Member{{NodeKey: new("source")}}, nil))
			Expect(totalMembers(root)).To(Equal(1))
			Expect(stratumOf(root, "source")).To(Equal(0))
		})

		It(
			"Should keep independent sources in phase 0 together",
			func() {
				root := run(programOf(
					[]ir.Member{
						{NodeKey: new("a")},
						{NodeKey: new("b")},
						{NodeKey: new("c")},
					},
					nil,
				))
				Expect(root.Strata).To(HaveLen(1))
				Expect(root.Strata[0]).To(HaveLen(3))
			},
		)

		It("Should chain two dependent nodes across phases", func() {
			root := run(programOf(
				[]ir.Member{{NodeKey: new("sensor")}, {NodeKey: new("process")}},
				[]ir.Edge{edge("sensor", "process")},
			))
			Expect(stratumOf(root, "sensor")).To(Equal(0))
			Expect(stratumOf(root, "process")).To(Equal(1))
		})

		It(
			"Should respect the longest path through a three-link chain",
			func() {
				root := run(programOf(
					[]ir.Member{
						{NodeKey: new("a")},
						{NodeKey: new("b")},
						{NodeKey: new("c")},
						{NodeKey: new("d")},
					},
					[]ir.Edge{edge("a", "b"), edge("b", "c"), edge("c", "d")},
				))
				Expect(stratumOf(root, "a")).To(Equal(0))
				Expect(stratumOf(root, "b")).To(Equal(1))
				Expect(stratumOf(root, "c")).To(Equal(2))
				Expect(stratumOf(root, "d")).To(Equal(3))
			},
		)

		It(
			"Should fan out from a single source into sibling phase-1 members",
			func() {
				root := run(programOf(
					[]ir.Member{
						{NodeKey: new("src")},
						{NodeKey: new("a")},
						{NodeKey: new("b")},
					},
					[]ir.Edge{edge("src", "a"), edge("src", "b")},
				))
				Expect(stratumOf(root, "src")).To(Equal(0))
				Expect(stratumOf(root, "a")).To(Equal(1))
				Expect(stratumOf(root, "b")).To(Equal(1))
				Expect(root.Strata[1]).To(HaveLen(2))
			},
		)

		It("Should use the longest path in a diamond graph", func() {
			// a -> b -> d and a -> c -> d: both paths have length 2, so d
			// lands in phase 2 regardless of how the algorithm schedules the
			// middle hops.
			root := run(programOf(
				[]ir.Member{
					{NodeKey: new("a")},
					{NodeKey: new("b")},
					{NodeKey: new("c")},
					{NodeKey: new("d")},
				},
				[]ir.Edge{
					edge("a", "b"),
					edge("a", "c"),
					edge("b", "d"),
					edge("c", "d"),
				},
			))
			Expect(stratumOf(root, "a")).To(Equal(0))
			Expect(stratumOf(root, "b")).To(Equal(1))
			Expect(stratumOf(root, "c")).To(Equal(1))
			Expect(stratumOf(root, "d")).To(Equal(2))
		})

		It("Should push late joins to the deeper phase", func() {
			// a -> c; b -> c; c depends on both, lands after the deeper of
			// the two sources (both at phase 0).
			root := run(programOf(
				[]ir.Member{
					{NodeKey: new("a")},
					{NodeKey: new("b")},
					{NodeKey: new("c")},
				},
				[]ir.Edge{edge("a", "c"), edge("b", "c")},
			))
			Expect(stratumOf(root, "c")).To(Equal(1))
		})

		It(
			"Should ignore dataflow edges whose endpoints fall outside the scope",
			func() {
				// Edges reference nodes not in the scope; they must not force
				// any reordering.
				root := run(programOf(
					[]ir.Member{{NodeKey: new("a")}, {NodeKey: new("b")}},
					[]ir.Edge{edge("ghost", "a"), edge("b", "phantom")},
				))
				Expect(root.Strata).To(HaveLen(1))
				Expect(root.Strata[0]).To(HaveLen(2))
			},
		)
	})

	Describe("Cycle detection", func() {
		It("Should report a cycle between two members", func() {
			prog := programOf(
				[]ir.Member{{NodeKey: new("a")}, {NodeKey: new("b")}},
				[]ir.Edge{edge("a", "b"), edge("b", "a")},
			)
			diag := &diagnostics.Diagnostics{}
			diag = stratifier.Stratify(&prog, diag)
			Expect(diag.Ok()).To(BeFalse())
			Expect(
				diag.String(),
			).To(ContainSubstring("[E5014]: flow loop: cycle detected"))
		})

		It("Should report a cycle across three members", func() {
			prog := programOf(
				[]ir.Member{
					{NodeKey: new("a")},
					{NodeKey: new("b")},
					{NodeKey: new("c")},
				},
				[]ir.Edge{edge("a", "b"), edge("b", "c"), edge("c", "a")},
			)
			diag := &diagnostics.Diagnostics{}
			diag = stratifier.Stratify(&prog, diag)
			Expect(diag.Ok()).To(BeFalse())
			Expect(
				diag.String(),
			).To(ContainSubstring("[E5014]: flow loop: cycle detected"))
		})
	})

	Describe("Nested scopes", func() {
		It(
			"Should treat a nested scope as atomic when phasing its parent",
			func() {
				// sensor -> gated_stage (containing inner nodes). The stage sits
				// atomically in phase 1 of the root scope.
				stage := ir.Scope{
					Key:      "gated_stage",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Strata: []ir.Members{{
						ir.Member{NodeKey: new("inner_a")},
						ir.Member{NodeKey: new("inner_b")},
					}},
				}
				root := run(programOf(
					[]ir.Member{{NodeKey: new("sensor")}, {Scope: new(stage)}},
					[]ir.Edge{edge("sensor", "inner_a")},
				))
				Expect(stratumOf(root, "sensor")).To(Equal(0))
				Expect(stratumOf(root, "gated_stage")).To(Equal(1))
			},
		)

		It(
			"Should re-phase a nested parallel scope's members independently",
			func() {
				// Inner stage has two dependent nodes; the parent can't see the
				// inner dependency, but the stratifier recurses.
				inner := ir.Scope{
					Key:      "stage",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Strata: []ir.Members{{
						ir.Member{NodeKey: new("a")},
						ir.Member{NodeKey: new("b")},
					}},
				}
				prog := programOf(
					[]ir.Member{{Scope: new(inner)}},
					[]ir.Edge{edge("a", "b")},
				)
				root := run(prog)
				stage := root.Strata[0][0].Scope
				Expect(stage).ToNot(BeNil())
				Expect(stratumOf(*stage, "a")).To(Equal(0))
				Expect(stratumOf(*stage, "b")).To(Equal(1))
			},
		)

		It(
			"Should leave sequential scopes' member order untouched",
			func() {
				// Sequential scopes are ordered by source position, not by
				// dataflow. The stratifier must not reorder their Members.
				seq := ir.Scope{
					Key:      "seq",
					Mode:     ir.ScopeModeSequential,
					Liveness: ir.LivenessGated,
					Steps: ir.Members{
						ir.Member{NodeKey: new("step_0")},
						ir.Member{NodeKey: new("step_1")},
						ir.Member{NodeKey: new("step_2")},
					},
				}
				prog := programOf(
					[]ir.Member{{Scope: new(seq)}},
					// Edges in reverse order; if stratifier naively tried to
					// re-phase sequential scopes it would violate source order.
					[]ir.Edge{edge("step_2", "step_0"), edge("step_1", "step_0")},
				)
				root := run(prog)
				seqOut := root.Strata[0][0].Scope
				Expect(seqOut).ToNot(BeNil())
				Expect(seqOut.Steps).To(HaveLen(3))
				Expect(seqOut.Steps[0].Key()).To(Equal("step_0"))
				Expect(seqOut.Steps[1].Key()).To(Equal("step_1"))
				Expect(seqOut.Steps[2].Key()).To(Equal("step_2"))
			},
		)

		It(
			"Should recurse into sequential scope's nested parallel children",
			func() {
				// seq contains a parallel child whose members have an internal
				// dependency. The stratifier must descend through the sequence.
				parallelChild := ir.Scope{
					Key:      "stage_a",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Strata: []ir.Members{{
						ir.Member{NodeKey: new("n1")},
						ir.Member{NodeKey: new("n2")},
					}},
				}
				seq := ir.Scope{
					Key:      "seq",
					Mode:     ir.ScopeModeSequential,
					Liveness: ir.LivenessGated,
					Steps:    ir.Members{ir.Member{Scope: new(parallelChild)}},
				}
				prog := programOf(
					[]ir.Member{{Scope: new(seq)}},
					[]ir.Edge{edge("n1", "n2")},
				)
				root := run(prog)
				stageScope := root.Strata[0][0].Scope.Steps[0].Scope
				Expect(stageScope).ToNot(BeNil())
				Expect(stratumOf(*stageScope, "n1")).To(Equal(0))
				Expect(stratumOf(*stageScope, "n2")).To(Equal(1))
			},
		)

		It(
			"Should project cross-boundary edges onto the outer scope's members",
			func() {
				// A root-level sensor feeds a node buried inside a nested scope.
				// At the outer level, the edge is projected onto the nested
				// scope as a whole, pushing it into phase 1.
				inner := ir.Scope{
					Key:      "inner",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Strata: []ir.Members{{
						ir.Member{NodeKey: new("deep")},
					}},
				}
				root := run(programOf(
					[]ir.Member{{NodeKey: new("sensor")}, {Scope: new(inner)}},
					[]ir.Edge{edge("sensor", "deep")},
				))
				Expect(stratumOf(root, "sensor")).To(Equal(0))
				Expect(stratumOf(root, "inner")).To(Equal(1))
			},
		)
	})

	Describe("Re-phasing existing layouts", func() {
		It(
			"Should discard a pre-existing phase split and rebuild from edges",
			func() {
				// The input presents sensor and process already in separate
				// phases (but swapped); the stratifier should rewrite from the
				// actual dataflow.
				prog := ir.IR{
					Nodes: []ir.Node{{Key: "sensor"}, {Key: "process"}},
					Edges: []ir.Edge{edge("sensor", "process")},
					Root: ir.Scope{
						Mode:     ir.ScopeModeParallel,
						Liveness: ir.LivenessAlways,
						Strata: []ir.Members{
							{ir.Member{NodeKey: new("process")}},
							{ir.Member{NodeKey: new("sensor")}},
						},
					},
				}
				root := run(prog)
				Expect(stratumOf(root, "sensor")).To(Equal(0))
				Expect(stratumOf(root, "process")).To(Equal(1))
			},
		)
	})

	Describe("Anonymous routing synth activation", func() {
		It(
			"Should bump an anonymous synth past its outer activator",
			func() {
				outerHandle := ir.Handle{Node: "outer_select", Param: "true"}
				synth := ir.Scope{
					Key:      "__inline_0",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Activations: []ir.Activation{
						{On: outerHandle, Kind: ir.EdgeKindConditional},
					},
					Strata: []ir.Members{{ir.Member{NodeKey: new("anonymous_body")}}},
				}
				main := ir.Scope{
					Key:      "main",
					Mode:     ir.ScopeModeSequential,
					Liveness: ir.LivenessGated,
					Steps:    ir.Members{ir.Member{NodeKey: new("outer_select")}},
				}
				root := run(programOf(
					[]ir.Member{{Scope: new(synth)}, {Scope: new(main)}},
					nil,
				))
				Expect(stratumOf(root, "main")).To(Equal(0))
				Expect(stratumOf(root, "__inline_0")).To(Equal(1))
			},
		)

		It(
			"Should bump a nested anonymous synth past its outer-anonymous activator",
			func() {
				// When one anonymous synth activates another, the inner synth must
				// land one stratum past the outer so it runs after the outer
				// fires the activation handle in the same cycle.
				innerHandle := ir.Handle{Node: "inner_select", Param: "true"}
				outer := ir.Scope{
					Key:      "__inline_0",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Strata:   []ir.Members{{ir.Member{NodeKey: new("inner_select")}}},
				}
				inner := ir.Scope{
					Key:      "__inline_1",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Activations: []ir.Activation{
						{On: innerHandle, Kind: ir.EdgeKindConditional},
					},
					Strata: []ir.Members{{ir.Member{NodeKey: new("inner_body")}}},
				}
				root := run(programOf(
					[]ir.Member{{Scope: new(inner)}, {Scope: new(outer)}},
					nil,
				))
				Expect(stratumOf(root, "__inline_0")).To(Equal(0))
				Expect(stratumOf(root, "__inline_1")).To(Equal(1))
			},
		)

		It(
			"Should chain N-level anonymous synths across consecutive strata",
			func() {
				// A chain of anonymous synths each activated by the previous level
				// must land one stratum apart so each inner body runs in the
				// cycle immediately after its outer activates.
				h1 := ir.Handle{Node: "select_0", Param: "true"}
				h2 := ir.Handle{Node: "select_1", Param: "true"}
				h3 := ir.Handle{Node: "select_2", Param: "true"}
				s0 := ir.Scope{
					Key:      "__inline_0",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Strata:   []ir.Members{{ir.Member{NodeKey: new("select_0")}}},
				}
				s1 := ir.Scope{
					Key:      "__inline_1",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Activations: []ir.Activation{
						{On: h1, Kind: ir.EdgeKindConditional},
					},
					Strata: []ir.Members{{ir.Member{NodeKey: new("select_1")}}},
				}
				s2 := ir.Scope{
					Key:      "__inline_2",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Activations: []ir.Activation{
						{On: h2, Kind: ir.EdgeKindConditional},
					},
					Strata: []ir.Members{{ir.Member{NodeKey: new("select_2")}}},
				}
				s3 := ir.Scope{
					Key:      "__inline_3",
					Mode:     ir.ScopeModeParallel,
					Liveness: ir.LivenessGated,
					Activations: []ir.Activation{
						{On: h3, Kind: ir.EdgeKindConditional},
					},
					Strata: []ir.Members{{ir.Member{NodeKey: new("innermost_body")}}},
				}
				root := run(programOf(
					[]ir.Member{
						{Scope: new(s3)},
						{Scope: new(s2)},
						{Scope: new(s1)},
						{Scope: new(s0)},
					},
					nil,
				))
				Expect(stratumOf(root, "__inline_0")).To(Equal(0))
				Expect(stratumOf(root, "__inline_1")).To(Equal(1))
				Expect(stratumOf(root, "__inline_2")).To(Equal(2))
				Expect(stratumOf(root, "__inline_3")).To(Equal(3))
			},
		)

		It("Should give no order to two scopes that start each other", func() {
			start := func(nodes ...string) []ir.Activation {
				activations := make([]ir.Activation, len(nodes))
				for i, n := range nodes {
					activations[i] = ir.Activation{
						On:   ir.Handle{Node: n, Param: "output"},
						Kind: ir.EdgeKindConditional,
					}
				}
				return activations
			}
			a := ir.Scope{
				Key:         "a",
				Mode:        ir.ScopeModeParallel,
				Liveness:    ir.LivenessGated,
				Activations: start("trigger", "b_line"),
				Strata:      []ir.Members{{ir.Member{NodeKey: new("a_line")}}},
			}
			b := ir.Scope{
				Key:         "b",
				Mode:        ir.ScopeModeParallel,
				Liveness:    ir.LivenessGated,
				Activations: start("a_line"),
				Strata:      []ir.Members{{ir.Member{NodeKey: new("b_line")}}},
			}
			root := run(programOf(
				[]ir.Member{
					{Scope: new(a)},
					{Scope: new(b)},
					{NodeKey: new("trigger")},
				},
				nil,
			))
			Expect(stratumOf(root, "trigger")).To(Equal(0))
			Expect(stratumOf(root, "a")).To(Equal(1))
			Expect(stratumOf(root, "b")).To(Equal(0))
		})
	})
})

var _ = Describe("Constant dispatch floor", func() {
	// typedProgram builds a parallel always-live root over typed nodes, so
	// variable/constant handling is exercised (programOf drops Type).
	typedProgram := func(nodes []ir.Node, members []ir.Member, edges []ir.Edge) ir.IR {
		root := ir.Scope{
			Mode:     ir.ScopeModeParallel,
			Liveness: ir.LivenessAlways,
		}
		if len(members) > 0 {
			root.Strata = []ir.Members{members}
		}
		return ir.IR{Nodes: nodes, Edges: edges, Root: root}
	}
	typed := func(key, typ string) ir.Node { return ir.Node{Key: key, Type: typ} }

	It(
		"Should floor an edge-fed constant behind its variable source",
		func() {
			root := run(typedProgram(
				[]ir.Node{
					typed("v", "variable"),
					typed("c", "constant"),
					typed("w", ""),
				},
				[]ir.Member{
					{NodeKey: new("v")},
					{NodeKey: new("c")},
					{NodeKey: new("w")},
				},
				[]ir.Edge{edge("v", "c"), edge("c", "w")},
			))
			Expect(stratumOf(root, "v")).To(Equal(0))
			Expect(stratumOf(root, "c")).To(Equal(1))
			Expect(stratumOf(root, "w")).To(Equal(2))
		},
	)

	It(
		"Should floor an edge-fed constant behind a stateful variable",
		func() {
			root := run(typedProgram(
				[]ir.Node{typed("sv", "stateful_variable"), typed("c", "constant")},
				[]ir.Member{{NodeKey: new("sv")}, {NodeKey: new("c")}},
				[]ir.Edge{edge("sv", "c")},
			))
			Expect(stratumOf(root, "sv")).To(Equal(0))
			Expect(stratumOf(root, "c")).To(Equal(1))
		},
	)

	It("Should keep an entry constant in stratum zero", func() {
		root := run(typedProgram(
			[]ir.Node{typed("c", "constant")},
			[]ir.Member{{NodeKey: new("c")}},
			nil,
		))
		Expect(stratumOf(root, "c")).To(Equal(0))
	})

	It("Should keep a variable-fed poller in stratum zero", func() {
		root := run(typedProgram(
			[]ir.Node{typed("v", "variable"), typed("w", "")},
			[]ir.Member{{NodeKey: new("v")}, {NodeKey: new("w")}},
			[]ir.Edge{edge("v", "w")},
		))
		Expect(stratumOf(root, "v")).To(Equal(0))
		Expect(stratumOf(root, "w")).To(Equal(0))
	})

	It("Should not order a write into a variable", func() {
		root := run(typedProgram(
			[]ir.Node{typed("f", ""), typed("v", "variable")},
			[]ir.Member{{NodeKey: new("f")}, {NodeKey: new("v")}},
			[]ir.Edge{edge("f", "v")},
		))
		Expect(stratumOf(root, "f")).To(Equal(0))
		Expect(stratumOf(root, "v")).To(Equal(0))
	})

	It(
		"Should not report a cycle for read-write feedback through a variable",
		func() {
			root := run(typedProgram(
				[]ir.Node{typed("v", "variable"), typed("c", "constant")},
				[]ir.Member{{NodeKey: new("v")}, {NodeKey: new("c")}},
				[]ir.Edge{edge("v", "c"), edge("c", "v")},
			))
			Expect(stratumOf(root, "c")).To(Equal(1))
		},
	)

	It(
		"Should floor a constant fed by a variable across a scope boundary",
		func() {
			stage := ir.Scope{
				Key:      "stage",
				Mode:     ir.ScopeModeParallel,
				Liveness: ir.LivenessGated,
				Strata: []ir.Members{{
					ir.Member{NodeKey: new("c")},
					ir.Member{NodeKey: new("w")},
				}},
			}
			root := run(typedProgram(
				[]ir.Node{
					typed("v", "variable"),
					typed("c", "constant"),
					typed("w", ""),
				},
				[]ir.Member{{NodeKey: new("v")}, {Scope: new(stage)}},
				[]ir.Edge{edge("v", "c"), edge("c", "w")},
			))
			inner := stratumOf(root, "stage")
			Expect(inner).To(BeNumerically(">=", 0))
			var stageScope *ir.Scope
			for _, stratum := range root.Strata {
				for _, m := range stratum {
					if m.Scope != nil {
						stageScope = m.Scope
					}
				}
			}
			Expect(stageScope).ToNot(BeNil())
			Expect(stratumOf(*stageScope, "c")).To(Equal(1))
			Expect(stratumOf(*stageScope, "w")).To(Equal(2))
		},
	)

	It(
		"Should floor a constant fed by a timer across a scope boundary",
		func() {
			stage := ir.Scope{
				Key:      "stage",
				Mode:     ir.ScopeModeParallel,
				Liveness: ir.LivenessGated,
				Strata:   []ir.Members{{ir.Member{NodeKey: new("c")}}},
			}
			root := run(typedProgram(
				[]ir.Node{typed("timer", ""), typed("c", "constant")},
				[]ir.Member{{NodeKey: new("timer")}, {Scope: new(stage)}},
				[]ir.Edge{edge("timer", "c")},
			))
			var stageScope *ir.Scope
			for _, stratum := range root.Strata {
				for _, m := range stratum {
					if m.Scope != nil {
						stageScope = m.Scope
					}
				}
			}
			Expect(stageScope).ToNot(BeNil())
			Expect(stratumOf(*stageScope, "c")).To(Equal(1))
		},
	)

	It("Should stack same-scope ordering on top of the floor", func() {
		root := run(typedProgram(
			[]ir.Node{
				typed("src", ""), typed("mid", ""),
				typed("c", "constant"), typed("w", ""),
			},
			[]ir.Member{
				{NodeKey: new("src")},
				{NodeKey: new("mid")},
				{NodeKey: new("c")},
				{NodeKey: new("w")},
			},
			[]ir.Edge{edge("src", "mid"), edge("mid", "c"), edge("c", "w")},
		))
		Expect(stratumOf(root, "c")).To(Equal(2))
		Expect(stratumOf(root, "w")).To(Equal(3))
	})
})
