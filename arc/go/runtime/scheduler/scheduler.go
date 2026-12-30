// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package scheduler executes an Arc program by walking the Layer-2 Scope
// tree attached to the IR's Root. Each cycle the scheduler walks the tree,
// executes the active members of each reachable scope, evaluates transitions
// on sequential scopes, and checks activation handles on gated scopes.
package scheduler

import (
	"context"

	"github.com/synnaxlabs/arc/ir"
	rnode "github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/x/telem"
)

// outEdge is the pre-resolved form of an ir.Edge cached on the source node.
type outEdge struct {
	// targetIdx is the destination node's flag-slice index.
	targetIdx int
	// conditional means the edge only fires when the source output is truthy.
	conditional bool
	// binding is the target when it holds the channel of an alias, otherwise nil. It
	// runs as soon as the source changes, so no later node reads the old channel.
	binding *node
}

// outputResolved is the per-output propagation table built at construction
// and indexed by the node-local output ordinal. Hot-path access is pure
// array indexing.
type outputResolved struct {
	// edges are the outgoing dataflow edges from this output.
	edges []outEdge
	// markHandleIdx is the markedFlags index for transitions sourced from this
	// output, or -1 if none.
	markHandleIdx int
	// activates are the gated scope activations whose handle is this output.
	activates []activation
}

// activation is a gated scope that an output activates.
type activation struct {
	scope *scope
	// continuous means every output activates the scope, not only a truthy one.
	continuous bool
	// path holds the index of each member from scope down to the one that starts.
	path []int
}

// node pairs a runtime node with its pre-resolved per-output propagation
// tables.
type node struct {
	rnode.Node
	// outputs is the propagation table indexed by output ordinal.
	outputs []outputResolved
	// key is the IR node key, retained for error reporting.
	key string
	// idx is the node's position in changedFlags and visitedFlags.
	idx int
	// entry marks a node with no incoming edges and no channel reads. Entry
	// nodes fire once per activation.
	entry bool
	// once marks an entry node whose fired flag survives scope reset, so it
	// fires on the first activation only.
	once bool
	// done is the markedFlags index of the node's ir.DoneParam pseudo-output, -1
	// when no transition waits on it.
	done int
	// fired is set when the node runs and cleared on (re)activation, except for a once
	// node. A fired entry node skips the unconditional stratum-0 dispatch.
	fired bool
	// selfChanged is set through MarkSelfChanged to request a replay on the next cycle.
	// It is cleared when the replay runs or when the owning member is deactivated.
	selfChanged bool
}

// member mirrors an ir.Member: exactly one of node or scope is set.
// An unresolved node key leaves both nil and is skipped at execution.
type member struct {
	// key is the IR member key, used for `=> name` transition lookups.
	key string
	// node is the resolved leaf-node target, nil for scope members and
	// unresolved node keys.
	node *node
	// scope is the nested scope state, nil for leaf-node members.
	scope *scope
}

// isNode reports whether this member refers to a dataflow node rather
// than a nested scope. Returns true for unresolved node keys as well; callers
// must nil-check m.node before dereferencing.
func (m *member) isNode() bool { return m.scope == nil }

// scope is the runtime mirror of an ir.Scope, holding activation
// bookkeeping for one scope.
type scope struct {
	// ir is the static IR scope this state mirrors.
	ir *ir.Scope
	// active gates whether walk descends into this scope.
	active bool
	// partial is true while a parallel scope runs only the member that a start named.
	partial bool
	// walked is the pass in which the walk last reached this scope.
	walked int
	// activeStep is the running sequential step's index, or -1 when
	// inactive or in a parallel scope.
	activeStep int
	// members are flattened in execution order: stratum-major for parallel
	// scopes; steps then trailing strata variable nodes for sequential.
	members []member
	// start is the index of each member down to the one that the scope starts at.
	start []int
	// transitions are in source order. One whose `on` handle names an unknown node is
	// left out, since it can never fire.
	transitions []transition
	// stepTransitions[s] are the transitions to evaluate while step s is active, in
	// source order: those sourced inside step s and those sourced outside the scope.
	stepTransitions [][]*transition
}

