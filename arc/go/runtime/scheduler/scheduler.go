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
	"slices"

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
	// idx is the node's position in changedFlags / selfChangedFlags.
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
	// memberByKey resolves `=> name` transition targets to member indices.
	memberByKey map[string]int
	// start is the index of each member down to the one that the scope starts at.
	start []int
	// transitionOwner[i] is the step index that owns transition i's
	// `on`-handle source, or -1 if the source is outside this scope.
	// Transitions owned by inactive steps are skipped each cycle.
	transitionOwner []int
	// transitionOnIdx[i] is the markedFlags index for transition i's
	// `on`-handle, or -1 if unresolved.
	transitionOnIdx []int
	// transitionOnNode[i] is the source node of transition i's `on`-handle,
	// or nil if unresolved.
	transitionOnNode []*node
	// transitionOnOutputIdx[i] is the output ordinal on transitionOnNode[i]
	// for transition i's `on`-handle, or -1 if unresolved. Paired with
	// transitionOnNode[i] so the truthy check is a direct virtual call.
	transitionOnOutputIdx []int
	// transitionTargets[i] is the top-level scope that transition i activates
	// after it exits this scope, or nil.
	transitionTargets []*scope
	// transitionsForStep[s] holds transition indices to evaluate when
	// step s is active, in source order. Each entry is the union of:
	//   - transitions whose owner is s (sourced inside that step)
	//   - transitions whose owner is -1 (sourced outside the scope, always
	//     evaluated)
	// Pre-computed once at construction so evaluateTransitions iterates a
	// short per-step list instead of the full transitions slice. Reduces
	// sequential-cascade work from O(N²) to O(N·K) where K is the typical
	// per-step transition count (almost always 1).
	transitionsForStep [][]int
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
	// selfChangedFlags[i] is set by node i via MarkSelfChanged to request
	// replay on the next cycle. Cleared when the replay runs or when the
	// owning member is deactivated.
	selfChangedFlags []uint8
	// firedFlags[i] is set when node i runs and cleared on (re)activation, except
	// for a once node. An entry node with the flag set skips the unconditional
	// stratum-0 dispatch.
	firedFlags []uint8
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
	// cycleNow is the stamp the current cycle began at.
	cycleNow telem.TimeStamp
	// nextStamp is the first stamp ReserveStamps has not handed out this cycle.
	nextStamp telem.TimeStamp
	// scopeHandler receives the active paths after a cycle that changed them; nil
	// drops them.
	scopeHandler ScopeHandler
	// scopesChanged is set when a scope starts, changes step, or stops, and cleared
	// at the end of the cycle.
	scopesChanged bool
	// paths are the active paths the scope handler last received.
	paths [][]string
	// pathsReported is true once the scope handler has received paths.
	pathsReported bool
	// scoped is true when the program has a top-level scope.
	scoped bool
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

// ScopeHandler receives the paths of each active top-level scope of a program, in
// program order. A path is the label of the top-level scope, then the label of each
// active scope below it. A sequence adds its active step. A stage adds a path for each
// active scope in it. A scope with no label adds nothing.
type ScopeHandler func(ctx context.Context, paths [][]string)

// SetScopeHandler configures the handler that receives the active paths at the end of
// the first cycle after it is set, and at the end of each cycle that changes them. A
// cycle that changes no path does not call the handler, and a program with no
// top-level scope never calls it.
func (s *Scheduler) SetScopeHandler(handler ScopeHandler) {
	s.scopeHandler = handler
	s.scopesChanged, s.pathsReported = true, false
}

func (s *Scheduler) activePaths() [][]string {
	var paths [][]string
	for i := range s.root.members {
		if top := s.root.members[i].scope; top != nil && top.active {
			paths = append(paths, pathsBelow(top, nil)...)
		}
	}
	return paths
}

// pathsBelow returns each path of labels through sc that is longer than prefix.
func pathsBelow(sc *scope, prefix []string) [][]string {
	own := prefix
	if sc.ir.Label != "" {
		own = append(slices.Clip(prefix), sc.ir.Label)
	}
	var deeper [][]string
	if sc.ir.Mode != ir.ScopeModeSequential {
		for i := range sc.members {
			if child := sc.members[i].scope; child != nil && child.active {
				deeper = append(deeper, pathsBelow(child, own)...)
			}
		}
	} else if sc.activeStep >= 0 {
		if child := sc.members[sc.activeStep].scope; child != nil {
			deeper = pathsBelow(child, own)
		}
	}
	if len(deeper) > 0 || len(own) == len(prefix) {
		return deeper
	}
	return [][]string{own}
}

