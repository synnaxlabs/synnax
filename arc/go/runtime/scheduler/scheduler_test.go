// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scheduler_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/runtime/scheduler"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// MockNode is a configurable runtime node used across scheduler tests.
// It deals exclusively in ordinals — output names live in ir.Node.Outputs
// and are declared at the IR construction layer (programOf + node).
// Tests construct mocks via the Describe-level mock helper, which takes
// a per-ordinal truthy slice that drives both IsOutputTruthy and the
// auto-mark loop in Next.
type MockNode struct {
	// OutputTruthy[i] reports whether output ordinal i is truthy. Drives
	// IsOutputTruthy and (unless SuppressAutoMark is set) the auto-mark
	// loop in Next. Length need not match the IR's declared output count
	// — out-of-range ordinals are treated as non-truthy.
	OutputTruthy []bool
	// SuppressAutoMark disables the default behavior of calling
	// MarkChanged for every currently-truthy output, and MarkDone, on each
	// Next. Tests that want to model a node whose output stays truthy across
	// cycles but only announces a change on specific cycles should set this
	// and drive MarkChanged manually from OnNext.
	SuppressAutoMark bool
	OnNext           func(node.Context)
	ElapsedValues    []telem.TimeSpan
	NextCalled       int
	ResetCalled      int
}

func NewMockNode() *MockNode { return &MockNode{} }

// SetTruthy marks the given ordinal as truthy, growing OutputTruthy as
// needed. Returns the receiver for chaining.
func (m *MockNode) SetTruthy(ordinal int) *MockNode {
	for ordinal >= len(m.OutputTruthy) {
		m.OutputTruthy = append(m.OutputTruthy, false)
	}
	m.OutputTruthy[ordinal] = true
	return m
}

func (m *MockNode) Next(ctx node.Context) {
	m.NextCalled++
	m.ElapsedValues = append(m.ElapsedValues, ctx.Elapsed)
	if !m.SuppressAutoMark {
		for i, truthy := range m.OutputTruthy {
			if truthy {
				ctx.MarkChanged(i)
			}
		}
		ctx.MarkDone()
	}
	if m.OnNext != nil {
		m.OnNext(ctx)
	}
}

func (m *MockNode) Reset(node.Context) { m.ResetCalled++ }

func (m *MockNode) IsOutputTruthy(idx int) bool {
	if idx < 0 || idx >= len(m.OutputTruthy) {
		return false
	}
	return m.OutputTruthy[idx]
}

// markOnNext is an OnNext callback that marks the first output changed each time Next
// runs.
func markOnNext(ctx node.Context) { ctx.MarkChanged(0) }

// MockErrorHandler collects scheduler-reported errors for assertion.
type MockErrorHandler struct {
	Errors []struct {
		Err     error
		NodeKey string
	}
}

func (h *MockErrorHandler) HandleError(_ context.Context, nodeKey string, err error) {
	h.Errors = append(h.Errors, struct {
		Err     error
		NodeKey string
	}{err, nodeKey})
}

// tickAt runs the timer tick cycle of s at elapsed.
func tickAt(ctx context.Context, s *scheduler.Scheduler, elapsed telem.TimeSpan) {
	s.Next(ctx, node.Cycle{Elapsed: elapsed, Reason: node.ReasonTimerTick})
}

// stratum builds a Members slice from the given member list, representing
// one execution stratum within a parallel scope.
func stratum(members ...ir.Member) ir.Members { return members }

// parallelScope composes a parallel+gated Scope from one or more strata.
func parallelScope(key string, strata ...ir.Members) ir.Scope {
	return ir.Scope{
		Key:      key,
		Mode:     ir.ScopeModeParallel,
		Liveness: ir.LivenessGated,
		Strata:   strata,
	}
}

// alwaysScope composes a parallel+always-live Scope from one or more strata.
// Use for nested scopes that run whenever their parent runs, and for
// anonymous top-level scopes that auto-start at boot.
func alwaysScope(key string, strata ...ir.Members) ir.Scope {
	return ir.Scope{
		Key:      key,
		Mode:     ir.ScopeModeParallel,
		Liveness: ir.LivenessAlways,
		Strata:   strata,
	}
}

// sequentialScope composes a sequential+gated Scope with the given
// ordered steps and transitions.
func sequentialScope(
	key string,
	steps []ir.Member,
	transitions ...ir.Transition,
) ir.Scope {
	return ir.Scope{
		Key:         key,
		Mode:        ir.ScopeModeSequential,
		Liveness:    ir.LivenessGated,
		Steps:       steps,
		Transitions: transitions,
	}
}

// rootScope wraps top-level members in a parallel+always-live root scope
// with a single catch-all stratum. Matches the shape the analyzer emits
// before stratification.
func rootScope(members ...ir.Member) ir.Scope {
	root := ir.Scope{
		Mode:     ir.ScopeModeParallel,
		Liveness: ir.LivenessAlways,
	}
	if len(members) > 0 {
		root.Strata = []ir.Members{members}
	}
	return root
}

// rootWithStrata builds a parallel+always-live root with explicit strata.
func rootWithStrata(strata ...ir.Members) ir.Scope {
	return ir.Scope{
		Mode:     ir.ScopeModeParallel,
		Liveness: ir.LivenessAlways,
		Strata:   strata,
	}
}

// continuousEdge is a helper for building a non-conditional dataflow edge.
func continuousEdge(src, srcParam, tgt, tgtParam string) ir.Edge {
	return ir.Edge{
		Source: ir.Handle{Node: src, Param: srcParam},
		Target: ir.Handle{Node: tgt, Param: tgtParam},
		Kind:   ir.EdgeKindContinuous,
	}
}

// conditionalEdge builds a conditional dataflow edge that only fires when
// the source output param is truthy.
func conditionalEdge(src, srcParam, tgt, tgtParam string) ir.Edge {
	return ir.Edge{
		Source: ir.Handle{Node: src, Param: srcParam},
		Target: ir.Handle{Node: tgt, Param: tgtParam},
		Kind:   ir.EdgeKindConditional,
	}
}

// stepKeyTarget builds a transition target key that jumps to the named
// sibling step.
func stepKeyTarget(key string) ir.Target {
	return ir.Target{Variant: ir.StepTarget{Key: key}}
}

// exitTarget returns the target that exits the sequence, yielding to the parent
// scope.
func exitTarget() ir.Target {
	return ir.Target{Variant: ir.ExitTarget{}}
}

// irNode builds an ir.Node with the given key and ordered output names.
// The IR owns output names; ordinals used by the runtime mock are this
// list's positions. Pass no names for a node with no outputs.
func irNode(key string, outputs ...string) ir.Node {
	n := ir.Node{Key: key}
	if len(outputs) > 0 {
		n.Outputs = make(types.Params, len(outputs))
		for i, name := range outputs {
			n.Outputs[i] = types.Param{Name: name}
		}
	}
	return n
}

// twoStepSeq builds `sequence main { stage first; stage second }` whose
// transition to second fires on first_node's output with the given kind.
func twoStepSeq(kind ir.EdgeKind) ir.IR {
	first := parallelScope("first", stratum(ir.Member{NodeKey: new("first_node")}))
	second := parallelScope("second", stratum(ir.Member{NodeKey: new("second_node")}))
	main := sequentialScope("main", []ir.Member{
		{Scope: &first},
		{Scope: &second},
	}, ir.Transition{
		On:     ir.Handle{Node: "first_node", Param: "output"},
		Kind:   kind,
		Target: stepKeyTarget("second"),
	})
	trigger := ir.Handle{Node: "trigger", Param: "output"}
	main.Activations = []ir.Activation{{On: trigger, Kind: ir.EdgeKindConditional}}
	return programOf(
		[]ir.Node{
			irNode("trigger", "output"),
			irNode("first_node", "output"),
			irNode("second_node"),
		},
		nil,
		rootScope(ir.Member{NodeKey: new("trigger")}, ir.Member{Scope: new(main)}),
	)
}

// programOf builds an IR program from the given nodes, edges, and root
// scope. Output names are declared per node via the node helper — the
// scheduler reads them exclusively from ir.Node.Outputs.
func programOf(nodes []ir.Node, edges []ir.Edge, root ir.Scope) ir.IR {
	return ir.IR{Nodes: nodes, Edges: edges, Root: root}
}