// transition is an ir.Transition with its `on` handle and its target resolved.
type transition struct {
	// on is the source node of the handle.
	on *node
	// output is the ordinal of the handle's output on the node.
	output int
	// mark is the markedFlags index of the handle.
	mark int
	// continuous means every fresh mark fires the transition, not only a truthy one.
	continuous bool
	// exits means the transition leaves the scope and does not go to a step.
	exits bool
	// step is the index of the target member, or -1 when the scope has no such member.
	step int
	// target is the top-level scope to activate after an exit, or nil.
	target *scope
}

// Scheduler executes one tick of a compiled Arc program per Next call.
// Construction is one-time and happens through New (see builder.go).
type Scheduler struct {
	// nodeCtx is the rnode.Context passed to every node's Next; rebound
	// per cycle with the latest elapsed time and run reason.
	nodeCtx rnode.Context
	// errorHandler receives errors raised by nodes via ctx.ReportError;
	// nil drops them.
	errorHandler ErrorHandler
	// changedFlags[i] is set when node i has a pending upstream change
	// for the current cycle. Consumed on run or at end of cycle.
	changedFlags []uint8
	// markedFlags[i] is set when the (node, output) pair behind transition handle i
	// fired this cycle. Cleared at end of cycle so transitions fire on fresh marks,
	// not stale outputs.
	markedFlags []uint8
	// currNode is the node whose Next is currently executing, cached so
	// MarkChanged / MarkSelfChanged callbacks know whom they came from.
	currNode *node
	// root is the program's parallel + always-live root scope.
	root *scope
	// visitedFlags[i] is set when node i has had its execution opportunity
	// in the current pass. Cleared at the start of each pass.
	visitedFlags []uint8
	// settled is cleared when a change lands on a node that already ran
	// this pass; Next keeps running settle passes until it stays true.
	settled bool
	// pass counts the passes of the walk.
	pass int
	// nextDeadline is the earliest deadline reported by any node during
	// the previous Next; reset to TimeSpanMax at the start of each cycle.
	nextDeadline telem.TimeSpan
	// nextStamp is the first stamp ReserveStamps has not handed out this cycle.
	nextStamp telem.TimeStamp
	// scopes reports the active paths.
	scopes reporter
}

// ErrorHandler receives errors raised by node execution.
type ErrorHandler interface {
	HandleError(ctx context.Context, nodeKey string, err error)
}

// ErrorHandlerFunc adapts an ordinary function to the ErrorHandler interface.
type ErrorHandlerFunc func(ctx context.Context, nodeKey string, err error)

// HandleError implements ErrorHandler.
func (f ErrorHandlerFunc) HandleError(ctx context.Context, nodeKey string, err error) {
	f(ctx, nodeKey, err)
}

// SetErrorHandler configures the handler for node execution errors.
func (s *Scheduler) SetErrorHandler(handler ErrorHandler) {
	s.errorHandler = handler
}

// NextDeadline returns the earliest deadline reported by any node during
// the previous Next call. Callers use this to sleep until the scheduler
// has work to do.
func (s *Scheduler) NextDeadline() telem.TimeSpan { return s.nextDeadline }

// Next executes one cycle of the reactive computation, re-walking until changes
// settle. Nodes with pending changes execute in stratum order; sequential scopes
// advance via their transitions; gated scopes activate when their handle fires.
// Next returns the highest stamp nodes reserved during the cycle, or zero when they
// reserved none. The caller's clock must resume above it.
func (s *Scheduler) Next(ctx context.Context, cycle rnode.Cycle) telem.TimeStamp {
	s.nextDeadline = telem.TimeSpanMax
	s.nextStamp = cycle.Now
	s.nodeCtx.Context = ctx
	s.nodeCtx.Cycle = cycle
	// Re-pass until no change lands on an already-run node, bounded against cycles.
	for range len(s.changedFlags) + 1 {
		s.settled = true
		s.pass++
		clear(s.visitedFlags)
		s.walk(s.root)
		if s.settled {
			break
		}
	}
	clear(s.changedFlags)
	clear(s.markedFlags)
	s.scopes.report(ctx, s.root)
	if s.nextStamp == cycle.Now {
		return 0
	}
	return s.nextStamp - 1
}

