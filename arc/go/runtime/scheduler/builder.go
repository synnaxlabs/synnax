// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scheduler

import (
	"slices"
	"strings"

	"github.com/synnaxlabs/arc/ir"
	rnode "github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// builder assembles a Scheduler from a compiled IR. It owns every piece of
// state needed only during wiring — the node-key map, the per-node
// param-to-ordinal maps, and the running markedFlags handle counter — so
// the resulting Scheduler holds only what the hot path consults. Builder
// state is dropped once build returns; *node pointers stay reachable
// through the Scheduler's scope tree.
type builder struct {
	// nodes maps node key to its runtime *node wrapper. Used to resolve
	// every string-keyed reference in the IR (edge endpoints, activation
	// handles, transition sources, leaf-node members) into a pointer the
	// Scheduler can hold directly.
	nodes map[string]*node
	// nodeIndex maps node key to its dense flag-slice index. Used to
	// resolve edge targets; not retained on the Scheduler.
	nodeIndex map[string]int
	// outputByParam holds the per-node "output name → ordinal" map used
	// to find or allocate matching entries in n.outputs while wiring.
	// One entry per *node; not exposed on node itself so the long-lived
	// wrapper stays lean.
	outputByParam map[*node]map[string]int
	// nextHandleIdx is the next index to assign to a freshly-discovered
	// transition-source handle. After build, this is the final length of
	// the Scheduler's markedFlags slice.
	nextHandleIdx int
	// jumps are the transitions that activate a top-level scope, resolved
	// against the root's members once the whole scope tree exists.
	jumps []jump
}

// jump is transition idx of state, which activates the top-level scope key.
type jump struct {
	state *scope
	idx   int
	key   string
}

// New creates a scheduler from a compiled IR and a set of runtime node instances keyed
// by ir.Node.Key. New returns validate.ErrValidation when a transition or scope
// activation in prog has no kind, when a transition has a target its scope cannot
// reach, or when the path of an activation names no scope.
func New(prog ir.IR, nodes map[string]rnode.Node) (*Scheduler, error) {
	topLevel := set.New[string]()
	for _, stratum := range prog.Root.Strata {
		for _, m := range stratum {
			if m.Scope != nil {
				topLevel.Add(m.Scope.Key)
			}
		}
	}
	if err := validateScope(prog.Root, topLevel); err != nil {
		return nil, err
	}
	return newBuilder(prog, nodes).build(prog), nil
}

// validateScope returns validate.ErrValidation when sc, or any scope nested under it,
// has a transition or activation with an unspecified kind, a transition with no
// target, a parallel transition with a step target, a transition that activates a
// scope missing from topLevel, or an activation with a path that names no scope.
func validateScope(sc ir.Scope, topLevel set.Set[string]) error {
	for _, t := range sc.Transitions {
		if err := validateTransition(sc, t, topLevel); err != nil {
			return err
		}
	}
	for _, a := range sc.Activations {
		if err := validateActivation(sc, a); err != nil {
			return err
		}
	}
	at := &sc
	for _, key := range sc.Start {
		if at = memberScope(at, key); at == nil {
			return errors.Wrapf(
				validate.ErrValidation,
				"scope %s has a start that names no scope: %s",
				sc.Key,
				strings.Join(sc.Start, "."),
			)
		}
	}
	for _, stratum := range sc.Strata {
		for _, m := range stratum {
			if m.Scope != nil {
				if err := validateScope(*m.Scope, topLevel); err != nil {
					return err
				}
			}
		}
	}
	for _, m := range sc.Steps {
		if m.Scope != nil {
			if err := validateScope(*m.Scope, topLevel); err != nil {
				return err
			}
		}
	}
	return nil
}

// memberScope returns the member of sc that is a scope with key, or nil.
func memberScope(sc *ir.Scope, key string) *ir.Scope {
	for _, m := range sc.Steps {
		if m.Scope != nil && m.Scope.Key == key {
			return m.Scope
		}
	}
	for _, stratum := range sc.Strata {
		for _, m := range stratum {
			if m.Scope != nil && m.Scope.Key == key {
				return m.Scope
			}
		}
	}
	return nil
}

func validateActivation(sc ir.Scope, a ir.Activation) error {
	if a.Kind == ir.EdgeKindUnspecified {
		return errors.Wrapf(
			validate.ErrValidation,
			"scope %s has an activation with no kind",
			sc.Key,
		)
	}
	at := &sc
	for _, key := range a.Path {
		if at = memberScope(at, key); at == nil {
			return errors.Wrapf(
				validate.ErrValidation,
				"scope %s has an activation with a path to no scope: %s",
				sc.Key,
				strings.Join(a.Path, "."),
			)
		}
	}
	return nil
}

func validateTransition(sc ir.Scope, t ir.Transition, topLevel set.Set[string]) error {
	if t.Kind == ir.EdgeKindUnspecified {
		return errors.Wrapf(
			validate.ErrValidation,
			"scope %s has a transition with no kind: %s",
			sc.Key,
			t,
		)
	}
	switch target := t.Target.Variant.(type) {
	case nil:
		return errors.Wrapf(
			validate.ErrValidation,
			"scope %s has a transition with no target: %s",
			sc.Key,
			t,
		)
	case ir.StepTarget:
		if sc.Mode == ir.ScopeModeParallel {
			return errors.Wrapf(
				validate.ErrValidation,
				"scope %s has a transition with a step target it cannot take: %s",
				sc.Key,
				t,
			)
		}
	case ir.ScopeTarget:
		if !topLevel.Contains(target.Key) {
			return errors.Wrapf(
				validate.ErrValidation,
				"scope %s has a transition to a scope that is not top-level: %s",
				sc.Key,
				t,
			)
		}
	}
	return nil
}

func newBuilder(prog ir.IR, runtimeNodes map[string]rnode.Node) *builder {
	b := &builder{
		nodes:         make(map[string]*node, len(prog.Nodes)),
		nodeIndex:     make(map[string]int, len(prog.Nodes)),
		outputByParam: make(map[*node]map[string]int, len(prog.Nodes)),
	}
	for i, n := range prog.Nodes {
		b.nodeIndex[n.Key] = i
		rn := &node{
			key:     n.Key,
			idx:     i,
			entry:   n.IsEntryNode(prog.Edges),
			once:    n.IsOnceNode(prog.Nodes, prog.Edges),
			done:    -1,
			Node:    runtimeNodes[n.Key],
			outputs: make([]outputResolved, 0, len(n.Outputs)),
		}
		// Pre-seed outputs in the IR's declared order. Node impls hardcode
		// integer ordinals that match positions in this list; the wiring
		// passes below use getOrCreateOutput, which finds these pre-seeded
		// entries by name via the side map.
		params := make(map[string]int, len(n.Outputs))
		for j, p := range n.Outputs {
			params[p.Name] = j
			rn.outputs = append(rn.outputs, outputResolved{markHandleIdx: -1})
		}
		b.outputByParam[rn] = params
		b.nodes[n.Key] = rn
	}
	return b
}

// build wires edges, materializes the scope tree, and returns a fully
// initialized Scheduler with its root scope activated and its node-context
// callbacks bound. The receiver is no longer needed after this call.
func (b *builder) build(prog ir.IR) *Scheduler {
	for _, edge := range prog.Edges {
		src, ok := b.nodes[edge.Source.Node]
		if !ok {
			continue
		}
		target, ok := b.nodeIndex[edge.Target.Node]
		if !ok {
			continue
		}
		oIdx := b.getOrCreateOutput(src, edge.Source.Param)
		src.outputs[oIdx].edges = append(
			src.outputs[oIdx].edges,
			outEdge{
				targetIdx:   target,
				conditional: edge.Kind == ir.EdgeKindConditional,
			},
		)
	}
	s := &Scheduler{
		changedFlags:     make([]uint8, len(prog.Nodes)),
		selfChangedFlags: make([]uint8, len(prog.Nodes)),
		firedFlags:       make([]uint8, len(prog.Nodes)),
		visitedFlags:     make([]uint8, len(prog.Nodes)),
	}
	// Build the scope state tree rooted at prog.Root. buildScopeState
	// captures activation sources and assigns a dense index to every
	// (node, param) pair that sources a sequential-scope transition.
	// markedFlags is sized after the walk to match the final count.
	s.root = b.buildScopeState(&prog.Root)
	s.markedFlags = make([]uint8, b.nextHandleIdx)
	topLevel := make(map[string]*scope)
	for _, m := range s.root.members {
		if m.scope != nil {
			topLevel[m.scope.ir.Key] = m.scope
		}
	}
	s.scoped = len(topLevel) > 0
	for _, j := range b.jumps {
		j.state.transitionTargets[j.idx] = topLevel[j.key]
	}
	// The root scope is parallel+always-live; seed it active so its strata
	// execute every cycle. Activating it also resets direct members and
	// cascades into any gated children (there won't be any at the root
	// itself, but the recursive reset is harmless).
	s.activateScope(s.root)
	s.nodeCtx = rnode.Context{
		MarkChanged:     s.markChanged,
		MarkSelfChanged: s.markSelfChanged,
		MarkDone:        s.markDone,
		SetDeadline:     s.setDeadline,
		ReserveStamps:   s.reserveStamps,
		ReportError:     s.reportError,
	}
	return s
}

// buildScopeState recursively constructs a scope mirror of the IR scope
// tree. The returned state is inert — activation runs only after build
// returns, via Scheduler.activateScope on the root.
func (b *builder) buildScopeState(sc *ir.Scope) *scope {
	state := &scope{
		ir:         sc,
		activeStep: -1,
	}
	buildMember := func(m ir.Member) member {
		ms := member{key: m.Key()}
		switch {
		case m.NodeKey != nil:
			ms.node = b.nodes[*m.NodeKey]
		case m.Scope != nil:
			ms.scope = b.buildScopeState(m.Scope)
		}
		return ms
	}
	switch sc.Mode {
	case ir.ScopeModeParallel:
		for _, stratum := range sc.Strata {
			for _, m := range stratum {
				state.members = append(state.members, buildMember(m))
			}
		}
	case ir.ScopeModeSequential:
		for _, m := range sc.Steps {
			state.members = append(state.members, buildMember(m))
		}
		// Strata variable nodes trail the steps so step indices stay stable.
		for _, stratum := range sc.Strata {
			for _, m := range stratum {
				state.members = append(state.members, buildMember(m))
			}
		}
	case ir.ScopeModeUnspecified:
		if !sc.IsZero() {
			panic("scope " + sc.Key + " has no mode")
		}
	default:
		panic("unknown scope mode " + sc.Mode.String())
	}
	state.memberByKey = make(map[string]int, len(state.members))
	for i, m := range state.members {
		state.memberByKey[m.key] = i
	}
	if sc.Liveness == ir.LivenessGated {
		b.registerActivations(state)
	}
	state.start = memberPath(state, sc.Start)
	b.resolveTransitions(state, sc.Transitions)
	return state
}

// registerActivations puts each activation of state, a gated scope (an entry point or
// an anonymous body's trigger), on the source node's per-output table, so markChanged
// needs
// zero scheduler-wide lookups.
func (b *builder) registerActivations(state *scope) {
	for _, a := range state.ir.Activations {
		src, ok := b.nodes[a.On.Node]
		if !ok {
			continue
		}
		oidx := b.getOrCreateOutput(src, a.On.Param)
		src.outputs[oidx].activates = append(
			src.outputs[oidx].activates,
			activation{
				scope:      state,
				continuous: a.Kind == ir.EdgeKindContinuous,
				path:       memberPath(state, a.Path),
			},
		)
	}
}

// memberPath returns the index of each member that keys names, from state down.
func memberPath(state *scope, keys []string) []int {
	if len(keys) == 0 {
		return nil
	}
	path := make([]int, len(keys))
	for i, key := range keys {
		path[i] = slices.IndexFunc(state.members, func(m member) bool {
			return m.scope != nil && m.key == key
		})
		state = state.members[path[i]].scope
	}
	return path
}

// resolveTransitions populates the parallel transition slices on state from
// the IR's transition list. Each transition's on-handle is resolved to a
// (*node, outputIdx) pair so the hot-path truthy check is a single virtual
// call. The handle is also assigned a dense markedFlags index for the
// fresh-mark check, and the source node is mapped back to its owning
// member so transitions originating in inactive siblings can be skipped.
// Transitions whose on-node is unknown get nil/-1 throughout and are
// silently skipped at evaluation time.
func (b *builder) resolveTransitions(state *scope, transitions []ir.Transition) {
	nodeToMember := make(map[*node]int)
	// Only steps own transitions; trailing strata variable nodes stay external.
	for i := range state.members[:len(state.ir.Steps)] {
		collectMemberNodes(&state.members[i], i, nodeToMember)
	}
	state.transitionOwner = make([]int, len(transitions))
	state.transitionOnIdx = make([]int, len(transitions))
	state.transitionOnNode = make([]*node, len(transitions))
	state.transitionOnOutputIdx = make([]int, len(transitions))
	state.transitionTargets = make([]*scope, len(transitions))
	for i, t := range transitions {
		if target, ok := t.Target.Variant.(ir.ScopeTarget); ok {
			b.jumps = append(b.jumps, jump{state: state, idx: i, key: target.Key})
		}
		on, ok := b.nodes[t.On.Node]
		if !ok {
			state.transitionOwner[i] = -1
			state.transitionOnIdx[i] = -1
			state.transitionOnOutputIdx[i] = -1
			continue
		}
		oIdx := b.getOrCreateOutput(on, t.On.Param)
		if on.outputs[oIdx].markHandleIdx == -1 {
			on.outputs[oIdx].markHandleIdx = b.nextHandleIdx
			b.nextHandleIdx++
		}
		if t.On.Param == ir.DoneParam {
			on.done = on.outputs[oIdx].markHandleIdx
		}
		state.transitionOnNode[i] = on
		state.transitionOnOutputIdx[i] = oIdx
		state.transitionOnIdx[i] = on.outputs[oIdx].markHandleIdx
		if owner, ok := nodeToMember[on]; ok {
			state.transitionOwner[i] = owner
		} else {
			state.transitionOwner[i] = -1
		}
	}
	// Pre-filter transitions per step so evaluateTransitions can iterate
	// a short list instead of scanning all N transitions per cascade step.
	// Each step's list contains transitions owned by that step plus
	// every external transition (owner == -1), in source order. A parallel
	// scope evaluates its exits directly.
	if state.ir.Mode != ir.ScopeModeSequential {
		return
	}
	state.transitionsForStep = make([][]int, len(state.members))
	for m := range state.members {
		var list []int
		for i, owner := range state.transitionOwner {
			if owner == -1 || owner == m {
				list = append(list, i)
			}
		}
		state.transitionsForStep[m] = list
	}
}

// getOrCreateOutput returns the node-local output index for the given
// param, allocating a fresh entry in n.outputs if the param is not yet
// known. Used by every wiring pass — edges, transition sources, and
// activation sources — onto the owning node.
func (b *builder) getOrCreateOutput(n *node, param string) int {
	params := b.outputByParam[n]
	if idx, ok := params[param]; ok {
		return idx
	}
	idx := len(n.outputs)
	n.outputs = append(n.outputs, outputResolved{markHandleIdx: -1})
	params[param] = idx
	return idx
}

// collectMemberNodes adds every node owned (directly or transitively) by
// the given member to the provided map, tagged with the member index.
// Unresolved node keys are skipped.
func collectMemberNodes(m *member, idx int, out map[*node]int) {
	if m.isNode() {
		if m.node != nil {
			out[m.node] = idx
		}
		return
	}
	if m.scope != nil {
		for i := range m.scope.members {
			collectMemberNodes(&m.scope.members[i], idx, out)
		}
	}
}