var _ = Describe("Scheduler", func() {
	var (
		nodes map[string]node.Node
		mocks map[string]*MockNode
	)

	// mock registers a MockNode under key with per-ordinal initial truthy
	// values. Pass no values for a silent mock; pass true/false per
	// declared output ordinal otherwise. The corresponding ir.Node and
	// its output names are declared separately at the IR layer (programOf
	// + node) — the mock is name-agnostic.
	mock := func(key string, truthy ...bool) *MockNode {
		m := NewMockNode()
		if len(truthy) > 0 {
			m.OutputTruthy = truthy
		}
		nodes[key] = m
		mocks[key] = m
		return m
	}

	build := func(prog ir.IR) *scheduler.Scheduler {
		GinkgoHelper()
		return MustSucceed(scheduler.New(prog, nodes))
	}

	BeforeEach(func() {
		nodes = make(map[string]node.Node)
		mocks = make(map[string]*MockNode)
	})

	Describe("Construction", func() {
		It("Should panic when a non-empty scope has no mode", func() {
			prog := ir.IR{Root: ir.Scope{Key: "main"}}
			Expect(func() { MustSucceed(scheduler.New(prog, nodes)) }).To(
				PanicWith("scope main has no mode"),
			)
		})

		It(
			"Should run Next on an empty program without panicking",
			func(ctx SpecContext) {
				s := build(ir.IR{})
				tickAt(ctx, s, telem.Microsecond)
			},
		)

		It(
			"Should execute every member of a single-phase root scope",
			func(ctx SpecContext) {
				mock("A")
				mock("B")
				mock("C")
				prog := programOf(
					[]ir.Node{irNode("A"), irNode("B"), irNode("C")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("A")},
						ir.Member{NodeKey: new("B")},
						ir.Member{NodeKey: new("C")},
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(mocks["A"].NextCalled).To(Equal(1))
				Expect(mocks["B"].NextCalled).To(Equal(1))
				Expect(mocks["C"].NextCalled).To(Equal(1))
			},
		)
	})

	Describe("Phase-based execution", func() {
		It(
			"Should run an entry phase-0 member once per activation",
			func(ctx SpecContext) {
				nodeA := mock("A")
				prog := programOf(
					[]ir.Node{irNode("A")},
					nil,
					rootScope(ir.Member{NodeKey: new("A")}),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				tickAt(ctx, s, 2*telem.Microsecond)
				tickAt(ctx, s, 3*telem.Microsecond)
				// A has no inputs, so it is an entry node: one run per activation.
				Expect(nodeA.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should skip phase-N members without an incoming change",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B")},
					[]ir.Edge{continuousEdge("A", "output", "B", "input")},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeA.NextCalled).To(Equal(1))
				Expect(nodeB.NextCalled).To(Equal(0))
			},
		)

		It(
			"Should propagate continuous edges to downstream members",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeA.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B")},
					[]ir.Edge{continuousEdge("A", "output", "B", "input")},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeA.NextCalled).To(Equal(1))
				Expect(nodeB.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should gate conditional edges on source output truthiness",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeA.OnNext = func(c node.Context) {
					c.MarkChanged(0)
					c.MarkSelfChanged()
				}
				// Output is not truthy — B must not fire.
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B")},
					[]ir.Edge{conditionalEdge("A", "output", "B", "input")},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeA.NextCalled).To(Equal(1))
				Expect(nodeB.NextCalled).To(Equal(0))

				// Flip A's output truthy; now the conditional edge fires.
				nodeA.SetTruthy(0)
				tickAt(ctx, s, 2*telem.Microsecond)
				Expect(nodeB.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should replay a self-changed node on the next cycle",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeA.OnNext = func(ctx node.Context) { ctx.MarkSelfChanged() }
				// trigger sits in phase 0 with an edge into A, but only
				// announces a change on its second cycle. Once A has run
				// once it self-marks and should replay every subsequent
				// cycle without further upstream activity.
				trigger := mock("trigger")
				trigger.SuppressAutoMark = true
				triggerCalls := 0
				trigger.OnNext = func(c node.Context) {
					triggerCalls++
					c.MarkSelfChanged()
					if triggerCalls == 2 {
						c.MarkChanged(0)
					}
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "kick"), irNode("A")},
					[]ir.Edge{continuousEdge("trigger", "kick", "A", "in")},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("trigger")}),
						stratum(ir.Member{NodeKey: new("A")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				// Trigger ran but didn't mark; A is in phase 1 with no
				// change pending, so it shouldn't have executed.
				Expect(nodeA.NextCalled).To(Equal(0))
				tickAt(ctx, s, 2*telem.Microsecond)
				Expect(nodeA.NextCalled).To(Equal(1))
				tickAt(ctx, s, 3*telem.Microsecond)
				Expect(nodeA.NextCalled).To(Equal(2))
			},
		)
	})

	Describe("Context pass-through", func() {
		It("Should pass elapsed time to node context", func(ctx SpecContext) {
			nodeA := mock("A")
			nodeA.OnNext = func(c node.Context) { c.MarkSelfChanged() }
			prog := programOf(
				[]ir.Node{irNode("A")},
				nil,
				rootScope(ir.Member{NodeKey: new("A")}),
			)
			s := build(prog)
			tickAt(ctx, s, 5*telem.Microsecond)
			tickAt(ctx, s, 10*telem.Microsecond)
			Expect(nodeA.ElapsedValues).To(Equal([]telem.TimeSpan{
				5 * telem.Microsecond, 10 * telem.Microsecond,
			}))
		})

		It("Should expose the minimum deadline set by any node", func(ctx SpecContext) {
			nodeA := mock("A")
			nodeB := mock("B")
			nodeA.OnNext = func(ctx node.Context) { ctx.SetDeadline(10 * telem.Microsecond) }
			nodeB.OnNext = func(ctx node.Context) { ctx.SetDeadline(3 * telem.Microsecond) }
			prog := programOf(
				[]ir.Node{irNode("A"), irNode("B")},
				nil,
				rootScope(ir.Member{NodeKey: new("A")}, ir.Member{NodeKey: new("B")}),
			)
			s := build(prog)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
			Expect(s.NextDeadline()).To(Equal(3 * telem.Microsecond))
		})

		It("Should route errors through the configured handler", func(ctx SpecContext) {
			nodeA := mock("A")
			targetErr := errors.New("boom")
			nodeA.OnNext = func(ctx node.Context) { ctx.ReportError(targetErr) }
			prog := programOf(
				[]ir.Node{irNode("A")},
				nil,
				rootScope(ir.Member{NodeKey: new("A")}),
			)
			s := build(prog)
			h := &MockErrorHandler{}
			s.SetErrorHandler(h)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
			Expect(h.Errors).To(HaveLen(1))
			Expect(h.Errors[0].NodeKey).To(Equal("A"))
			Expect(h.Errors[0].Err).To(Equal(targetErr))
		})
	})

	Describe("Gated scope activation", func() {
		It(
			"Should not execute a gated scope before its activation fires",
			func(ctx SpecContext) {
				trigger := mock("trigger")
				stage := mock("stage_node")
				act := ir.Handle{Node: "trigger", Param: "output"}
				gated := parallelScope(
					"stage",
					stratum(ir.Member{NodeKey: new("stage_node")}),
				)
				gated.Activations = []ir.Activation{
					{On: act, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "output"), irNode("stage_node")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(gated)},
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(trigger.NextCalled).To(Equal(1))
				Expect(stage.NextCalled).To(Equal(0))
			},
		)

		It(
			"Should activate a gated scope once its activation handle is truthy",
			func(ctx SpecContext) {
				mock("trigger", true)
				stage := mock("stage_node")
				act := ir.Handle{Node: "trigger", Param: "output"}
				gated := parallelScope(
					"stage",
					stratum(ir.Member{NodeKey: new("stage_node")}),
				)
				gated.Activations = []ir.Activation{
					{On: act, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "output"), irNode("stage_node")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(gated)},
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(stage.NextCalled).To(Equal(1))
				// Reset called once on activation.
				Expect(stage.ResetCalled).To(Equal(1))
				// Stays active without re-activating; the entry member fired once.
				tickAt(ctx, s, 2*telem.Microsecond)
				Expect(stage.NextCalled).To(Equal(1))
				Expect(stage.ResetCalled).To(Equal(1))
			},
		)
	})

	Describe("Sequential scope transitions", func() {
		It(
			"Should advance the active member when a transition's handle fires",
			func(ctx SpecContext) {
				mock("trigger", true)
				firstNode := mock("first_node")
				firstNode.OnNext = func(c node.Context) { c.MarkSelfChanged() }
				secondNode := mock("second_node")
				prog := twoStepSeq(ir.EdgeKindConditional)
				s := build(prog)

				// Cycle 1: trigger fires, main activates at `first`; first_node
				// runs. first_node's output is not yet truthy, so no transition.
				tickAt(ctx, s, telem.Microsecond)
				Expect(firstNode.NextCalled).To(Equal(1))
				Expect(secondNode.NextCalled).To(Equal(0))

				// Cycle 2: first_node becomes truthy, the transition fires; the
				// sequence advances to `second` in the same cycle.
				firstNode.SetTruthy(0)
				tickAt(ctx, s, 2*telem.Microsecond)
				Expect(firstNode.NextCalled).To(Equal(2))
				Expect(secondNode.NextCalled).To(Equal(1))
				// The transition cascaded within the same cycle: second_node
				// reset once on activation.
				Expect(secondNode.ResetCalled).To(Equal(1))
			},
		)

		It("Should exit the sequence when target is exit", func(ctx SpecContext) {
			mock("trigger", true)
			firstNode := mock("first_node")
			firstNode.OnNext = func(c node.Context) { c.MarkSelfChanged() }
			first := parallelScope(
				"first",
				stratum(ir.Member{NodeKey: new("first_node")}),
			)
			main := sequentialScope("main",
				[]ir.Member{{Scope: &first}},
				ir.Transition{
					On:     ir.Handle{Node: "first_node", Param: "output"},
					Kind:   ir.EdgeKindConditional,
					Target: exitTarget(),
				},
			)
			triggerH := ir.Handle{Node: "trigger", Param: "output"}
			main.Activations = []ir.Activation{
				{On: triggerH, Kind: ir.EdgeKindConditional},
			}
			prog := programOf(
				[]ir.Node{irNode("trigger", "output"), irNode("first_node", "output")},
				nil,
				rootScope(
					ir.Member{NodeKey: new("trigger")},
					ir.Member{Scope: new(main)},
				),
			)
			s := build(prog)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
			Expect(firstNode.NextCalled).To(Equal(1))

			// The exit trips on cycle 2; the one-shot trigger cannot re-activate main.
			firstNode.SetTruthy(0)
			tickAt(ctx, s, 2*telem.Microsecond)
			countAtExit := firstNode.NextCalled
			tickAt(ctx, s, 3*telem.Microsecond)
			Expect(firstNode.NextCalled).To(Equal(countAtExit))
		})

		It(
			"Should honor source-order when multiple transitions become truthy simultaneously",
			func(ctx SpecContext) {
				mock("trigger", true)
				firstNode := mock("first_node")
				firstNode.OnNext = func(c node.Context) { c.MarkSelfChanged() }
				// Two transitions from first, in source order: first jumps to
				// `a`, the second would jump to `b`. Both are truthy at the
				// same cycle.
				first := parallelScope(
					"first",
					stratum(ir.Member{NodeKey: new("first_node")}),
				)
				aScope := parallelScope("a", stratum(ir.Member{NodeKey: new("a_node")}))
				bScope := parallelScope("b", stratum(ir.Member{NodeKey: new("b_node")}))
				main := sequentialScope("main",
					[]ir.Member{
						{Scope: &first},
						{Scope: &aScope},
						{Scope: &bScope},
					},
					ir.Transition{
						On:     ir.Handle{Node: "first_node", Param: "output"},
						Kind:   ir.EdgeKindConditional,
						Target: stepKeyTarget("a"),
					},
					ir.Transition{
						On:     ir.Handle{Node: "first_node", Param: "output"},
						Kind:   ir.EdgeKindConditional,
						Target: stepKeyTarget("b"),
					},
				)
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				mock("a_node")
				mock("b_node")
				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("first_node", "output"),
						irNode("a_node"),
						irNode("b_node"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				firstNode.SetTruthy(0)
				tickAt(ctx, s, 2*telem.Microsecond)
				// First-match-wins: `a` activated, `b` did not.
				Expect(mocks["a_node"].NextCalled).To(Equal(1))
				Expect(mocks["b_node"].NextCalled).To(Equal(0))
			},
		)

		It(
			"Should cascade multiple transitions within a single cycle",
			func(ctx SpecContext) {
				// three-step sequence where step 1 immediately transitions to
				// step 2, step 2 immediately to step 3, all in one cycle.
				mock("trigger", true)
				s1 := mock("s1", true)
				s2 := mock("s2", true)
				s3 := mock("s3")
				mkStep := func(key, nodeKey string) ir.Scope {
					return parallelScope(key, stratum(ir.Member{NodeKey: new(nodeKey)}))
				}
				scope1 := mkStep("s1", "s1")
				scope2 := mkStep("s2", "s2")
				scope3 := mkStep("s3", "s3")
				main := sequentialScope("main",
					[]ir.Member{
						{Scope: &scope1},
						{Scope: &scope2},
						{Scope: &scope3},
					},
					ir.Transition{
						On:     ir.Handle{Node: "s1", Param: "output"},
						Kind:   ir.EdgeKindConditional,
						Target: stepKeyTarget("s2"),
					},
					ir.Transition{
						On:     ir.Handle{Node: "s2", Param: "output"},
						Kind:   ir.EdgeKindConditional,
						Target: stepKeyTarget("s3"),
					},
				)
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("s1", "output"),
						irNode("s2", "output"),
						irNode("s3"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				// Cycle 1 activates s1 and runs it. In that same cycle the
				// transition fires (because s1's output is truthy already),
				// s2 runs and triggers, s3 runs.
				tickAt(ctx, s, telem.Microsecond)
				Expect(s1.NextCalled).To(Equal(1))
				Expect(s2.NextCalled).To(Equal(1))
				Expect(s3.NextCalled).To(Equal(1))
			},
		)
	})

	Describe("Done transitions", func() {
		cycle := node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick}
		triggered := []ir.Activation{{
			On:   ir.Handle{Node: "trigger", Param: "output"},
			Kind: ir.EdgeKindConditional,
		}}
		doneTransition := func(nodeKey string, target ir.Target) ir.Transition {
			return ir.Transition{
				On:     ir.Handle{Node: nodeKey, Param: ir.DoneParam},
				Kind:   ir.EdgeKindContinuous,
				Target: target,
			}
		}
		readerNode := func(key string) ir.Node {
			n := irNode(key)
			n.Channels = types.Channels{Read: map[uint32]string{1: "ch"}}
			return n
		}
		step := func(key, nodeKey string) ir.Scope {
			return parallelScope(key, stratum(ir.Member{NodeKey: new(nodeKey)}))
		}

		It(
			"Should advance the step in the cycle its node without outputs runs",
			func(ctx SpecContext) {
				mock("trigger", true)
				first := mock("first_node")
				second := mock("second_node")
				second.OnNext = func(c node.Context) { c.MarkSelfChanged() }
				firstStep := step("first", "first_node")
				secondStep := step("second", "second_node")
				main := sequentialScope("main",
					[]ir.Member{{Scope: &firstStep}, {Scope: &secondStep}},
					doneTransition("first_node", stepKeyTarget("second")),
				)
				main.Activations = triggered
				s := build(programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("first_node"),
						irNode("second_node"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				))
				s.Next(ctx, cycle)
				Expect(first.NextCalled).To(Equal(1))
				Expect(second.NextCalled).To(Equal(1))
				Expect(second.ResetCalled).To(Equal(1))
				s.Next(ctx, cycle)
				Expect(first.NextCalled).To(Equal(1))
				Expect(second.NextCalled).To(Equal(2))
			},
		)

		It(
			"Should exit the sequence when its terminal node without outputs runs",
			func(ctx SpecContext) {
				mock("trigger", true)
				only := mock("only_node")
				onlyStep := step("only", "only_node")
				main := sequentialScope("main",
					[]ir.Member{{Scope: &onlyStep}},
					doneTransition("only_node", exitTarget()),
				)
				main.Activations = triggered
				s := build(programOf(
					[]ir.Node{irNode("trigger", "output"), readerNode("only_node")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				))
				s.Next(ctx, cycle)
				Expect(only.NextCalled).To(Equal(1))
				s.Next(ctx, cycle)
				Expect(only.NextCalled).To(Equal(1))
			},
		)

		It("Should complete the step once per activation", func(ctx SpecContext) {
			trigger := mock("trigger", true)
			trigger.SuppressAutoMark = true
			trigger.OnNext = func(c node.Context) {
				c.MarkSelfChanged()
				if trigger.NextCalled == 1 || trigger.NextCalled == 3 {
					c.MarkChanged(0)
				}
			}
			only := mock("only_node")
			onlyStep := step("only", "only_node")
			main := sequentialScope("main",
				[]ir.Member{{Scope: &onlyStep}},
				doneTransition("only_node", exitTarget()),
			)
			main.Activations = triggered
			s := build(programOf(
				[]ir.Node{irNode("trigger", "output"), readerNode("only_node")},
				nil,
				rootScope(
					ir.Member{NodeKey: new("trigger")},
					ir.Member{Scope: new(main)},
				),
			))
			s.Next(ctx, cycle)
			Expect(only.NextCalled).To(Equal(1))
			s.Next(ctx, cycle)
			Expect(only.NextCalled).To(Equal(1))
			s.Next(ctx, cycle)
			Expect(only.NextCalled).To(Equal(2))
			s.Next(ctx, cycle)
			Expect(only.NextCalled).To(Equal(2))
		})

		It(
			"Should hold the step until its node without outputs runs",
			func(ctx SpecContext) {
				mock("trigger", true)
				src := mock("src")
				src.SuppressAutoMark = true
				src.OnNext = func(c node.Context) {
					c.MarkSelfChanged()
					c.MarkChanged(0)
				}
				sink := mock("sink")
				second := mock("second_node")
				firstStep := parallelScope("first",
					stratum(ir.Member{NodeKey: new("src")}),
					stratum(ir.Member{NodeKey: new("sink")}),
				)
				secondStep := step("second", "second_node")
				main := sequentialScope("main",
					[]ir.Member{{Scope: &firstStep}, {Scope: &secondStep}},
					doneTransition("sink", stepKeyTarget("second")),
				)
				main.Activations = triggered
				s := build(programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("src", "output"),
						irNode("sink"),
						irNode("second_node"),
					},
					[]ir.Edge{conditionalEdge("src", "output", "sink", "input")},
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				))
				s.Next(ctx, cycle)
				Expect(sink.NextCalled).To(Equal(0))
				Expect(second.NextCalled).To(Equal(0))
				src.SetTruthy(0)
				s.Next(ctx, cycle)
				Expect(sink.NextCalled).To(Equal(1))
				Expect(second.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should advance the parent when a nested sequence ends in a node without outputs",
			func(ctx SpecContext) {
				mock("trigger", true)
				sink := mock("sink")
				after := mock("after_node")
				body := step("body", "sink")
				inner := sequentialScope("inner", []ir.Member{{Scope: &body}})
				afterStep := step("after", "after_node")
				main := sequentialScope("main",
					[]ir.Member{{Scope: &inner}, {Scope: &afterStep}},
					doneTransition("sink", stepKeyTarget("after")),
				)
				main.Activations = triggered
				s := build(programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						readerNode("sink"),
						irNode("after_node"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				))
				s.Next(ctx, cycle)
				Expect(sink.NextCalled).To(Equal(1))
				Expect(after.NextCalled).To(Equal(1))
				s.Next(ctx, cycle)
				Expect(sink.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should cascade through consecutive nodes without outputs in one cycle",
			func(ctx SpecContext) {
				mock("trigger", true)
				a := mock("a_node")
				b := mock("b_node")
				c := mock("c_node")
				aStep := step("a", "a_node")
				bStep := step("b", "b_node")
				cStep := step("c", "c_node")
				main := sequentialScope("main",
					[]ir.Member{{Scope: &aStep}, {Scope: &bStep}, {Scope: &cStep}},
					doneTransition("a_node", stepKeyTarget("b")),
					doneTransition("b_node", stepKeyTarget("c")),
					doneTransition("c_node", exitTarget()),
				)
				main.Activations = triggered
				s := build(programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("a_node"),
						irNode("b_node"),
						readerNode("c_node"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				))
				s.Next(ctx, cycle)
				Expect(a.NextCalled).To(Equal(1))
				Expect(b.NextCalled).To(Equal(1))
				Expect(c.NextCalled).To(Equal(1))
				s.Next(ctx, cycle)
				Expect(c.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should hold the step until its node without outputs marks done",
			func(ctx SpecContext) {
				mock("trigger", true)
				first := mock("first_node")
				first.SuppressAutoMark = true
				first.OnNext = func(c node.Context) {
					c.MarkSelfChanged()
					if first.NextCalled == 2 {
						c.MarkDone()
					}
				}
				second := mock("second_node")
				firstStep := step("first", "first_node")
				secondStep := step("second", "second_node")
				main := sequentialScope("main",
					[]ir.Member{{Scope: &firstStep}, {Scope: &secondStep}},
					doneTransition("first_node", stepKeyTarget("second")),
				)
				main.Activations = triggered
				s := build(programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("first_node"),
						irNode("second_node"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				))
				s.Next(ctx, cycle)
				Expect(first.NextCalled).To(Equal(1))
				Expect(second.NextCalled).To(Equal(0))
				s.Next(ctx, cycle)
				Expect(first.NextCalled).To(Equal(2))
				Expect(second.NextCalled).To(Equal(1))
			},
		)

		It("Should interleave done and output transitions", func(ctx SpecContext) {
			mock("trigger", true)
			first := mock("first_node")
			waiter := mock("waiter")
			waiter.SuppressAutoMark = true
			waiter.OnNext = func(c node.Context) {
				c.MarkSelfChanged()
				c.MarkChanged(0)
			}
			last := mock("last_node")
			firstStep := step("first", "first_node")
			waitStep := step("wait", "waiter")
			lastStep := step("last", "last_node")
			main := sequentialScope(
				"main",
				[]ir.Member{
					{Scope: &firstStep},
					{Scope: &waitStep},
					{Scope: &lastStep},
				},
				doneTransition("first_node", stepKeyTarget("wait")),
				ir.Transition{
					On:     ir.Handle{Node: "waiter", Param: "output"},
					Kind:   ir.EdgeKindConditional,
					Target: stepKeyTarget("last"),
				},
				doneTransition("last_node", exitTarget()),
			)
			main.Activations = triggered
			s := build(programOf(
				[]ir.Node{
					irNode("trigger", "output"),
					irNode("first_node"),
					irNode("waiter", "output"),
					irNode("last_node"),
				},
				nil,
				rootScope(
					ir.Member{NodeKey: new("trigger")},
					ir.Member{Scope: new(main)},
				),
			))
			s.Next(ctx, cycle)
			Expect(first.NextCalled).To(Equal(1))
			Expect(waiter.NextCalled).To(Equal(1))
			Expect(last.NextCalled).To(Equal(0))
			waiter.SetTruthy(0)
			s.Next(ctx, cycle)
			Expect(waiter.NextCalled).To(Equal(2))
			Expect(last.NextCalled).To(Equal(1))
			s.Next(ctx, cycle)
			Expect(waiter.NextCalled).To(Equal(2))
			Expect(last.NextCalled).To(Equal(1))
		})
	})

	Describe("Activation cascading & reset", func() {
		It("Should reset member nodes on activation", func(ctx SpecContext) {
			mock("trigger", true)
			stageNode := mock("n")
			act := ir.Handle{Node: "trigger", Param: "output"}
			stage := parallelScope("stage", stratum(ir.Member{NodeKey: new("n")}))
			stage.Activations = []ir.Activation{{On: act, Kind: ir.EdgeKindConditional}}
			prog := programOf(
				[]ir.Node{irNode("trigger", "output"), irNode("n")},
				nil,
				rootScope(
					ir.Member{NodeKey: new("trigger")},
					ir.Member{Scope: new(stage)},
				),
			)
			s := build(prog)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
			Expect(stageNode.ResetCalled).To(Equal(1))
		})

		It(
			"Should cascade reset into nested always-live scopes on activation",
			func(ctx SpecContext) {
				mock("trigger", true)
				inner := mock("inner")
				nested := alwaysScope(
					"nested",
					stratum(ir.Member{NodeKey: new("inner")}),
				)
				outer := parallelScope("outer", stratum(ir.Member{Scope: new(nested)}))
				act := ir.Handle{Node: "trigger", Param: "output"}
				outer.Activations = []ir.Activation{
					{On: act, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "output"), irNode("inner")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(outer)},
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(inner.ResetCalled).To(Equal(1))
				Expect(inner.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should auto-activate an anonymous top-level always-live scope",
			func(ctx SpecContext) {
				// Anonymous top-level scopes cannot be referenced by `=>` from
				// source, so the analyzer emits them as LivenessAlways to mark
				// them as program entrypoints. The parallel cascade activates
				// every always-live child of an active parent.
				inner := mock("n")
				stage := alwaysScope("anon", stratum(ir.Member{NodeKey: new("n")}))
				prog := programOf(
					[]ir.Node{irNode("n")},
					nil,
					rootScope(ir.Member{Scope: new(stage)}),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(inner.ResetCalled).To(Equal(1))
				Expect(inner.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should leave a named top-level gated scope inert when it has no activation handle",
			func(ctx SpecContext) {
				// A named top-level scope with no activation is emitted by the
				// analyzer when the user declared `sequence main { ... }` but no
				// `=> main` trigger exists anywhere in source. It must stay
				// inert — the only way to activate it is an external trigger.
				inner := mock("n")
				stage := parallelScope("main", stratum(ir.Member{NodeKey: new("n")}))
				prog := programOf(
					[]ir.Node{irNode("n")},
					nil,
					rootScope(ir.Member{Scope: new(stage)}),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(inner.ResetCalled).To(Equal(0))
				Expect(inner.NextCalled).To(Equal(0))
			},
		)

		It(
			"Should cascade through nested always-live scopes at depth",
			func(ctx SpecContext) {
				// Exercises the uniform cascade rule at a non-root depth: root
				// (Always) → outer (Always) → middle (Always) → leaf node. Any
				// break in the rule would leave the leaf unactivated.
				leaf := mock("leaf")
				inner := alwaysScope("inner", stratum(ir.Member{NodeKey: new("leaf")}))
				middle := alwaysScope("middle", stratum(ir.Member{Scope: new(inner)}))
				outer := alwaysScope("outer", stratum(ir.Member{Scope: new(middle)}))
				prog := programOf(
					[]ir.Node{irNode("leaf")},
					nil,
					rootScope(ir.Member{Scope: new(outer)}),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(leaf.ResetCalled).To(Equal(1))
				Expect(leaf.NextCalled).To(Equal(1))
			},
		)
	})

	Describe("Change propagation", func() {
		It(
			"Should fire only the edge whose source param was marked",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeC := mock("C")
				// A declares two outputs ("x", "y"); only "x" (ordinal 0) fires.
				nodeA.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{irNode("A", "x", "y"), irNode("B"), irNode("C")},
					[]ir.Edge{
						continuousEdge("A", "x", "B", "in"),
						continuousEdge("A", "y", "C", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(
							ir.Member{NodeKey: new("B")},
							ir.Member{NodeKey: new("C")},
						),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeB.NextCalled).To(Equal(1))
				Expect(nodeC.NextCalled).To(Equal(0))
			},
		)

		It(
			"Should fan out a single change to multiple downstream members",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeC := mock("C")
				nodeA.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B"), irNode("C")},
					[]ir.Edge{
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("A", "output", "C", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(
							ir.Member{NodeKey: new("B")},
							ir.Member{NodeKey: new("C")},
						),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeB.NextCalled).To(Equal(1))
				Expect(nodeC.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should run a join node once when several inputs fire in the same cycle",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeC := mock("C")
				nodeA.OnNext = markOnNext
				nodeB.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{
						irNode("A", "output"),
						irNode("B", "output"),
						irNode("C"),
					},
					[]ir.Edge{
						continuousEdge("A", "output", "C", "a"),
						continuousEdge("B", "output", "C", "b"),
					},
					rootWithStrata(
						stratum(
							ir.Member{NodeKey: new("A")},
							ir.Member{NodeKey: new("B")},
						),
						stratum(ir.Member{NodeKey: new("C")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeA.NextCalled).To(Equal(1))
				Expect(nodeB.NextCalled).To(Equal(1))
				Expect(nodeC.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should propagate a change through a chain in a single cycle",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeC := mock("C")
				nodeA.OnNext = markOnNext
				nodeB.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{
						irNode("A", "output"),
						irNode("B", "output"),
						irNode("C"),
					},
					[]ir.Edge{
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("B", "output", "C", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
						stratum(ir.Member{NodeKey: new("C")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeA.NextCalled).To(Equal(1))
				Expect(nodeB.NextCalled).To(Equal(1))
				Expect(nodeC.NextCalled).To(Equal(1))
			},
		)

		It("Should execute a diamond graph's sink exactly once", func(ctx SpecContext) {
			mock("A").OnNext = markOnNext
			mock("B").OnNext = markOnNext
			mock("C").OnNext = markOnNext
			nodeD := mock("D")
			prog := programOf(
				[]ir.Node{
					irNode("A", "output"),
					irNode("B", "output"),
					irNode("C", "output"),
					irNode("D"),
				},
				[]ir.Edge{
					continuousEdge("A", "output", "B", "in"),
					continuousEdge("A", "output", "C", "in"),
					continuousEdge("B", "output", "D", "a"),
					continuousEdge("C", "output", "D", "b"),
				},
				rootWithStrata(
					stratum(ir.Member{NodeKey: new("A")}),
					stratum(ir.Member{NodeKey: new("B")}, ir.Member{NodeKey: new("C")}),
					stratum(ir.Member{NodeKey: new("D")}),
				),
			)
			s := build(prog)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
			Expect(nodeD.NextCalled).To(Equal(1))
		})

		It(
			"Should not propagate when no edge targets the source's changed param",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeA.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B")},
					nil,
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeA.NextCalled).To(Equal(1))
				Expect(nodeB.NextCalled).To(Equal(0))
			},
		)
	})

	Describe("Conditional edge semantics", func() {
		It(
			"Should fire every cycle while the source stays truthy",
			func(ctx SpecContext) {
				nodeA := mock("A", true)
				nodeA.OnNext = func(c node.Context) { c.MarkSelfChanged() }
				nodeB := mock("B")
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B")},
					[]ir.Edge{conditionalEdge("A", "output", "B", "in")},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				tickAt(ctx, s, 2*telem.Microsecond)
				tickAt(ctx, s, 3*telem.Microsecond)
				Expect(nodeB.NextCalled).To(Equal(3))
			},
		)

		It(
			"Should stop firing when the source transitions from truthy to falsy",
			func(ctx SpecContext) {
				nodeA := mock("A", true)
				nodeA.OnNext = func(c node.Context) { c.MarkSelfChanged() }
				nodeB := mock("B")
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B")},
					[]ir.Edge{conditionalEdge("A", "output", "B", "in")},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeB.NextCalled).To(Equal(1))

				nodeA.OutputTruthy[0] = false
				tickAt(ctx, s, 2*telem.Microsecond)
				Expect(nodeB.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should keep continuous edges unaffected by source truthiness",
			func(ctx SpecContext) {
				// Source is not marked truthy; a continuous edge must still
				// propagate the change.
				nodeA := mock("A")
				nodeB := mock("B")
				nodeA.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B")},
					[]ir.Edge{continuousEdge("A", "output", "B", "in")},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeB.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should fire each conditional edge independently per param truthiness",
			func(ctx SpecContext) {
				// A declares two outputs ("x", "y"); only "x" (ordinal 0) is
				// truthy. Both fire MarkChanged but only the conditional edge
				// from "x" propagates.
				nodeA := mock("A", true, false)
				nodeB := mock("B")
				nodeC := mock("C")
				nodeA.OnNext = func(ctx node.Context) {
					ctx.MarkChanged(0)
					ctx.MarkChanged(1)
				}
				prog := programOf(
					[]ir.Node{irNode("A", "x", "y"), irNode("B"), irNode("C")},
					[]ir.Edge{
						conditionalEdge("A", "x", "B", "in"),
						conditionalEdge("A", "y", "C", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(
							ir.Member{NodeKey: new("B")},
							ir.Member{NodeKey: new("C")},
						),
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeB.NextCalled).To(Equal(1))
				Expect(nodeC.NextCalled).To(Equal(0))
			},
		)
	})

	Describe("Self-changed replay", func() {
		It(
			"Should stop replaying once the node no longer marks itself",
			func(ctx SpecContext) {
				nodeA := mock("A")
				callCount := 0
				nodeA.OnNext = func(c node.Context) {
					callCount++
					if callCount <= 2 {
						c.MarkSelfChanged()
					}
				}
				// trigger fires a single change into A on cycle 1, then
				// stays quiet. A's self-marking should drive the next two
				// replays on its own; once it stops marking, the scheduler
				// must not replay again.
				trigger := mock("trigger")
				trigger.SuppressAutoMark = true
				triggerFired := false
				trigger.OnNext = func(c node.Context) {
					if !triggerFired {
						c.MarkChanged(0)
						triggerFired = true
					}
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "kick"), irNode("A")},
					[]ir.Edge{continuousEdge("trigger", "kick", "A", "in")},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("trigger")}),
						stratum(ir.Member{NodeKey: new("A")}),
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				) // initial run, marks self
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				) // replay, marks self
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				) // replay, stops marking
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 4 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				) // should not replay
				Expect(nodeA.NextCalled).To(Equal(3))
			},
		)

		It("Should clear self-changed on deactivation", func(ctx SpecContext) {
			// Set up a sequential scope with two members. The first member
			// contains a node that self-marks; after a transition, the
			// old member is deactivated and the self-changed should be
			// cleared.
			mock("trigger", true)
			stageNode := mock("stage_node", true)
			mock("second_node")
			triggerFired := false
			stageNode.OnNext = func(c node.Context) {
				c.MarkSelfChanged()
				if !triggerFired {
					triggerFired = true
					c.MarkChanged(0)
				}
			}

			first := parallelScope(
				"first",
				stratum(ir.Member{NodeKey: new("stage_node")}),
			)
			second := parallelScope(
				"second",
				stratum(ir.Member{NodeKey: new("second_node")}),
			)
			main := sequentialScope("main",
				[]ir.Member{{Scope: &first}, {Scope: &second}},
				ir.Transition{
					On:     ir.Handle{Node: "stage_node", Param: "done"},
					Kind:   ir.EdgeKindConditional,
					Target: stepKeyTarget("second"),
				},
			)
			triggerH := ir.Handle{Node: "trigger", Param: "output"}
			main.Activations = []ir.Activation{
				{On: triggerH, Kind: ir.EdgeKindConditional},
			}

			prog := programOf(
				[]ir.Node{
					irNode("trigger", "output"),
					irNode("stage_node", "done"),
					irNode("second_node"),
				},
				nil,
				rootScope(
					ir.Member{NodeKey: new("trigger")},
					ir.Member{Scope: new(main)},
				),
			)
			s := build(prog)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
			// stage_node ran once during activation, self-marked, then
			// transition fired. On the next cycle, with "first"
			// deactivated, stage_node's selfChanged should have been
			// cleared, so it should not re-run.
			prior := stageNode.NextCalled
			tickAt(ctx, s, 2*telem.Microsecond)
			Expect(stageNode.NextCalled).To(Equal(prior))
		})
	})

	Describe("NextDeadline", func() {
		It(
			"Should return TimeSpanMax when no node sets a deadline",
			func(ctx SpecContext) {
				mock("A")
				prog := programOf(
					[]ir.Node{irNode("A")},
					nil,
					rootScope(ir.Member{NodeKey: new("A")}),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(s.NextDeadline()).To(Equal(telem.TimeSpanMax))
			},
		)

		It(
			"Should reset to TimeSpanMax between cycles when no node re-sets it",
			func(ctx SpecContext) {
				nodeA := mock("A")
				call := 0
				nodeA.OnNext = func(c node.Context) {
					call++
					c.MarkSelfChanged()
					if call == 1 {
						c.SetDeadline(telem.Second)
					}
				}
				prog := programOf(
					[]ir.Node{irNode("A")},
					nil,
					rootScope(ir.Member{NodeKey: new("A")}),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(s.NextDeadline()).To(Equal(telem.Second))
				tickAt(ctx, s, 2*telem.Microsecond)
				Expect(s.NextDeadline()).To(Equal(telem.TimeSpanMax))
			},
		)

		It(
			"Should track deadlines from nodes inside an active gated scope",
			func(ctx SpecContext) {
				mock("trigger", true)
				stageNode := mock("stage_node")
				stageNode.OnNext = func(c node.Context) { c.SetDeadline(2 * telem.Second) }
				act := ir.Handle{Node: "trigger", Param: "output"}
				gated := parallelScope(
					"stage",
					stratum(ir.Member{NodeKey: new("stage_node")}),
				)
				gated.Activations = []ir.Activation{
					{On: act, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "output"), irNode("stage_node")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(gated)},
					),
				)
				s := build(prog)
				tickAt(ctx, s, telem.Microsecond)
				Expect(s.NextDeadline()).To(Equal(2 * telem.Second))
			},
		)
	})

	Describe("Error handling", func() {
		It(
			"Should continue executing remaining members after a node reports an error",
			func(ctx SpecContext) {
				errA := errors.New("boom-A")
				nodeA := mock("A")
				nodeB := mock("B")
				nodeC := mock("C")
				nodeA.OnNext = func(c node.Context) { c.ReportError(errA) }
				prog := programOf(
					[]ir.Node{irNode("A"), irNode("B"), irNode("C")},
					nil,
					rootWithStrata(
						stratum(
							ir.Member{NodeKey: new("A")},
							ir.Member{NodeKey: new("B")},
							ir.Member{NodeKey: new("C")},
						),
					),
				)
				s := build(prog)
				h := &MockErrorHandler{}
				s.SetErrorHandler(h)
				tickAt(ctx, s, telem.Microsecond)
				Expect(nodeB.NextCalled).To(Equal(1))
				Expect(nodeC.NextCalled).To(Equal(1))
				Expect(h.Errors).To(HaveLen(1))
				Expect(h.Errors[0].NodeKey).To(Equal("A"))
			},
		)

		It("Should accumulate multiple errors across a cycle", func(ctx SpecContext) {
			errA := errors.New("boom-A")
			errB := errors.New("boom-B")
			mock("A").OnNext = func(c node.Context) { c.ReportError(errA) }
			mock("B").OnNext = func(c node.Context) { c.ReportError(errB) }
			prog := programOf(
				[]ir.Node{irNode("A"), irNode("B")},
				nil,
				rootScope(ir.Member{NodeKey: new("A")}, ir.Member{NodeKey: new("B")}),
			)
			s := build(prog)
			h := &MockErrorHandler{}
			s.SetErrorHandler(h)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
			Expect(h.Errors).To(HaveLen(2))
		})

		It(
			"Should swallow errors silently when no handler is configured",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeA.OnNext = func(c node.Context) { c.ReportError(errors.New("dropped")) }
				prog := programOf(
					[]ir.Node{irNode("A")},
					nil,
					rootScope(ir.Member{NodeKey: new("A")}),
				)
				s := build(prog)
				Expect(func() {
					tickAt(ctx, s, telem.Microsecond)
				}).ToNot(Panic())
				Expect(nodeA.NextCalled).To(Equal(1))
			},
		)
	})

	Describe("Edge cases", func() {
		It("Should accept zero elapsed time", func(ctx SpecContext) {
			nodeA := mock("A")
			prog := programOf(
				[]ir.Node{irNode("A")},
				nil,
				rootScope(ir.Member{NodeKey: new("A")}),
			)
			s := build(prog)
			s.Next(ctx, node.Cycle{Elapsed: 0, Reason: node.ReasonTimerTick})
			Expect(nodeA.NextCalled).To(Equal(1))
			Expect(nodeA.ElapsedValues[0]).To(Equal(telem.TimeSpan(0)))
		})

		It("Should pass through ReasonChannelInput", func(ctx SpecContext) {
			var received node.RunReason
			nodeA := mock("A")
			nodeA.OnNext = func(c node.Context) { received = c.Reason }
			prog := programOf(
				[]ir.Node{irNode("A")},
				nil,
				rootScope(ir.Member{NodeKey: new("A")}),
			)
			s := build(prog)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonChannelInput},
			)
			Expect(received).To(Equal(node.ReasonChannelInput))
		})

		It("Should return the highest stamp its nodes reserved", func(ctx SpecContext) {
			var firstA, firstB telem.TimeStamp
			nodeA := mock("A")
			nodeA.OnNext = func(c node.Context) { firstA = c.ReserveStamps(2) }
			nodeB := mock("B")
			nodeB.OnNext = func(c node.Context) { firstB = c.ReserveStamps(3) }
			prog := programOf(
				[]ir.Node{irNode("A"), irNode("B")},
				nil,
				rootScope(ir.Member{NodeKey: new("A")}, ir.Member{NodeKey: new("B")}),
			)
			s := build(prog)
			highest := s.Next(ctx, node.Cycle{Now: 100, Reason: node.ReasonTimerTick})
			Expect(firstA).To(Equal(telem.TimeStamp(100)))
			Expect(firstB).To(Equal(telem.TimeStamp(102)))
			Expect(highest).To(Equal(telem.TimeStamp(104)))
		})

		It("Should restart reservations at each cycle's stamp", func(ctx SpecContext) {
			var first telem.TimeStamp
			nodeA := mock("A")
			nodeA.OnNext = func(c node.Context) {
				first = c.ReserveStamps(5)
				c.MarkSelfChanged()
			}
			prog := programOf(
				[]ir.Node{irNode("A")},
				nil,
				rootScope(ir.Member{NodeKey: new("A")}),
			)
			s := build(prog)
			s.Next(ctx, node.Cycle{Now: 100, Reason: node.ReasonTimerTick})
			highest := s.Next(ctx, node.Cycle{Now: 200, Reason: node.ReasonTimerTick})
			Expect(first).To(Equal(telem.TimeStamp(200)))
			Expect(highest).To(Equal(telem.TimeStamp(204)))
		})

		It("Should return zero when no node reserves a stamp", func(ctx SpecContext) {
			mock("A")
			prog := programOf(
				[]ir.Node{irNode("A")},
				nil,
				rootScope(ir.Member{NodeKey: new("A")}),
			)
			s := build(prog)
			Expect(
				s.Next(ctx, node.Cycle{Now: 100, Reason: node.ReasonTimerTick}),
			).To(Equal(telem.TimeStamp(0)))
		})

		It("Should tolerate a self-loop edge in phase 0", func(ctx SpecContext) {
			nodeA := mock("A")
			nodeA.OnNext = markOnNext
			prog := programOf(
				[]ir.Node{irNode("A", "output")},
				[]ir.Edge{continuousEdge("A", "output", "A", "in")},
				rootScope(ir.Member{NodeKey: new("A")}),
			)
			s := build(prog)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
			// Phase 0 is unconditional, so A ran once. The self-loop adds
			// A to `changed`, but `changed` is cleared at cycle end, and
			// there is no higher phase to re-run into.
			Expect(nodeA.NextCalled).To(Equal(1))
		})

		It("Should tolerate an empty sequential scope", func(ctx SpecContext) {
			trigger := mock("trigger", true)
			main := ir.Scope{
				Key:      "main",
				Mode:     ir.ScopeModeSequential,
				Liveness: ir.LivenessGated,
			}
			triggerH := ir.Handle{Node: "trigger", Param: "output"}
			main.Activations = []ir.Activation{
				{On: triggerH, Kind: ir.EdgeKindConditional},
			}
			prog := programOf(
				[]ir.Node{irNode("trigger", "output")},
				nil,
				rootScope(
					ir.Member{NodeKey: new("trigger")},
					ir.Member{Scope: new(main)},
				),
			)
			s := build(prog)
			Expect(func() {
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
			}).ToNot(Panic())
			Expect(trigger.NextCalled).To(Equal(1))
		})
	})

	Describe("Complex graph and sequence interactions", func() {
		It(
			"Should not re-activate an already-active gated scope on a subsequent cycle",
			func(ctx SpecContext) {
				trigger := mock("trigger", true)
				trigger.OnNext = func(c node.Context) { c.MarkSelfChanged() }
				stageNode := mock("stage_node")
				act := ir.Handle{Node: "trigger", Param: "output"}
				gated := parallelScope(
					"stage",
					stratum(ir.Member{NodeKey: new("stage_node")}),
				)
				gated.Activations = []ir.Activation{
					{On: act, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "output"), irNode("stage_node")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(gated)},
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(stageNode.ResetCalled).To(Equal(1))
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(stageNode.ResetCalled).To(Equal(1))
			},
		)

		It("Should keep two top-level sequences independent", func(ctx SpecContext) {
			mock("trigger_a", true)
			mock("trigger_b")
			a := mock("A")
			b := mock("B")
			// trigger_b stays falsy — only `a` should activate.
			stageA := parallelScope("stage_a", stratum(ir.Member{NodeKey: new("A")}))
			actA := ir.Handle{Node: "trigger_a", Param: "output"}
			stageA.Activations = []ir.Activation{
				{On: actA, Kind: ir.EdgeKindConditional},
			}
			stageB := parallelScope("stage_b", stratum(ir.Member{NodeKey: new("B")}))
			actB := ir.Handle{Node: "trigger_b", Param: "output"}
			stageB.Activations = []ir.Activation{
				{On: actB, Kind: ir.EdgeKindConditional},
			}
			prog := programOf(
				[]ir.Node{
					irNode("trigger_a", "output"),
					irNode("trigger_b", "output"),
					irNode("A"),
					irNode("B"),
				},
				nil,
				rootScope(
					ir.Member{NodeKey: new("trigger_a")},
					ir.Member{NodeKey: new("trigger_b")},
					ir.Member{Scope: new(stageA)},
					ir.Member{Scope: new(stageB)},
				),
			)
			s := build(prog)
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
			Expect(a.NextCalled).To(Equal(1))
			Expect(b.NextCalled).To(Equal(0))
		})

		It(
			"Should mix continuous and conditional edges in a single graph",
			func(ctx SpecContext) {
				nodeA := mock("A", true, true)
				nodeB := mock("B")
				nodeC := mock("C")
				nodeA.OnNext = func(c node.Context) {
					c.MarkChanged(0)
					c.MarkChanged(1)
				}
				prog := programOf(
					[]ir.Node{irNode("A", "data", "trigger"), irNode("B"), irNode("C")},
					[]ir.Edge{
						continuousEdge("A", "data", "B", "in"),
						conditionalEdge("A", "trigger", "C", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(
							ir.Member{NodeKey: new("B")},
							ir.Member{NodeKey: new("C")},
						),
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeB.NextCalled).To(Equal(1))
				Expect(nodeC.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should not re-fire a once entry node when its scope re-activates",
			func(ctx SpecContext) {
				// Trigger marks on cycles 1 and 3; each mark activates main.
				trigger := mock("trigger", true)
				trigger.SuppressAutoMark = true
				once := mock("once_node", true)
				cycle := 0
				trigger.OnNext = func(c node.Context) {
					cycle++
					c.MarkSelfChanged()
					if cycle == 1 || cycle == 3 {
						c.MarkChanged(0)
					}
				}
				first := parallelScope(
					"first",
					stratum(ir.Member{NodeKey: new("once_node")}),
				)
				main := sequentialScope("main",
					[]ir.Member{{Scope: &first}},
					ir.Transition{
						On:     ir.Handle{Node: "once_node", Param: "output"},
						Kind:   ir.EdgeKindConditional,
						Target: exitTarget(),
					},
				)
				main.Activations = []ir.Activation{{
					On:   ir.Handle{Node: "trigger", Param: "output"},
					Kind: ir.EdgeKindConditional,
				}}
				// An entry node feeding a stateful variable's f0 is a once node.
				register := ir.Node{
					Key:    "reg",
					Type:   "stateful_variable",
					Inputs: types.Params{{Name: "f0"}},
				}
				mock("reg")
				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("once_node", "output"),
						register,
					},
					[]ir.Edge{{
						Source: ir.Handle{Node: "once_node", Param: "output"},
						Target: ir.Handle{Node: "reg", Param: "f0"},
						Kind:   ir.EdgeKindContinuous,
					}},
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				for i := 1; i <= 3; i++ {
					s.Next(ctx, node.Cycle{
						Elapsed: telem.TimeSpan(i) * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					})
				}
				Expect(once.ResetCalled).To(Equal(2), "main activated twice")
				Expect(once.NextCalled).To(Equal(1), "a once node never re-fires")
			},
		)

		It(
			"Should reset sequence members when reactivated after an exit",
			func(ctx SpecContext) {
				// Trigger marks on cycles 1 and 3; each mark activates main,
				// which runs first_node and exits in the same cycle.
				trigger := mock("trigger", true)
				trigger.SuppressAutoMark = true
				firstNode := mock("first_node", true)
				cycle := 0
				trigger.OnNext = func(c node.Context) {
					cycle++
					c.MarkSelfChanged()
					if cycle == 1 || cycle == 3 {
						c.MarkChanged(0)
					}
				}
				first := parallelScope(
					"first",
					stratum(ir.Member{NodeKey: new("first_node")}),
				)
				main := sequentialScope("main",
					[]ir.Member{{Scope: &first}},
					ir.Transition{
						On:     ir.Handle{Node: "first_node", Param: "output"},
						Kind:   ir.EdgeKindConditional,
						Target: exitTarget(),
					},
				)
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("first_node", "output"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				) // activate + run + exit
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				) // no mark, no action
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				) // re-activate + run + exit
				// Two activations ⇒ two Reset calls on first_node.
				Expect(firstNode.ResetCalled).To(Equal(2))
			},
		)
	})

	Describe("Transitions gated on fresh output marks", func() {
		// Sequential transitions must fire only when the source node
		// called MarkChanged with a truthy output this cycle. Nodes whose
		// output cache stays truthy across cycles (e.g., wait, interval,
		// latched comparisons) must not drive repeated transitions after
		// their one-shot announcement. This mirrors the conditional-edge
		// firing semantic of the pre-Scope scheduler.
		It(
			"Should not fire a transition when the source is truthy but never called MarkChanged",
			func(ctx SpecContext) {
				// Minimal repro. The sequence "main" has a single member
				// "body" and a single transition whose on-handle is a latch
				// node external to the sequence. The latch is constructed
				// truthy (ParamTruthy.Add("output")) but suppresses the
				// auto-mark behavior, so its IsOutputTruthy returns true
				// forever while MarkChanged is never called. A correctly
				// gated scheduler must not fire the transition.
				mock("trigger", true)
				latch := mock("latch", true)
				latch.SuppressAutoMark = true
				worker := mock("worker")
				worker.OnNext = func(c node.Context) { c.MarkSelfChanged() }

				body := parallelScope(
					"body",
					stratum(ir.Member{NodeKey: new("worker")}),
				)
				main := sequentialScope("main", []ir.Member{
					{Scope: &body},
				}, ir.Transition{
					On:     ir.Handle{Node: "latch", Param: "output"},
					Kind:   ir.EdgeKindConditional,
					Target: exitTarget(),
				})
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}

				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("latch", "output"),
						irNode("worker"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{NodeKey: new("latch")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)

				// Main must remain active: the transition's source was
				// never MarkChanged, so the exit must not have fired.
				Expect(mocks["worker"].NextCalled).To(Equal(1))
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(mocks["worker"].NextCalled).To(Equal(2))
			},
		)

		It(
			"Should not re-fire a transition on a later cycle when the source stays truthy but only marked on the first cycle",
			func(ctx SpecContext) {
				// Covers the integration-level wait/interval regression:
				// a node calls MarkChanged on its first firing and stays
				// truthy across subsequent cycles without re-marking. The
				// scheduler must fire the transition exactly once (on the
				// cycle MarkChanged was called), not again on later cycles
				// where the on-handle is still truthy.
				mock("trigger", true)
				latch := mock("latch", true)
				latch.SuppressAutoMark = true
				marks := 0
				latch.OnNext = func(c node.Context) {
					marks++
					c.MarkSelfChanged()
					if marks == 1 {
						c.MarkChanged(0)
					}
				}
				mock("worker_a")
				workerB := mock("worker_b")
				workerB.OnNext = func(c node.Context) { c.MarkSelfChanged() }

				a := parallelScope("a", stratum(ir.Member{NodeKey: new("worker_a")}))
				b := parallelScope("b", stratum(ir.Member{NodeKey: new("worker_b")}))
				main := sequentialScope("main", []ir.Member{
					{Scope: &a},
					{Scope: &b},
				}, ir.Transition{
					On:     ir.Handle{Node: "latch", Param: "output"},
					Kind:   ir.EdgeKindConditional,
					Target: stepKeyTarget("b"),
				})
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}

				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("latch", "output"),
						irNode("worker_a"),
						irNode("worker_b"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{NodeKey: new("latch")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)

				// Cycle 1: main activates at "a"; latch calls MarkChanged
				// once so the transition fires → b becomes active. worker_b
				// runs this cycle; worker_a runs exactly once (before the
				// transition).
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(mocks["worker_a"].NextCalled).To(Equal(1))
				Expect(mocks["worker_b"].NextCalled).To(Equal(1))

				// Cycle 2: latch is still truthy but did NOT MarkChanged.
				// The transition's on-handle is external to main (owner=-1),
				// so it is still evaluated each cycle. It must NOT re-fire.
				// worker_b keeps running; worker_a must not be re-activated.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(mocks["worker_a"].NextCalled).To(Equal(1))
				Expect(mocks["worker_b"].NextCalled).To(Equal(2))

				// Cycle 3: same invariant.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(mocks["worker_a"].NextCalled).To(Equal(1))
				Expect(mocks["worker_b"].NextCalled).To(Equal(3))
			},
		)

		It(
			"Should fire a transition again when the source freshly marks changed on a later cycle",
			func(ctx SpecContext) {
				// Positive companion test: ensure the gating change does
				// not break the case where a source marks changed anew on a
				// later cycle. The transition must fire on that cycle.
				mock("trigger", true)
				latch := mock("latch")
				latch.SuppressAutoMark = true
				cycle := 0
				latch.OnNext = func(c node.Context) {
					cycle++
					c.MarkSelfChanged()
					if cycle == 2 {
						latch.SetTruthy(0)
						c.MarkChanged(0)
					}
				}
				mock("worker_a")
				mock("worker_b")

				a := parallelScope("a", stratum(ir.Member{NodeKey: new("worker_a")}))
				b := parallelScope("b", stratum(ir.Member{NodeKey: new("worker_b")}))
				main := sequentialScope("main", []ir.Member{
					{Scope: &a},
					{Scope: &b},
				}, ir.Transition{
					On:     ir.Handle{Node: "latch", Param: "output"},
					Kind:   ir.EdgeKindConditional,
					Target: stepKeyTarget("b"),
				})
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}

				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("latch", "output"),
						irNode("worker_a"),
						irNode("worker_b"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{NodeKey: new("latch")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				// Cycle 1: latch does not mark; transition does not fire.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(mocks["worker_b"].NextCalled).To(Equal(0))
				// Cycle 2: latch marks; transition fires → worker_b runs.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(mocks["worker_b"].NextCalled).To(Equal(1))
			},
		)
	})

	Describe("Convergence bound", func() {
		It(
			"Should not infinite-loop if a transition's on-handle stays truthy and owner stays active",
			func(ctx SpecContext) {
				// Construct a sequence where the transition targets the same
				// member that contains its on-handle. Under normal semantics
				// the transition would fire, reactivate the same member, and
				// re-fire. The convergence bound must keep this from looping
				// forever within a cycle.
				mock("trigger", true)
				loopNode := mock("loop_node", true)
				loop := parallelScope(
					"loop",
					stratum(ir.Member{NodeKey: new("loop_node")}),
				)
				main := sequentialScope("main",
					[]ir.Member{{Scope: &loop}},
					ir.Transition{
						On:     ir.Handle{Node: "loop_node", Param: "output"},
						Kind:   ir.EdgeKindConditional,
						Target: stepKeyTarget("loop"),
					},
				)
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("loop_node", "output"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				done := make(chan struct{})
				go func() {
					s.Next(
						ctx,
						node.Cycle{
							Elapsed: telem.Microsecond,
							Reason:  node.ReasonTimerTick,
						},
					)
					close(done)
				}()
				Eventually(done).Should(BeClosed())
				// Bounded iterations: loop_node executed more than once
				// (cascade occurred), but not an unbounded number.
				Expect(loopNode.NextCalled).To(BeNumerically(">=", 1))
				Expect(loopNode.NextCalled).To(BeNumerically("<=", 10))
			},
		)
	})

	Describe("Settle passes", func() {
		DescribeTable(
			"Should run a scope in the cycle of a start from a node after it",
			func(ctx SpecContext, path ...string) {
				late := mock("late", true)
				late.SuppressAutoMark = true
				late.OnNext = func(c node.Context) {
					if late.NextCalled == 1 {
						c.MarkChanged(0)
					}
				}
				inner := mock("inner")
				child := alwaysScope("child", stratum(ir.Member{NodeKey: new("inner")}))
				gated := parallelScope("gated", stratum(ir.Member{Scope: &child}))
				gated.Activations = []ir.Activation{{
					On:   ir.Handle{Node: "late", Param: "output"},
					Kind: ir.EdgeKindConditional,
					Path: path,
				}}
				s := build(programOf(
					[]ir.Node{irNode("late", "output"), irNode("inner")},
					nil,
					rootScope(
						ir.Member{Scope: &gated},
						ir.Member{NodeKey: new("late")},
					),
				))
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(inner.NextCalled).To(Equal(1))
			},
			Entry("at the top"),
			Entry("at a member", "child"),
		)

		It(
			"Should re-run an already-visited node when a later node writes back to it",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				// Each node marks only on its first run so the re-pass converges.
				nodeA.OnNext = func(ctx node.Context) {
					if nodeA.NextCalled == 1 {
						ctx.MarkChanged(0)
					}
				}
				nodeB.OnNext = func(ctx node.Context) {
					if nodeB.NextCalled == 1 {
						ctx.MarkChanged(0)
					}
				}
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B", "output")},
					[]ir.Edge{
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("B", "output", "A", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				// B's backward write lands on already-visited A, forcing a second
				// pass within the same cycle.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(mocks["A"].NextCalled).To(Equal(2))
				// B's pass-1 run consumed its flag; no fresh mark, no re-run.
				Expect(mocks["B"].NextCalled).To(Equal(1))
				// The re-pass does not leak into the next cycle.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(mocks["A"].NextCalled).To(Equal(3))
				Expect(mocks["B"].NextCalled).To(Equal(1))
			},
		)

		DescribeTable(
			"Should run a node again when the channel of an input changes",
			func(ctx SpecContext, channels types.Channels, runs int) {
				m := mock("target")
				mock("alias").OnNext = func(ctx node.Context) { ctx.MarkChanged(0) }
				target := irNode("target")
				target.Channels = channels
				target.Inputs = types.Params{
					{Name: "channel", Type: types.Chan(types.U8())},
				}
				s := build(programOf(
					[]ir.Node{target, irNode("alias", "output")},
					[]ir.Edge{continuousEdge("alias", "output", "target", "channel")},
					rootWithStrata(stratum(
						ir.Member{NodeKey: new("target")},
						ir.Member{NodeKey: new("alias")},
					)),
				))
				s.Next(ctx, node.Cycle{
					Elapsed: telem.Microsecond,
					Reason:  node.ReasonTimerTick,
				})
				Expect(m.NextCalled).To(Equal(runs))
			},
			Entry("if it reads a channel",
				types.Channels{Read: map[uint32]string{1: "ch"}}, 2),
			Entry("but not if it only writes",
				types.Channels{Write: map[uint32]string{1: "ch"}}, 1),
		)

		It(
			"Should run the node that holds the channel of an alias at once",
			func(ctx SpecContext) {
				var order []string
				record := func(key string) func(node.Context) {
					return func(node.Context) { order = append(order, key) }
				}
				mock("alias").OnNext = record("alias")
				mock("reader").OnNext = record("reader")
				mock("after").OnNext = record("after")
				mock("rebind").OnNext = func(ctx node.Context) {
					order = append(order, "rebind")
					ctx.MarkChanged(0)
					ctx.MarkChanged(1)
				}
				alias := irNode("alias", "output")
				alias.Type = "variable"
				alias.Outputs[0].Type = types.Chan(types.U8())
				prog := programOf(
					[]ir.Node{
						alias,
						irNode("rebind", "key", "done"),
						irNode("reader"),
						irNode("after"),
					},
					[]ir.Edge{
						continuousEdge("rebind", "key", "alias", "f1"),
						continuousEdge("rebind", "done", "after", "in"),
					},
					rootWithStrata(
						stratum(
							ir.Member{NodeKey: new("alias")},
							ir.Member{NodeKey: new("rebind")},
							ir.Member{NodeKey: new("reader")},
						),
						stratum(ir.Member{NodeKey: new("after")}),
					),
				)
				build(prog).Next(ctx, node.Cycle{
					Elapsed: telem.Microsecond,
					Reason:  node.ReasonTimerTick,
				})
				Expect(order).To(Equal(
					[]string{"alias", "rebind", "alias", "reader", "after"},
				))
			},
		)

		It(
			"Should not re-pass when a conditional backward edge stays falsy",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeA.OnNext = markOnNext
				nodeB.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B", "output")},
					[]ir.Edge{
						continuousEdge("A", "output", "B", "in"),
						conditionalEdge("B", "output", "A", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				// B marks its falsy output each run; the gated backward edge
				// never lands the change, so each cycle stays a single pass.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeA.NextCalled).To(Equal(1))
				Expect(nodeB.NextCalled).To(Equal(1))
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeA.NextCalled).To(Equal(2))
				Expect(nodeB.NextCalled).To(Equal(2))
			},
		)

		It(
			"Should not re-pass when a node marks itself through a self-loop",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeA.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{irNode("A", "output")},
					[]ir.Edge{continuousEdge("A", "output", "A", "in")},
					rootScope(ir.Member{NodeKey: new("A")}),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeA.NextCalled).To(Equal(1))
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeA.NextCalled).To(Equal(2))
			},
		)

		It(
			"Should bound settle passes for a mutually-marking cycle",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeA.OnNext = markOnNext
				nodeB.OnNext = markOnNext
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("B", "output")},
					[]ir.Edge{
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("B", "output", "A", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
					),
				)
				s := build(prog)
				done := make(chan struct{})
				go func() {
					s.Next(
						ctx,
						node.Cycle{
							Elapsed: telem.Microsecond,
							Reason:  node.ReasonTimerTick,
						},
					)
					close(done)
				}()
				Eventually(done).Should(BeClosed())
				// Every pass unsettles, so the cycle runs to the bound of
				// node-count + 1 passes and stops.
				Expect(nodeA.NextCalled).To(Equal(3))
				Expect(nodeB.NextCalled).To(Equal(3))
			},
		)

		It(
			"Should run the next sequential step on the settle pass so it observes prior writes",
			func(ctx SpecContext) {
				var order []string
				trigger := mock("trigger", true)
				nodeV := mock("V")
				firstNode := mock("first_node", true)
				secondNode := mock("second_node")
				trigger.OnNext = func(node.Context) { order = append(order, "trigger") }
				nodeV.OnNext = func(node.Context) { order = append(order, "V") }
				firstNode.OnNext = func(node.Context) { order = append(order, "first") }
				secondNode.OnNext = func(node.Context) { order = append(order, "second") }
				first := parallelScope(
					"first",
					stratum(ir.Member{NodeKey: new("first_node")}),
				)
				second := parallelScope(
					"second",
					stratum(ir.Member{NodeKey: new("second_node")}),
				)
				main := sequentialScope("main", []ir.Member{
					{Scope: &first},
					{Scope: &second},
				}, ir.Transition{
					On:     ir.Handle{Node: "first_node", Param: "output"},
					Kind:   ir.EdgeKindConditional,
					Target: stepKeyTarget("second"),
				})
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("V"),
						irNode("first_node", "output"),
						irNode("second_node"),
					},
					// first_node writes back to V, which ran earlier in the pass.
					[]ir.Edge{continuousEdge("first_node", "output", "V", "in")},
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{NodeKey: new("V")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				// The transition fires on pass 1, but second_node waits for the
				// settle pass and runs after V has absorbed first_node's write.
				// The entry trigger does not re-run on the settle pass.
				Expect(order).To(Equal([]string{
					"trigger", "V", "first", "V", "second",
				}))
				Expect(firstNode.NextCalled).To(Equal(1))
				Expect(secondNode.NextCalled).To(Equal(1))
			},
		)
	})

	Describe("Entry node one-shot", func() {
		It(
			"Should run an entry node once per activation across cycles",
			func(ctx SpecContext) {
				nodeA := mock("A")
				prog := programOf(
					[]ir.Node{irNode("A")},
					nil,
					rootScope(ir.Member{NodeKey: new("A")}),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeA.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should keep dispatching a non-entry stratum-0 node every cycle",
			func(ctx SpecContext) {
				reader := mock("reader")
				n := irNode("reader", "output")
				// A channel read makes the node non-entry.
				n.Channels = types.Channels{Read: map[uint32]string{1: "ch"}}
				prog := programOf(
					[]ir.Node{n},
					nil,
					rootScope(ir.Member{NodeKey: new("reader")}),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(reader.NextCalled).To(Equal(3))
			},
		)

		It(
			"Should replay an entry node that marks itself",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeA.OnNext = func(c node.Context) { c.MarkSelfChanged() }
				prog := programOf(
					[]ir.Node{irNode("A")},
					nil,
					rootScope(ir.Member{NodeKey: new("A")}),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeA.NextCalled).To(Equal(3))
			},
		)

		It(
			"Should re-fire an entry node when its scope re-activates",
			func(ctx SpecContext) {
				trigger := mock("trigger", true)
				trigger.SuppressAutoMark = true
				// Marks on cycles 1 and 3; self-marks keep the trigger running.
				trigger.OnNext = func(c node.Context) {
					c.MarkSelfChanged()
					if trigger.NextCalled == 1 || trigger.NextCalled == 3 {
						c.MarkChanged(0)
					}
				}
				entryNode := mock("A", true)
				first := parallelScope("first", stratum(ir.Member{NodeKey: new("A")}))
				main := sequentialScope("main",
					[]ir.Member{{Scope: &first}},
					ir.Transition{
						On:     ir.Handle{Node: "A", Param: "output"},
						Kind:   ir.EdgeKindConditional,
						Target: exitTarget(),
					},
				)
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "output"), irNode("A", "output")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				// Cycle 1: main activates; A runs once and exits the sequence.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(entryNode.NextCalled).To(Equal(1))
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(entryNode.NextCalled).To(Equal(1))
				// Cycle 3: main re-activates; the reset lets A fire again.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(entryNode.NextCalled).To(Equal(2))
			},
		)

		It(
			"Should run an entry sequential flow-step once while the step stays active",
			func(ctx SpecContext) {
				mock("trigger", true)
				step := mock("step")
				main := sequentialScope("main", []ir.Member{{NodeKey: new("step")}})
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "output"), irNode("step")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(step.NextCalled).To(Equal(1))
			},
		)
	})

	// A node's pending-change flag is consumed when it runs; settle passes
	// must not re-dispatch side-effecting nodes without a fresh mark.
	Describe("Change-flag consumption", func() {
		// markOnce configures m to announce output 0 only on its first run.
		markOnce := func(m *MockNode) {
			m.OnNext = func(ctx node.Context) {
				if m.NextCalled == 1 {
					ctx.MarkChanged(0)
				}
			}
		}

		It(
			"Should dispatch a marked node once despite an unrelated re-pass",
			func(ctx SpecContext) {
				trigger := mock("trigger")
				worker := mock("worker")
				nodeA := mock("A")
				nodeB := mock("B")
				markOnce(trigger)
				markOnce(nodeA)
				markOnce(nodeB)
				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("worker"),
						irNode("A", "output"),
						irNode("B", "output"),
					},
					[]ir.Edge{
						continuousEdge("trigger", "output", "worker", "in"),
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("B", "output", "A", "in"),
					},
					rootWithStrata(
						stratum(
							ir.Member{NodeKey: new("trigger")},
							ir.Member{NodeKey: new("A")},
						),
						stratum(
							ir.Member{NodeKey: new("worker")},
							ir.Member{NodeKey: new("B")},
						),
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				// A's re-run proves a second pass happened.
				Expect(nodeA.NextCalled).To(Equal(2))
				Expect(worker.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should dispatch chain nodes once per mark across settle passes",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeC := mock("C")
				markOnce(nodeA)
				markOnce(nodeB)
				markOnce(nodeC)
				prog := programOf(
					[]ir.Node{
						irNode("A", "output"),
						irNode("B", "output"),
						irNode("C", "output"),
					},
					[]ir.Edge{
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("B", "output", "C", "in"),
						continuousEdge("C", "output", "A", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
						stratum(ir.Member{NodeKey: new("C")}),
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeA.NextCalled).To(Equal(2))
				Expect(nodeB.NextCalled).To(Equal(1))
				Expect(nodeC.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should fire a stage's one-shot-triggered node once per activation",
			func(ctx SpecContext) {
				mock("trigger", true)
				entry := mock("entry")
				creator := mock("creator")
				nodeA := mock("A")
				nodeB := mock("B")
				markOnce(entry)
				markOnce(nodeA)
				markOnce(nodeB)
				stage := parallelScope("stage",
					stratum(ir.Member{NodeKey: new("entry")}),
					stratum(ir.Member{NodeKey: new("creator")}),
				)
				main := sequentialScope("main", []ir.Member{{Scope: &stage}})
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("entry", "output"),
						irNode("creator"),
						irNode("A", "output"),
						irNode("B", "output"),
					},
					[]ir.Edge{
						continuousEdge("entry", "output", "creator", "in"),
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("B", "output", "A", "in"),
					},
					rootWithStrata(
						stratum(
							ir.Member{NodeKey: new("trigger")},
							ir.Member{NodeKey: new("A")},
						),
						stratum(
							ir.Member{NodeKey: new("B")},
							ir.Member{Scope: new(main)},
						),
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				// The entry node fires once per activation; the creator must
				// dispatch exactly once, like a range create in a stage.
				Expect(entry.NextCalled).To(Equal(1))
				Expect(creator.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should re-dispatch a node marked again after it already ran",
			func(ctx SpecContext) {
				nodeA := mock("A")
				nodeB := mock("B")
				nodeC := mock("C")
				markOnce(nodeA)
				markOnce(nodeC)
				prog := programOf(
					[]ir.Node{
						irNode("A", "output"),
						irNode("B"),
						irNode("C", "output"),
					},
					[]ir.Edge{
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("A", "output", "C", "in"),
						continuousEdge("C", "output", "B", "in"),
					},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("B")}),
						stratum(ir.Member{NodeKey: new("C")}),
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				// C's write marked B after B ran; the fresh mark re-dispatches it.
				Expect(nodeB.NextCalled).To(Equal(2))
				Expect(nodeC.NextCalled).To(Equal(1))
			},
		)

		It(
			"Should never dispatch an unmarked node across settle passes",
			func(ctx SpecContext) {
				mock("quiet")
				silent := mock("silent")
				nodeA := mock("A")
				nodeB := mock("B")
				markOnce(nodeA)
				markOnce(nodeB)
				prog := programOf(
					[]ir.Node{
						irNode("quiet", "output"),
						irNode("silent"),
						irNode("A", "output"),
						irNode("B", "output"),
					},
					[]ir.Edge{
						continuousEdge("quiet", "output", "silent", "in"),
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("B", "output", "A", "in"),
					},
					rootWithStrata(
						stratum(
							ir.Member{NodeKey: new("quiet")},
							ir.Member{NodeKey: new("A")},
						),
						stratum(
							ir.Member{NodeKey: new("silent")},
							ir.Member{NodeKey: new("B")},
						),
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeA.NextCalled).To(Equal(2))
				Expect(silent.NextCalled).To(BeZero())
			},
		)

		It(
			"Should preserve a mark a node sets on itself while it runs",
			func(ctx SpecContext) {
				starter := mock("starter")
				looper := mock("looper")
				nodeA := mock("A")
				nodeB := mock("B")
				markOnce(starter)
				markOnce(looper)
				markOnce(nodeA)
				markOnce(nodeB)
				prog := programOf(
					[]ir.Node{
						irNode("starter", "output"),
						irNode("looper", "output"),
						irNode("A", "output"),
						irNode("B", "output"),
					},
					[]ir.Edge{
						continuousEdge("starter", "output", "looper", "in"),
						continuousEdge("looper", "output", "looper", "in"),
						continuousEdge("A", "output", "B", "in"),
						continuousEdge("B", "output", "A", "in"),
					},
					rootWithStrata(
						stratum(
							ir.Member{NodeKey: new("starter")},
							ir.Member{NodeKey: new("A")},
						),
						stratum(
							ir.Member{NodeKey: new("looper")},
							ir.Member{NodeKey: new("B")},
						),
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				// The self-mark lands after consumption, so the re-pass delivers it.
				Expect(looper.NextCalled).To(Equal(2))
			},
		)

		It(
			"Should dispatch again on a fresh mark in the next cycle",
			func(ctx SpecContext) {
				nodeA := mock("A")
				worker := mock("worker")
				nodeA.OnNext = func(c node.Context) {
					c.MarkChanged(0)
					c.MarkSelfChanged()
				}
				prog := programOf(
					[]ir.Node{irNode("A", "output"), irNode("worker")},
					[]ir.Edge{continuousEdge("A", "output", "worker", "in")},
					rootWithStrata(
						stratum(ir.Member{NodeKey: new("A")}),
						stratum(ir.Member{NodeKey: new("worker")}),
					),
				)
				s := build(prog)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(worker.NextCalled).To(Equal(1))
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(worker.NextCalled).To(Equal(2))
			},
		)
	})

	Describe("Sequential strata variable members", func() {
		It(
			"Should reset a sequential scope's strata members on activation",
			func(ctx SpecContext) {
				mock("trigger", true)
				nodeV := mock("V")
				stageNode := mock("M")
				stage := parallelScope("stage", stratum(ir.Member{NodeKey: new("M")}))
				main := sequentialScope("main", []ir.Member{{Scope: &stage}})
				main.Strata = []ir.Members{stratum(ir.Member{NodeKey: new("V")})}
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "output"), irNode("V"), irNode("M")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				base := nodeV.ResetCalled
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeV.ResetCalled).To(Equal(base + 1))
				Expect(stageNode.ResetCalled).To(Equal(1))
			},
		)

		It(
			"Should clear a pending self-change and re-reset on scope re-entry",
			func(ctx SpecContext) {
				trigger := mock("trigger", true)
				trigger.SuppressAutoMark = true
				// Activate main on cycles 1 and 3; self-marks keep the entry
				// trigger running.
				trigger.OnNext = func(ctx node.Context) {
					ctx.MarkSelfChanged()
					if trigger.NextCalled == 1 || trigger.NextCalled == 3 {
						ctx.MarkChanged(0)
					}
				}
				src := mock("src")
				src.OnNext = func(ctx node.Context) {
					if src.NextCalled == 1 {
						ctx.MarkChanged(0)
					}
				}
				nodeV := mock("V")
				nodeV.OnNext = func(ctx node.Context) { ctx.MarkSelfChanged() }
				stageNode := mock("A")
				stageNode.OnNext = func(ctx node.Context) { ctx.MarkSelfChanged() }
				first := parallelScope("first",
					stratum(ir.Member{NodeKey: new("A")}),
					stratum(ir.Member{NodeKey: new("V")}),
				)
				main := sequentialScope("main",
					[]ir.Member{{Scope: &first}},
					ir.Transition{
						On:     ir.Handle{Node: "A", Param: "output"},
						Kind:   ir.EdgeKindConditional,
						Target: exitTarget(),
					},
				)
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{
						irNode("trigger", "output"),
						irNode("src", "output"),
						irNode("V"),
						irNode("A", "output"),
					},
					[]ir.Edge{continuousEdge("src", "output", "V", "in")},
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{NodeKey: new("src")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				base := nodeV.ResetCalled
				// Cycle 1: activation resets V; V runs via the trigger edge and
				// marks itself.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeV.ResetCalled).To(Equal(base + 1))
				Expect(nodeV.NextCalled).To(Equal(1))
				// Cycle 2: V replays its self-change and re-marks; A exits main.
				stageNode.SetTruthy(0)
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 2 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeV.NextCalled).To(Equal(2))
				// Cycle 3: re-activation resets V again and clears the pending
				// self-change, so V does not replay.
				s.Next(
					ctx,
					node.Cycle{
						Elapsed: 3 * telem.Microsecond,
						Reason:  node.ReasonTimerTick,
					},
				)
				Expect(nodeV.ResetCalled).To(Equal(base + 2))
				Expect(nodeV.NextCalled).To(Equal(2))
			},
		)

		It(
			"Should ignore a strata variable member with no matching node",
			func(ctx SpecContext) {
				mock("trigger", true)
				mock("M")
				stage := parallelScope("stage", stratum(ir.Member{NodeKey: new("M")}))
				main := sequentialScope("main", []ir.Member{{Scope: &stage}})
				main.Strata = []ir.Members{stratum(ir.Member{NodeKey: new("ghost")})}
				triggerH := ir.Handle{Node: "trigger", Param: "output"}
				main.Activations = []ir.Activation{
					{On: triggerH, Kind: ir.EdgeKindConditional},
				}
				prog := programOf(
					[]ir.Node{irNode("trigger", "output"), irNode("M")},
					nil,
					rootScope(
						ir.Member{NodeKey: new("trigger")},
						ir.Member{Scope: new(main)},
					),
				)
				s := build(prog)
				Expect(func() {
					s.Next(
						ctx,
						node.Cycle{
							Elapsed: telem.Microsecond,
							Reason:  node.ReasonTimerTick,
						},
					)
				}).ToNot(Panic())
				Expect(mocks["M"].NextCalled).To(Equal(1))
			},
		)
	})

	Describe("Arrow kinds", func() {
		// gatedStage builds a top-level stage activated by trigger's output with
		// the given kind.
		gatedStage := func(kind ir.EdgeKind) ir.IR {
			act := ir.Handle{Node: "trigger", Param: "output"}
			gated := parallelScope(
				"stage",
				stratum(ir.Member{NodeKey: new("stage_node")}),
			)
			gated.Activations = []ir.Activation{{On: act, Kind: kind}}
			return programOf(
				[]ir.Node{irNode("trigger", "output"), irNode("stage_node")},
				nil,
				rootScope(
					ir.Member{NodeKey: new("trigger")},
					ir.Member{Scope: new(gated)},
				),
			)
		}

		cycle := node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick}

		DescribeTable(
			"Should fire a transition on a falsy output only when it is continuous",
			func(ctx SpecContext, kind ir.EdgeKind, secondRuns int) {
				mock("trigger", true)
				mock("first_node").OnNext = markOnNext
				second := mock("second_node")
				build(twoStepSeq(kind)).Next(ctx, cycle)
				Expect(second.NextCalled).To(Equal(secondRuns))
			},
			Entry("conditional", ir.EdgeKindConditional, 0),
			Entry("continuous", ir.EdgeKindContinuous, 1),
		)

		DescribeTable(
			"Should activate a scope on a falsy output only when it is continuous",
			func(ctx SpecContext, kind ir.EdgeKind, stageRuns int) {
				mock("trigger").OnNext = markOnNext
				stage := mock("stage_node")
				build(gatedStage(kind)).Next(ctx, cycle)
				Expect(stage.NextCalled).To(Equal(stageRuns))
			},
			Entry("conditional", ir.EdgeKindConditional, 0),
			Entry("continuous", ir.EdgeKindContinuous, 1),
		)

		DescribeTable(
			"Should return an error on a scope jump with no kind",
			func(prog func() ir.IR, msg string) {
				Expect(scheduler.New(prog(), nodes)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry(
				"transition",
				func() ir.IR { return twoStepSeq(ir.EdgeKindUnspecified) },
				"scope main has a transition with no kind: "+
					"on first_node/output ?> second",
			),
			Entry(
				"activation",
				func() ir.IR { return gatedStage(ir.EdgeKindUnspecified) },
				"scope stage has an activation with no kind",
			),
			Entry(
				"transition in a nested step",
				func() ir.IR {
					leaf := parallelScope(
						"leaf",
						stratum(ir.Member{NodeKey: new("leaf_node")}),
					)
					inner := sequentialScope(
						"inner",
						[]ir.Member{{Scope: &leaf}},
						ir.Transition{
							On: ir.Handle{Node: "leaf_node", Param: "output"},
						},
					)
					outer := sequentialScope("outer", []ir.Member{{Scope: &inner}})
					return programOf(
						[]ir.Node{irNode("leaf_node", "output")},
						nil,
						rootScope(ir.Member{Scope: new(outer)}),
					)
				},
				"scope inner has a transition with no kind: "+
					"on leaf_node/output ?> exit",
			),
		)
	})

	// A jump exits the top-level scope that holds it, then activates its target.
	Describe("Jumps", func() {
		cycle := node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick}
		triggered := []ir.Activation{{
			On:   ir.Handle{Node: "trigger", Param: "output"},
			Kind: ir.EdgeKindConditional,
		}}
		// jump is a conditional transition on key's output that exits to target.
		jump := func(key, target string) ir.Transition {
			return ir.Transition{
				On:     ir.Handle{Node: key, Param: "output"},
				Kind:   ir.EdgeKindConditional,
				Target: ir.Target{Variant: ir.ScopeTarget{Key: target}},
			}
		}
		// alive registers a node that runs on every cycle while its scope is active.
		alive := func(key string) *MockNode {
			m := mock(key)
			m.OnNext = func(ctx node.Context) { ctx.MarkSelfChanged() }
			return m
		}
		// mainSeq builds `sequence main { stage s { ...keys } }`, activated by trigger
		// and holding the given transitions.
		mainSeq := func(keys []string, transitions ...ir.Transition) ir.Scope {
			members := make([]ir.Member, len(keys))
			for i, k := range keys {
				members[i] = ir.Member{NodeKey: new(k)}
			}
			s := parallelScope("s", stratum(members...))
			main := sequentialScope("main", []ir.Member{{Scope: &s}}, transitions...)
			main.Activations = triggered
			return main
		}
		// target builds a gated top-level stage holding one node.
		target := func(key string) ir.Scope {
			return parallelScope(key, stratum(ir.Member{NodeKey: new(key + "_node")}))
		}
		// program puts trigger first in the root, then scopes in the given order.
		program := func(nodeKeys []string, scopes ...ir.Scope) ir.IR {
			irNodes := make([]ir.Node, 0, 1+len(nodeKeys))
			irNodes = append(irNodes, irNode("trigger", "output"))
			for _, k := range nodeKeys {
				irNodes = append(irNodes, irNode(k, "output"))
			}
			members := make([]ir.Member, 0, 1+len(scopes))
			members = append(members, ir.Member{NodeKey: new("trigger")})
			for i := range scopes {
				members = append(members, ir.Member{Scope: new(scopes[i])})
			}
			return programOf(irNodes, nil, rootScope(members...))
		}

		It(
			"Should exit and start a target declared before it in the same cycle",
			func(ctx SpecContext) {
				mock("trigger", true)
				body := alive("body")
				mock("j", true)
				abort := mock("abort_node")
				s := build(program(
					[]string{"body", "j", "abort_node"},
					target("abort"),
					mainSeq([]string{"body", "j"}, jump("j", "abort")),
				))
				s.Next(ctx, cycle)
				Expect(abort.NextCalled).To(Equal(1))
				s.Next(ctx, cycle)
				Expect(body.NextCalled).To(Equal(1))
			},
		)

		It("Should act only on the first jump that fires", func(ctx SpecContext) {
			mock("trigger", true)
			mock("j1", true)
			mock("j2", true)
			abort := mock("abort_node")
			flight := mock("flight_node")
			build(program(
				[]string{"j1", "j2", "abort_node", "flight_node"},
				mainSeq(
					[]string{"j1", "j2"},
					jump("j1", "abort"),
					jump("j2", "flight"),
				),
				target("abort"),
				target("flight"),
			)).Next(ctx, cycle)
			Expect(abort.NextCalled).To(Equal(1))
			Expect(flight.NextCalled).To(BeZero())
		})

		It("Should exit a parallel scope through a jump", func(ctx SpecContext) {
			mock("trigger", true)
			body := alive("body")
			mock("j", true)
			flight := mock("flight_node")
			idle := parallelScope(
				"idle",
				stratum(ir.Member{NodeKey: new("body")}, ir.Member{NodeKey: new("j")}),
			)
			idle.Activations = triggered
			idle.Transitions = []ir.Transition{jump("j", "flight")}
			s := build(
				program([]string{"body", "j", "flight_node"}, idle, target("flight")),
			)
			s.Next(ctx, cycle)
			Expect(flight.NextCalled).To(Equal(1))
			s.Next(ctx, cycle)
			Expect(body.NextCalled).To(Equal(1))
		})

		It(
			"Should act only on the first exit of a parallel scope",
			func(ctx SpecContext) {
				mock("trigger", true)
				mock("j1", true)
				mock("j2", true)
				abort := mock("abort_node")
				flight := mock("flight_node")
				idle := parallelScope(
					"idle",
					stratum(
						ir.Member{NodeKey: new("j1")},
						ir.Member{NodeKey: new("j2")},
					),
				)
				idle.Activations = triggered
				idle.Transitions = []ir.Transition{
					jump("j1", "abort"),
					jump("j2", "flight"),
				}
				build(program(
					[]string{"j1", "j2", "abort_node", "flight_node"},
					idle,
					target("abort"),
					target("flight"),
				)).Next(ctx, cycle)
				Expect(abort.NextCalled).To(Equal(1))
				Expect(flight.NextCalled).To(BeZero())
			},
		)

		It("Should restart a scope that jumps to itself", func(ctx SpecContext) {
			mock("trigger", true)
			body := mock("body")
			j := mock("j", true)
			j.SuppressAutoMark = true
			j.OnNext = func(ctx node.Context) {
				if j.NextCalled == 1 {
					ctx.MarkChanged(0)
				}
			}
			build(program(
				[]string{"body", "j"},
				mainSeq([]string{"body", "j"}, jump("j", "main")),
			)).Next(ctx, cycle)
			Expect(body.NextCalled).To(Equal(2))
			Expect(body.ResetCalled).To(Equal(2))
		})

		It(
			"Should stop the scopes nested in a scope that restarts",
			func(ctx SpecContext) {
				mock("trigger", true)
				start := mock("start", true)
				start.SuppressAutoMark = true
				start.OnNext = func(ctx node.Context) {
					if start.NextCalled == 1 {
						ctx.MarkChanged(0)
					}
				}
				j := mock("j", true)
				j.SuppressAutoMark = true
				j.OnNext = func(ctx node.Context) {
					ctx.MarkSelfChanged()
					if j.NextCalled == 2 {
						ctx.MarkChanged(0)
					}
				}
				body := alive("body")
				inner := parallelScope(
					"inner",
					stratum(ir.Member{NodeKey: new("body")}),
				)
				inner.Activations = []ir.Activation{{
					On:   ir.Handle{Node: "start", Param: "output"},
					Kind: ir.EdgeKindConditional,
				}}
				outer := parallelScope("outer", stratum(
					ir.Member{NodeKey: new("start")},
					ir.Member{NodeKey: new("j")},
					ir.Member{Scope: new(inner)},
				))
				outer.Activations = triggered
				outer.Transitions = []ir.Transition{jump("j", "outer")}
				s := build(program([]string{"start", "j", "body"}, outer))
				for range 3 {
					s.Next(ctx, cycle)
				}
				Expect(body.NextCalled).To(Equal(2))
			},
		)

		It("Should not restart a target that is already active", func(ctx SpecContext) {
			mock("trigger", true)
			mock("j", true)
			abort := mock("abort_node")
			running := target("abort")
			running.Activations = triggered
			build(program(
				[]string{"j", "abort_node"},
				running,
				mainSeq([]string{"j"}, jump("j", "abort")),
			)).Next(ctx, cycle)
			Expect(abort.NextCalled).To(Equal(1))
			Expect(abort.ResetCalled).To(Equal(1))
		})

		DescribeTable(
			"Should activate a scope from each of its activations",
			func(ctx SpecContext, firing string) {
				mock("a1", firing == "a1")
				mock("a2", firing == "a2")
				stage := mock("stage_node")
				gated := target("stage")
				gated.Activations = []ir.Activation{
					{
						On:   ir.Handle{Node: "a1", Param: "output"},
						Kind: ir.EdgeKindConditional,
					},
					{
						On:   ir.Handle{Node: "a2", Param: "output"},
						Kind: ir.EdgeKindConditional,
					},
				}
				build(programOf(
					[]ir.Node{
						irNode("a1", "output"),
						irNode("a2", "output"),
						irNode("stage_node"),
					},
					nil,
					rootScope(
						ir.Member{NodeKey: new("a1")},
						ir.Member{NodeKey: new("a2")},
						ir.Member{Scope: new(gated)},
					),
				)).Next(ctx, cycle)
				Expect(stage.NextCalled).To(Equal(1))
			},
			Entry("first activation", "a1"),
			Entry("second activation", "a2"),
		)

		DescribeTable(
			"Should return an error on a transition its scope cannot take",
			func(transition ir.Transition, mode ir.ScopeMode, msg string) {
				s := target("s")
				s.Mode = mode
				s.Transitions = []ir.Transition{transition}
				prog := program([]string{"s_node"}, s)
				Expect(scheduler.New(prog, nodes)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry(
				"a jump to a scope that is not top-level",
				jump("s_node", "missing"),
				ir.ScopeModeParallel,
				"scope s has a transition to a scope that is not top-level: "+
					"on s_node/output => exit to missing",
			),
			Entry(
				"a step target on a parallel scope",
				ir.Transition{
					On:     ir.Handle{Node: "s_node", Param: "output"},
					Kind:   ir.EdgeKindConditional,
					Target: stepKeyTarget("other"),
				},
				ir.ScopeModeParallel,
				"scope s has a transition with a step target it cannot take: "+
					"on s_node/output => other",
			),
			Entry(
				"no target",
				ir.Transition{
					On:   ir.Handle{Node: "s_node", Param: "output"},
					Kind: ir.EdgeKindConditional,
				},
				ir.ScopeModeSequential,
				"scope s has a transition with no target: on s_node/output => exit",
			),
		)
	})
	Describe("Activation at a member", func() {
		var elapsed telem.TimeSpan
		BeforeEach(func() { elapsed = 0 })

		tick := func(ctx SpecContext, s *scheduler.Scheduler) {
			elapsed += telem.Microsecond
			s.Next(ctx, node.Cycle{Elapsed: elapsed, Reason: node.ReasonTimerTick})
		}
		fireOn := func(key string, calls ...int) ir.Handle {
			m := mock(key, true)
			m.SuppressAutoMark = true
			m.OnNext = func(c node.Context) {
				c.MarkSelfChanged()
				if slices.Contains(calls, m.NextCalled) {
					c.MarkChanged(0)
				}
			}
			return ir.Handle{Node: key, Param: "output"}
		}
		activate := func(on ir.Handle, path ...string) ir.Activation {
			return ir.Activation{On: on, Kind: ir.EdgeKindConditional, Path: path}
		}
		leaf := func(key string) ir.Member {
			return ir.Member{Scope: new(parallelScope(
				key,
				stratum(ir.Member{NodeKey: new(key + "_node")}),
			))}
		}
		live := func(key string) ir.Member {
			return ir.Member{Scope: new(alwaysScope(
				key,
				stratum(ir.Member{NodeKey: new(key + "_node")}),
			))}
		}
		monitor := func() ir.Scope {
			return parallelScope("monitor", stratum(
				ir.Member{NodeKey: new("V")},
				live("flows"),
				live("pressure"),
				live("temp"),
			))
		}
		program := func(top ir.Scope, triggers []string, inner ...string) ir.IR {
			var (
				irNodes = make([]ir.Node, 0, len(triggers)+len(inner))
				members = make([]ir.Member, 0, len(triggers)+1)
			)
			for _, key := range triggers {
				irNodes = append(irNodes, irNode(key, "output"))
				members = append(members, ir.Member{NodeKey: new(key)})
			}
			for _, key := range inner {
				irNodes = append(irNodes, irNode(key, "output"))
			}
			members = append(members, ir.Member{Scope: &top})
			return programOf(irNodes, nil, rootScope(members...))
		}

		Context("In a sequence", func() {
			var v, first, second, third *MockNode
			BeforeEach(func() {
				v = mock("V")
				first = mock("first_node")
				second = mock("second_node")
				third = mock("third_node")
			})
			sequence := func(
				triggers []string,
				transitions []ir.Transition,
				activations ...ir.Activation,
			) *scheduler.Scheduler {
				GinkgoHelper()
				main := sequentialScope(
					"main",
					[]ir.Member{leaf("first"), leaf("second"), leaf("third")},
					transitions...,
				)
				main.Strata = []ir.Members{stratum(ir.Member{NodeKey: new("V")})}
				main.Activations = activations
				return build(program(
					main, triggers, "V", "first_node", "second_node", "third_node",
				))
			}

			It("Should start a stopped sequence at the step", func(ctx SpecContext) {
				s := sequence(
					[]string{"at"},
					nil,
					activate(fireOn("at", 1), "second"),
				)
				resets := v.ResetCalled
				tick(ctx, s)
				Expect(first.NextCalled).To(Equal(0))
				Expect(second.NextCalled).To(Equal(1))
				Expect(v.ResetCalled).To(Equal(resets + 1))
			})

			It(
				"Should go to the step and keep the variable nodes",
				func(ctx SpecContext) {
					first.OnNext = func(c node.Context) { c.MarkSelfChanged() }
					s := sequence(
						[]string{"start", "at"},
						nil,
						activate(fireOn("start", 1)),
						activate(fireOn("at", 2), "second"),
					)
					tick(ctx, s)
					resets := v.ResetCalled
					tick(ctx, s)
					tick(ctx, s)
					Expect(first.NextCalled).To(Equal(1))
					Expect(second.NextCalled).To(Equal(1))
					Expect(v.ResetCalled).To(Equal(resets))
				},
			)

			It(
				"Should not start the step again when it is the active one",
				func(ctx SpecContext) {
					s := sequence(
						[]string{"at"},
						nil,
						activate(fireOn("at", 1, 2), "second"),
					)
					tick(ctx, s)
					resets := second.ResetCalled
					tick(ctx, s)
					Expect(second.NextCalled).To(Equal(1))
					Expect(second.ResetCalled).To(Equal(resets))
				},
			)

			It(
				"Should drop a transition that was marked before it",
				func(ctx SpecContext) {
					s := sequence(
						[]string{"start", "other", "at"},
						[]ir.Transition{{
							On:     fireOn("other", 2),
							Kind:   ir.EdgeKindConditional,
							Target: stepKeyTarget("third"),
						}},
						activate(fireOn("start", 1)),
						activate(fireOn("at", 2), "second"),
					)
					tick(ctx, s)
					tick(ctx, s)
					tick(ctx, s)
					Expect(second.NextCalled).To(Equal(1))
					Expect(third.NextCalled).To(Equal(0))
				},
			)
		})

		Context("In a stage", func() {
			var v, flows, pressure, temp *MockNode
			BeforeEach(func() {
				v = mock("V")
				flows = mock("flows_node")
				pressure = mock("pressure_node")
				temp = mock("temp_node")
			})
			stage := func(
				triggers []string,
				activations ...ir.Activation,
			) *scheduler.Scheduler {
				GinkgoHelper()
				top := monitor()
				top.Activations = activations
				return build(program(
					top, triggers, "V", "flows_node", "pressure_node", "temp_node",
				))
			}

			It(
				"Should start only the member of a stopped stage",
				func(ctx SpecContext) {
					s := stage([]string{"at"}, activate(fireOn("at", 1), "pressure"))
					resets := v.ResetCalled
					tick(ctx, s)
					Expect(pressure.NextCalled).To(Equal(1))
					Expect(temp.NextCalled).To(Equal(0))
					Expect(flows.NextCalled).To(Equal(0))
					Expect(v.NextCalled).To(Equal(1))
					Expect(v.ResetCalled).To(Equal(resets + 1))
				},
			)

			It(
				"Should not start a member of a running stage again",
				func(ctx SpecContext) {
					s := stage(
						[]string{"start", "at"},
						activate(fireOn("start", 1)),
						activate(fireOn("at", 2), "pressure"),
					)
					tick(ctx, s)
					resets := v.ResetCalled
					tick(ctx, s)
					Expect(pressure.NextCalled).To(Equal(1))
					Expect(temp.NextCalled).To(Equal(1))
					Expect(flows.NextCalled).To(Equal(1))
					Expect(v.ResetCalled).To(Equal(resets))
				},
			)

			It("Should start a second member next to the first", func(ctx SpecContext) {
				s := stage(
					[]string{"at", "other"},
					activate(fireOn("at", 1), "pressure"),
					activate(fireOn("other", 2), "temp"),
				)
				tick(ctx, s)
				tick(ctx, s)
				Expect(pressure.NextCalled).To(Equal(1))
				Expect(temp.NextCalled).To(Equal(1))
				Expect(flows.NextCalled).To(Equal(0))
			})

			It("Should start every member on a later start", func(ctx SpecContext) {
				s := stage(
					[]string{"at", "start"},
					activate(fireOn("at", 1), "pressure"),
					activate(fireOn("start", 2)),
				)
				tick(ctx, s)
				tick(ctx, s)
				Expect(pressure.NextCalled).To(Equal(2))
				Expect(temp.NextCalled).To(Equal(1))
				Expect(flows.NextCalled).To(Equal(1))
			})
		})

		Context("With a path of two keys", func() {
			var idle, pressure, temp *MockNode
			BeforeEach(func() {
				mock("V")
				mock("flows_node")
				idle = mock("idle_node")
				pressure = mock("pressure_node")
				temp = mock("temp_node")
			})
			nested := func(
				triggers []string,
				activations ...ir.Activation,
			) *scheduler.Scheduler {
				GinkgoHelper()
				main := sequentialScope(
					"main",
					[]ir.Member{leaf("idle"), {Scope: new(monitor())}},
				)
				main.Activations = activations
				return build(program(
					main,
					triggers,
					"V", "flows_node", "idle_node", "pressure_node", "temp_node",
				))
			}

			It("Should start only the member at the end", func(ctx SpecContext) {
				s := nested(
					[]string{"at"},
					activate(fireOn("at", 1), "monitor", "pressure"),
				)
				tick(ctx, s)
				Expect(idle.NextCalled).To(Equal(0))
				Expect(pressure.NextCalled).To(Equal(1))
				Expect(temp.NextCalled).To(Equal(0))
			})

			It("Should keep an active step that the path goes through", func(
				ctx SpecContext,
			) {
				s := nested(
					[]string{"start", "at"},
					activate(fireOn("start", 1), "monitor"),
					activate(fireOn("at", 2), "monitor", "pressure"),
				)
				tick(ctx, s)
				tick(ctx, s)
				Expect(idle.NextCalled).To(Equal(0))
				Expect(pressure.NextCalled).To(Equal(1))
				Expect(temp.NextCalled).To(Equal(1))
			})
		})

		Context("With a start on the scope", func() {
			var v, first, second, flows, pressure, temp *MockNode
			BeforeEach(func() {
				v = mock("V")
				first = mock("first_node")
				second = mock("second_node")
				flows = mock("flows_node")
				pressure = mock("pressure_node")
				temp = mock("temp_node")
			})
			main := func(start ...string) ir.Scope {
				sc := sequentialScope(
					"main",
					[]ir.Member{leaf("first"), leaf("second"), {Scope: new(monitor())}},
				)
				sc.Strata = []ir.Members{stratum(ir.Member{NodeKey: new("W")})}
				sc.Start = start
				return sc
			}
			run := func(top ir.Scope) *scheduler.Scheduler {
				GinkgoHelper()
				mock("W")
				return build(program(
					top,
					[]string{"at"},
					"V", "W", "first_node", "second_node", "flows_node",
					"pressure_node", "temp_node",
				))
			}

			It("Should start a sequence at the step when its activation fires", func(
				ctx SpecContext,
			) {
				top := main("second")
				top.Activations = []ir.Activation{activate(fireOn("at", 1, 2))}
				s := run(top)
				tick(ctx, s)
				Expect(first.NextCalled).To(Equal(0))
				Expect(second.NextCalled).To(Equal(1))
				tick(ctx, s)
				Expect(first.NextCalled).To(Equal(0))
				Expect(second.NextCalled).To(Equal(1))
			})

			It("Should start an always-live sequence at the step with its holder", func(
				ctx SpecContext,
			) {
				inner := main("second")
				inner.Liveness = ir.LivenessAlways
				top := parallelScope("holder", stratum(ir.Member{Scope: &inner}))
				top.Activations = []ir.Activation{activate(fireOn("at", 1))}
				s := run(top)
				tick(ctx, s)
				Expect(first.NextCalled).To(Equal(0))
				Expect(second.NextCalled).To(Equal(1))
			})

			It("Should start a step of a sequence at its own step", func(
				ctx SpecContext,
			) {
				top := sequentialScope(
					"holder",
					[]ir.Member{{Scope: new(main("second"))}},
				)
				top.Activations = []ir.Activation{activate(fireOn("at", 1))}
				s := run(top)
				tick(ctx, s)
				Expect(first.NextCalled).To(Equal(0))
				Expect(second.NextCalled).To(Equal(1))
			})

			It("Should start only the member of a stage", func(ctx SpecContext) {
				top := monitor()
				top.Start = []string{"pressure"}
				top.Activations = []ir.Activation{activate(fireOn("at", 1))}
				s := run(top)
				resets := v.ResetCalled
				tick(ctx, s)
				Expect(pressure.NextCalled).To(Equal(1))
				Expect(flows.NextCalled).To(Equal(0))
				Expect(temp.NextCalled).To(Equal(0))
				Expect(v.ResetCalled).To(Equal(resets + 1))
			})

			It("Should start at the end of a start of two keys", func(ctx SpecContext) {
				top := main("monitor", "pressure")
				top.Activations = []ir.Activation{activate(fireOn("at", 1))}
				s := run(top)
				tick(ctx, s)
				Expect(first.NextCalled).To(Equal(0))
				Expect(pressure.NextCalled).To(Equal(1))
				Expect(temp.NextCalled).To(Equal(0))
			})

			DescribeTable(
				"Should return an error on a start that names no scope",
				func(start ...string) {
					mock("at", true)
					mock("W")
					top := main(start...)
					prog := program(
						top,
						[]string{"at"},
						"V", "W", "first_node", "second_node", "flows_node",
						"pressure_node", "temp_node",
					)
					Expect(scheduler.New(prog, nodes)).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"scope main has a start that names no scope: ",
						)),
					))
				},
				Entry("a missing member", "third"),
				Entry("a missing member of a member", "first", "inner"),
			)
		})

		DescribeTable(
			"Should return an error on a path that names no scope",
			func(path ...string) {
				mock("at", true)
				main := sequentialScope("main", []ir.Member{
					leaf("first"),
					{NodeKey: new("call")},
				})
				main.Activations = []ir.Activation{activate(
					ir.Handle{Node: "at", Param: "output"},
					path...,
				)}
				prog := program(main, []string{"at"}, "first_node", "call")
				Expect(scheduler.New(prog, nodes)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"scope main has an activation with a path to no scope: ",
					)),
				))
			},
			Entry("a missing member", "second"),
			Entry("a node", "call"),
			Entry("a missing member of a member", "first", "inner"),
		)
	})

	Describe("Scope paths", func() {
		var reports [][][]string

		// buildSeq builds main, a triggered sequence of the stages first and second.
		// The node of each stage runs every cycle, and its truthy output leaves the
		// stage. second leaves through an exit.
		buildSeq := func() (*scheduler.Scheduler, *MockNode, *MockNode) {
			GinkgoHelper()
			mock("trigger", true)
			first := mock("first_node")
			second := mock("second_node")
			for _, m := range []*MockNode{first, second} {
				m.OnNext = func(c node.Context) { c.MarkSelfChanged() }
			}
			firstScope := parallelScope(
				"first",
				stratum(ir.Member{NodeKey: new("first_node")}),
			)
			secondScope := parallelScope(
				"second",
				stratum(ir.Member{NodeKey: new("second_node")}),
			)
			main := sequentialScope("main",
				[]ir.Member{{Scope: &firstScope}, {Scope: &secondScope}},
				ir.Transition{
					On:     ir.Handle{Node: "first_node", Param: "output"},
					Kind:   ir.EdgeKindConditional,
					Target: stepKeyTarget("second"),
				},
				ir.Transition{
					On:     ir.Handle{Node: "second_node", Param: "output"},
					Kind:   ir.EdgeKindConditional,
					Target: exitTarget(),
				},
			)
			firstScope.Label, secondScope.Label, main.Label = "first", "second", "main"
			main.Activations = []ir.Activation{{
				On:   ir.Handle{Node: "trigger", Param: "output"},
				Kind: ir.EdgeKindConditional,
			}}
			s := build(programOf(
				[]ir.Node{
					irNode("trigger", "output"),
					irNode("first_node", "output"),
					irNode("second_node", "output"),
				},
				nil,
				rootScope(ir.Member{NodeKey: new("trigger")}, ir.Member{Scope: &main}),
			))
			return s, first, second
		}

		record := func(_ context.Context, paths [][]string) {
			reports = append(reports, paths)
		}

		tick := func(ctx SpecContext, s *scheduler.Scheduler) {
			s.Next(
				ctx,
				node.Cycle{Elapsed: telem.Microsecond, Reason: node.ReasonTimerTick},
			)
		}

		BeforeEach(func() { reports = nil })

		It(
			"Should report each start, stage change, and end of a sequence",
			func(ctx SpecContext) {
				s, first, second := buildSeq()
				s.SetScopeHandler(record)
				tick(ctx, s)
				first.SetTruthy(0)
				tick(ctx, s)
				second.SetTruthy(0)
				tick(ctx, s)
				Expect(reports).To(Equal([][][]string{
					{{"main", "first"}},
					{{"main", "second"}},
					nil,
				}))
			},
		)

		It("Should not report a cycle that changes no path", func(ctx SpecContext) {
			s, _, _ := buildSeq()
			s.SetScopeHandler(record)
			for range 5 {
				tick(ctx, s)
			}
			Expect(reports).To(HaveLen(1))
		})

		It(
			"Should report the paths to a handler set after cycles ran",
			func(ctx SpecContext) {
				s, _, _ := buildSeq()
				tick(ctx, s)
				tick(ctx, s)
				s.SetScopeHandler(record)
				tick(ctx, s)
				Expect(reports).To(Equal([][][]string{{{"main", "first"}}}))
			},
		)

		It(
			"Should report the paths to a handler that replaces another",
			func(ctx SpecContext) {
				s, _, _ := buildSeq()
				s.SetScopeHandler(func(context.Context, [][]string) {})
				tick(ctx, s)
				s.SetScopeHandler(record)
				tick(ctx, s)
				Expect(reports).To(Equal([][][]string{{{"main", "first"}}}))
			},
		)

		// buildStage builds holder, a triggered stage with the node gate and the scopes
		// in members. The truthy output of gate starts each member that is gated.
		buildStage := func(members ...ir.Scope) (*scheduler.Scheduler, *MockNode) {
			GinkgoHelper()
			mock("trigger", true)
			gate := mock("gate")
			gate.OnNext = func(c node.Context) { c.MarkSelfChanged() }
			scopes := make(ir.Members, len(members))
			for i := range members {
				members[i].Activations = []ir.Activation{{
					On:   ir.Handle{Node: "gate", Param: "output"},
					Kind: ir.EdgeKindConditional,
				}}
				scopes[i] = ir.Member{Scope: &members[i]}
			}
			holder := parallelScope(
				"holder",
				stratum(ir.Member{NodeKey: new("gate")}),
				scopes,
			)
			holder.Label = "holder"
			holder.Activations = []ir.Activation{{
				On:   ir.Handle{Node: "trigger", Param: "output"},
				Kind: ir.EdgeKindConditional,
			}}
			s := build(programOf(
				[]ir.Node{irNode("trigger", "output"), irNode("gate", "output")},
				nil,
				rootScope(
					ir.Member{NodeKey: new("trigger")},
					ir.Member{Scope: &holder},
				),
			))
			return s, gate
		}
		// labeled returns a gated scope with no member, where the label is the key.
		labeled := func(key string) ir.Scope {
			sc := parallelScope(key)
			sc.Label = key
			return sc
		}

		It("Should report a path for each active scope in a stage", func(
			ctx SpecContext,
		) {
			s, gate := buildStage(labeled("first"), labeled("second"))
			s.SetScopeHandler(record)
			tick(ctx, s)
			gate.SetTruthy(0)
			tick(ctx, s)
			Expect(reports).To(Equal([][][]string{
				{{"holder"}},
				{{"holder", "first"}, {"holder", "second"}},
			}))
		})

		It("Should leave a scope with no label in a stage out of the paths", func(
			ctx SpecContext,
		) {
			s, gate := buildStage(parallelScope("first"))
			s.SetScopeHandler(record)
			tick(ctx, s)
			gate.SetTruthy(0)
			tick(ctx, s)
			Expect(reports).To(Equal([][][]string{{{"holder"}}}))
		})

		It(
			"Should not report a program with no top-level scope",
			func(ctx SpecContext) {
				mock("a")
				s := build(programOf(
					[]ir.Node{irNode("a")},
					nil,
					rootScope(ir.Member{NodeKey: new("a")}),
				))
				s.SetScopeHandler(record)
				tick(ctx, s)
				Expect(reports).To(BeEmpty())
			},
		)
	})
})