// walk executes one pass over a scope; no-op if inactive.
func (s *Scheduler) walk(ss *scope) {
	ss.walked = s.pass
	if !ss.active {
		return
	}
	if ss.ir.Mode == ir.ScopeModeSequential {
		s.walkSequential(ss)
		return
	}
	s.walkParallel(ss)
	s.evaluateExits(ss)
}

// walkParallel runs every member of a parallel scope in stratum order.
// Members are stored stratum-flattened in ss.members; ss.ir.Strata is read
// only for the stratum-index argument passed to executeMember.
func (s *Scheduler) walkParallel(ss *scope) {
	flat := 0
	for stratumIdx, stratum := range ss.ir.Strata {
		for range stratum {
			s.executeMember(stratumIdx, &ss.members[flat])
			flat++
		}
	}
}

// walkSequential executes the active step and loops on its transitions
// for same-cycle cascading. Bounded by len(members)+1 so a chain of N
// steps can fire N transitions. stratumIdx=0 forces the active step to
// run unconditionally, matching stratum-0 parallel semantics.
func (s *Scheduler) walkSequential(ss *scope) {
	// Strata variable nodes trail the steps and run every pass.
	for i := len(ss.ir.Steps); i < len(ss.members); i++ {
		s.executeMember(0, &ss.members[i])
	}
	budget := len(ss.members) + 1
	for range budget {
		if ss.activeStep < 0 {
			return
		}
		s.executeMember(0, &ss.members[ss.activeStep])
		if !s.evaluateTransitions(ss) {
			return
		}
		// The next step runs on the settle pass so it observes prior writes.
		if !s.settled {
			return
		}
	}
}

// executeMember walks a nested-scope member or runs a leaf-node member. A leaf
// runs when stratumIdx==0 (entry nodes: once per activation), on changedFlags,
// or on a prior-cycle self-change. Running consumes the flag.
func (s *Scheduler) executeMember(stratumIdx int, m *member) {
	if m.scope != nil {
		s.walk(m.scope)
		return
	}
	if m.node == nil {
		return
	}
	n := m.node
	s.visitedFlags[n.idx] = 1
	forced := stratumIdx == 0 && (!n.entry || !n.fired)
	if !forced && s.changedFlags[n.idx] == 0 && !n.selfChanged {
		return
	}
	s.run(n)
}

// run executes n and consumes its pending changes.
func (s *Scheduler) run(n *node) {
	s.changedFlags[n.idx] = 0
	n.selfChanged = false
	n.fired = true
	s.currNode = n
	n.Next(s.nodeCtx)
}

// runNested executes n while the current node is still in its own Next.
func (s *Scheduler) runNested(n *node) {
	curr := s.currNode
	s.run(n)
	s.currNode = curr
}

// evaluateTransitions fires the first transition of the active step whose `on` handle
// was freshly marked this cycle, and is truthy unless the transition is continuous. A
// stale output without a fresh mark is ignored, so a latched comparison does not drive
// repeat transitions. Returns true if a transition fired.
func (s *Scheduler) evaluateTransitions(ss *scope) bool {
	if ss.activeStep < 0 {
		return false
	}
	for _, t := range ss.stepTransitions[ss.activeStep] {
		if !s.fires(t) {
			continue
		}
		s.deactivateMember(&ss.members[ss.activeStep])
		s.clearTransitionMarks(ss)
		if t.exits {
			s.exit(ss, t)
			return true
		}
		if t.step < 0 {
			return false
		}
		s.activateSequentialStep(ss, t.step)
		return true
	}
	return false
}

// evaluateExits fires the first exit of a parallel scope, in source order, whose `on`
// handle was freshly marked this cycle and is truthy unless the exit is continuous.
func (s *Scheduler) evaluateExits(ss *scope) {
	for i := range ss.transitions {
		if t := &ss.transitions[i]; s.fires(t) {
			s.exit(ss, t)
			return
		}
	}
}