// reportScopes passes the active paths to the scope handler when a scope changed this
// cycle and the paths differ from the last ones it received.
func (s *Scheduler) reportScopes(ctx context.Context) {
	if !s.scopesChanged || s.scopeHandler == nil || !s.scoped {
		return
	}
	s.scopesChanged = false
	paths := s.activePaths()
	if s.pathsReported && slices.EqualFunc(s.paths, paths, slices.Equal) {
		return
	}
	s.paths, s.pathsReported = paths, true
	s.scopeHandler(ctx, paths)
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
	s.cycleNow, s.nextStamp = cycle.Now, cycle.Now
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
	s.reportScopes(ctx)
	if s.nextStamp == s.cycleNow {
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
	idx := m.node.idx
	s.visitedFlags[idx] = 1
	wasSelfChanged := s.selfChangedFlags[idx] != 0
	if wasSelfChanged {
		s.selfChangedFlags[idx] = 0
	}
	forced := stratumIdx == 0 && (!m.node.entry || s.firedFlags[idx] == 0)
	if forced || s.changedFlags[idx] != 0 || wasSelfChanged {
		s.changedFlags[idx] = 0
		s.firedFlags[idx] = 1
		s.currNode = m.node
		s.currNode.Next(s.nodeCtx)
	}
}

// evaluateTransitions fires the first transition whose `on` handle was freshly marked
// by the active step this cycle, and is truthy unless the transition is continuous.
// Inactive-owner transitions and stale outputs without a fresh mark are both ignored —
// the latter prevents latched comparisons from driving repeat transitions. Iterates the
// pre-filtered transitionsForStep list for the active step, which interleaves external
// transitions and the active step's own transitions in source order. Returns true if a
// transition fired.
func (s *Scheduler) evaluateTransitions(ss *scope) bool {
	if ss.activeStep < 0 || ss.activeStep >= len(ss.transitionsForStep) {
		return false
	}
	for _, i := range ss.transitionsForStep[ss.activeStep] {
		if !s.fires(ss, i) {
			continue
		}
		s.deactivateMember(&ss.members[ss.activeStep])
		s.clearTransitionMarks(ss)
		step, ok := ss.ir.Transitions[i].Target.Variant.(ir.StepTarget)
		if !ok {
			s.exit(ss, i)
			return true
		}
		idx, ok := ss.memberByKey[step.Key]
		if !ok {
			return false
		}
		s.activateSequentialStep(ss, idx)
		return true
	}
	return false
}

// evaluateExits fires the first exit of a parallel scope, in source order, whose `on`
// handle was freshly marked this cycle and is truthy unless the exit is continuous.
func (s *Scheduler) evaluateExits(ss *scope) {
	for i := range ss.ir.Transitions {
		if s.fires(ss, i) {
			s.exit(ss, i)
			return
		}
	}
}

// fires reports whether transition i of ss has a fresh mark and, unless the transition
// is continuous, a truthy output. A firing transition consumes its mark.
func (s *Scheduler) fires(ss *scope, i int) bool {
	handleIdx := ss.transitionOnIdx[i]
	if handleIdx < 0 || s.markedFlags[handleIdx] == 0 {
		return false
	}
	if ss.ir.Transitions[i].Kind != ir.EdgeKindContinuous &&
		!ss.transitionOnNode[i].IsOutputTruthy(ss.transitionOnOutputIdx[i]) {
		return false
	}
	s.markedFlags[handleIdx] = 0
	return true
}

// exit deactivates ss through transition i, then activates the transition's target
// unless it is already active. Activating a target costs a settle pass, so the target
// runs this cycle wherever the walk visits it. A target equal to ss restarts it.
func (s *Scheduler) exit(ss *scope, i int) {
	s.deactivateScope(ss)
	target := ss.transitionTargets[i]
	if target == nil || target.active {
		return
	}
	s.activateScope(target)
	s.settled = false
}

// resetLeafNode clears selfChanged and fired and calls Reset on m's node. A once
// node keeps its fired flag.
func (s *Scheduler) resetLeafNode(m *member) {
	if n := m.node; m.isNode() && n != nil {
		s.selfChangedFlags[n.idx] = 0
		if !n.once {
			s.firedFlags[n.idx] = 0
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
	s.scopesChanged = true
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
	s.scopesChanged = true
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
		s.selfChangedFlags[n.idx] = 0
	}
}

// clearTransitionMarks drops the pending marks of ss's own transitions, so a losing
// transition does not act after a sibling fired or after ss restarts. Marks that an
// enclosing scope's transitions hold stay, because that scope has not evaluated them.
func (s *Scheduler) clearTransitionMarks(ss *scope) {
	for _, h := range ss.transitionOnIdx {
		if h >= 0 {
			s.markedFlags[h] = 0
		}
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
	s.scopesChanged = true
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
			s.scopesChanged = true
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
			s.scopesChanged = true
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
	s.selfChangedFlags[s.currNode.idx] = 1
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