// fires reports whether t has a fresh mark and, unless it is continuous, a truthy
// output. A firing transition consumes its mark.
func (s *Scheduler) fires(t *transition) bool {
	if s.markedFlags[t.mark] == 0 {
		return false
	}
	if !t.continuous && !t.on.IsOutputTruthy(t.output) {
		return false
	}
	s.markedFlags[t.mark] = 0
	return true
}

// exit deactivates ss through t, then activates the target of t unless it is already
// active. Activating a target costs a settle pass, so the target runs this cycle
// wherever the walk visits it. A target equal to ss restarts it.
func (s *Scheduler) exit(ss *scope, t *transition) {
	s.deactivateScope(ss)
	if t.target == nil || t.target.active {
		return
	}
	s.activateScope(t.target)
	s.settled = false
}

// resetLeafNode clears selfChanged and fired and calls Reset on m's node. A once
// node keeps its fired flag.
func (s *Scheduler) resetLeafNode(m *member) {
	if n := m.node; m.isNode() && n != nil {
		n.selfChanged = false
		if !n.once {
			n.fired = false
		}
		n.Reset(s.nodeCtx)
	}
}

// activateScope marks a scope active and primes its members. Sequential scopes reset
// their strata members and activate step 0; parallel scopes reset every leaf-node
// member and cascade-activate always-live nested scopes. Gated children wait for their
// Activation handle to fire via markChanged; gated children with no handle stay inert
// (used for named top-level scopes awaiting an external trigger).
func (s *Scheduler) activateScope(ss *scope) {
	if len(ss.start) > 0 {
		s.startAt(ss, ss.start)
		return
	}
	ss.active = true
	s.scopes.changed = true
	if ss.ir.Mode == ir.ScopeModeSequential {
		for i := len(ss.ir.Steps); i < len(ss.members); i++ {
			s.resetLeafNode(&ss.members[i])
		}
		if len(ss.ir.Steps) > 0 {
			s.activateSequentialStep(ss, 0)
		}
		return
	}
	for i := range ss.members {
		m := &ss.members[i]
		if m.isNode() {
			s.resetLeafNode(m)
			continue
		}
		if m.scope != nil && m.scope.ir.Liveness == ir.LivenessAlways {
			s.activateScope(m.scope)
		}
	}
}

// activateSequentialStep points the active pointer at idx and resets
// (or cascade-activates) that step.
func (s *Scheduler) activateSequentialStep(ss *scope, idx int) {
	ss.activeStep = idx
	s.scopes.changed = true
	m := &ss.members[idx]
	if m.isNode() {
		s.resetLeafNode(m)
		return
	}
	if m.scope != nil {
		s.activateScope(m.scope)
	}
}

// deactivateMember deactivates the member's nested scope, or clears selfChanged on its
// node.
func (s *Scheduler) deactivateMember(m *member) {
	if m.scope != nil {
		s.deactivateScope(m.scope)
		return
	}
	if n := m.node; n != nil {
		n.selfChanged = false
	}
}

// clearTransitionMarks drops the pending marks of ss's own transitions, so a losing
// transition does not act after a sibling fired or after ss restarts. Marks that an
// enclosing scope's transitions hold stay, because that scope has not evaluated them.
func (s *Scheduler) clearTransitionMarks(ss *scope) {
	for i := range ss.transitions {
		s.markedFlags[ss.transitions[i].mark] = 0
	}
}

// deactivateScope marks a scope and every scope nested in it inactive, deactivates
// their leaf-node members, and drops the pending marks of each scope's transitions.
func (s *Scheduler) deactivateScope(ss *scope) {
	if ss.ir.Mode == ir.ScopeModeSequential {
		ss.activeStep = -1
	}
	s.clearTransitionMarks(ss)
	for i := range ss.members {
		s.deactivateMember(&ss.members[i])
	}
	ss.active = false
	ss.partial = false
	s.scopes.changed = true
}

// markChanged propagates the current node's output to downstream nodes, records a fresh
// transition mark, and starts each gated scope that this output activates, unless it
// runs. Conditional edges and activations act only when the source is truthy.
func (s *Scheduler) markChanged(outputIdx int) {
	if outputIdx < 0 || outputIdx >= len(s.currNode.outputs) {
		return
	}
	out := &s.currNode.outputs[outputIdx]
	truthy := s.currNode.IsOutputTruthy(outputIdx)
	if out.markHandleIdx >= 0 {
		s.markedFlags[out.markHandleIdx] = 1
	}
	for _, edge := range out.edges {
		if !edge.conditional || truthy {
			if edge.binding != nil {
				s.runNested(edge.binding)
				continue
			}
			s.changedFlags[edge.targetIdx] = 1
			// A self-mark never unsettles its own pass; it would loop forever.
			if edge.targetIdx != s.currNode.idx &&
				s.visitedFlags[edge.targetIdx] != 0 {
				s.settled = false
			}
		}
	}
	for _, a := range out.activates {
		if !truthy && !a.continuous {
			continue
		}
		// A start of a scope that the walk already reached costs a settle pass.
		if s.start(a) && a.scope.walked == s.pass {
			s.settled = false
		}
	}
}

// start starts the scope of a, or the member that its path names, and reports a start.
func (s *Scheduler) start(a activation) bool {
	ss := a.scope
	if len(a.path) > 0 {
		partial := !ss.active && ss.ir.Mode != ir.ScopeModeSequential
		started := s.startAt(ss, a.path)
		ss.partial = ss.partial || partial
		return started
	}
	// A scope that runs in full does not start again.
	if ss.active && !ss.partial {
		return false
	}
	if ss.active {
		s.deactivateScope(ss)
	}
	s.activateScope(ss)
	return true
}

// startAt starts the member of ss that path names and reports false if it already runs.
func (s *Scheduler) startAt(ss *scope, path []int) bool {
	for i, idx := range path {
		var (
			m          = &ss.members[idx]
			last       = i == len(path)-1
			sequential = ss.ir.Mode == ir.ScopeModeSequential
		)
		if !ss.active {
			ss.active = true
			s.scopes.changed = true
			first := 0
			if sequential {
				first = len(ss.ir.Steps)
			}
			for j := first; j < len(ss.members); j++ {
				s.resetLeafNode(&ss.members[j])
			}
		}
		switch {
		case sequential && (last || ss.activeStep != idx):
			if last && ss.activeStep == idx {
				return false
			}
			if ss.activeStep >= 0 {
				s.deactivateMember(&ss.members[ss.activeStep])
				s.clearTransitionMarks(ss)
			}
			if last {
				s.activateSequentialStep(ss, idx)
				return true
			}
			ss.activeStep = idx
			s.scopes.changed = true
		case !sequential && last:
			if m.scope.active {
				return false
			}
			s.activateScope(m.scope)
			return true
		}
		ss = m.scope
	}
	return false
}

// markSelfChanged schedules the current node to replay on the next cycle
// without an upstream change.
func (s *Scheduler) markSelfChanged() {
	s.currNode.selfChanged = true
}

// markDone records a fresh mark on the current node's ir.DoneParam pseudo-output.
func (s *Scheduler) markDone() {
	if s.currNode.done >= 0 {
		s.markedFlags[s.currNode.done] = 1
	}
}

func (s *Scheduler) reserveStamps(n int) telem.TimeStamp {
	first := s.nextStamp
	s.nextStamp += telem.TimeStamp(n)
	return first
}

// reportError forwards err to the error handler, tagged with the
// currently-executing node's key. No-op if no handler is set.
func (s *Scheduler) reportError(err error) {
	if s.errorHandler != nil {
		s.errorHandler.HandleError(s.nodeCtx.Context, s.currNode.key, err)
	}
}

// setDeadline lowers nextDeadline to d if d is earlier.
func (s *Scheduler) setDeadline(d telem.TimeSpan) {
	if d < s.nextDeadline {
		s.nextDeadline = d
	}
}
