// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/authority"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/flow"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/analyzer/structs"
	"github.com/synnaxlabs/arc/analyzer/timegroup"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/compiler"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stratifier"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// triggerParam is the input of a call that a wire only activates. The `$` keeps it
// apart from every parameter name a function can declare.
const triggerParam = "$trigger"

// keyGenerator produces globally unique IR node keys. It maintains a running
// per-role counter so that successive channel reads, writes, or function
// invocations with the same logical name receive distinct keys.
type keyGenerator struct {
	occurrences map[string]int
	synthFuncs  *ir.Functions
	// prefix is the import path of the module being lowered, empty for an
	// automation. It keeps a module's keys apart from its importer's.
	prefix string
}

func newKeyGenerator(synthFuncs *ir.Functions, prefix string) *keyGenerator {
	return &keyGenerator{
		occurrences: make(map[string]int),
		synthFuncs:  synthFuncs,
		prefix:      prefix,
	}
}

func (kg *keyGenerator) generate(role, name string) string {
	base := role
	if name != "" {
		base = role + "_" + name
	}
	count := kg.occurrences[base]
	kg.occurrences[base]++
	key := fmt.Sprintf("%s_%d", base, count)
	if kg.prefix != "" {
		return kg.prefix + "." + key
	}
	return key
}

// seqFrame tracks state for a single sequential Scope that is currently being
// analyzed. Transitions collected on the frame are copied onto the emitted
// Scope when the frame is popped.
type seqFrame struct {
	// name is the scope key of the sequence being built.
	name string
	// body is the sequence that the frame lowers.
	body *symbol.Symbol
	// memberKeys holds the ordered keys of each member declared by the source
	// (stage name, nested sequence name, or synthesized step_N or $step_N). Used to
	// resolve `=> next`.
	memberKeys []string
	// names holds the member keys that the source declares by name. Only these can be
	// the target of `=> X`, so a synthesized step key never shadows an outer stage.
	names set.Set[string]
	// activeIdx is the index into memberKeys currently being analyzed.
	activeIdx int
	// transitions accumulates the scope's transitions in source order.
	transitions []ir.Transition
	// escalatesCompletion hands the sequence's completion to enclosing frames
	// instead of exiting here; set when the sequence is a step of its parent.
	escalatesCompletion bool
	// starts holds each go to a member of a variable that is a step of the sequence.
	starts []pathStart
}

// pathStart is a go to the member at the path of a, in the copy of a body of variable.
type pathStart struct {
	variable *symbol.Symbol
	key      string
	a        ir.Activation
}

// nextMember returns the key of the member that follows the currently active
// one, or the empty string if the current member is the last.
func (f *seqFrame) nextMember() string {
	if f == nil || f.activeIdx+1 >= len(f.memberKeys) {
		return ""
	}
	return f.memberKeys[f.activeIdx+1]
}

// shellBuilder tracks the Layer-2 execution-shell state while the analyzer
// walks flow, stage, and sequence constructs. It records transitions against
// the enclosing sequential scopes and registers pending activations that will
// be stamped onto top-level Scope members once the main loop is done.
type shellBuilder struct {
	stack       []*seqFrame
	activations map[string][]ir.Activation
	// bodyNodes accumulates the flat IR of every lowered anonymous body and instance.
	bodyNodes []ir.Node
	// instanceKey is the scope key of the instance being lowered, empty outside one.
	instanceKey string
	// args holds the constant or the channel of each parameter of the instance.
	args map[*symbol.Symbol]argument
	// exits holds the transitions of the stage being lowered when it is not a step,
	// so `next` ends that stage. Nil in a step, where `next` completes the step.
	exits *[]ir.Transition
	// outer holds the transitions of the top-level stage or sequence being lowered, so
	// a go to a top-level variable ends it. Nil at the top level.
	outer *[]ir.Transition
	// lines maps the key of each top-level scope to the source line that starts it.
	lines map[string]int
	// names maps the key of a copy of a body to the variable that names it.
	names map[string]*symbol.Symbol
	// places maps a copy of a body that is a step to the source line of the step.
	places map[*ir.Scope]int
	// hidden holds each scope that a status never shows.
	hidden set.Set[*ir.Scope]
	// members maps the key of a copy of a body to the variables that it declares.
	members map[string]map[*symbol.Symbol]varEntry
	// starts holds each go to a member of a variable that is no step of a sequence.
	starts []pathStart
	// synthByAST maps each anonymous-body declaration to its synth scope, keyed by
	// the declaration's parser node.
	synthByAST map[antlr.ParserRuleContext]*symbol.Symbol
	// varNodes maps a variable's symbol to its runtime nodes.
	varNodes map[*symbol.Symbol]varEntry
	// rootNodes hold always-live nodes: registers, derefs, and dispatchers.
	rootNodes []*ir.Node
	// declaring holds each declaration whose copy of a body is being lowered.
	declaring set.Set[declaration]
	// reserved maps a top-level variable to the key of its copy, set at its first use.
	reserved map[*symbol.Symbol]string
	// lowering holds each top-level variable whose copy is being lowered.
	lowering set.Set[*symbol.Symbol]
	// callCopies maps each call that is an argument to the variable of its copy.
	callCopies map[antlr.ParserRuleContext]*symbol.Symbol
	// edges accumulates every walk-emitted edge, flushed into the program.
	edges []ir.Edge
	// sources maps the key of each node of a flow or a call to its statement.
	sources map[string]antlr.ParserRuleContext
	// argNodes holds the key of each node that uses the channel of an argument.
	argNodes set.Set[string]
	// indirect holds the key of each node that writes a channel through an argument or
	// an alias.
	indirect set.Set[string]
	// uses maps the key of each node of a copy to a note with the line that makes it.
	uses map[string]string
	// copied holds each named stage or sequence that has a copy in the program.
	copied set.Set[*symbol.Symbol]
	// drafts holds the scratch copy of each named stage or sequence.
	drafts []draft
}

// draft is the scratch copy of a named stage or sequence that the loop check reads.
type draft struct {
	body  *symbol.Symbol
	scope ir.Scope
	shell *shellBuilder
}

// varEntry holds a variable's runtime nodes: every reassignment writes the
// register; deref serves reads when the register holds an indirection.
type varEntry struct {
	init     *ir.Node
	register *ir.Node
	deref    *ir.Node
	disp     *dispatcher
	// scope is the copy of a stage or sequence that the variable names.
	scope *ir.Scope
	// frame is the frame of the sequence that holds scope as a step, nil for no step.
	frame *seqFrame
	// key is the key of scope, set before the copy is lowered at its place.
	key string
}

// argument is what a call binds to a parameter.
type argument struct {
	// value is the constant of a value parameter.
	value any
	// variable is the node that holds a value parameter that is not a constant.
	variable *ir.Node
	// init is the node that sets variable when the copy starts.
	init *ir.Node
	// channel is the key of the channel bound to a channel parameter.
	channel uint32
	// name is the name of the channel bound to a channel parameter.
	name string
	// body is what a stage or sequence parameter names.
	body *bodyRef
}

// bodyRef is what a call passes to a stage or sequence parameter.
type bodyRef struct {
	// site is the argument that names the stage or sequence.
	site antlr.ParserRuleContext
	// name is the text of the argument, with the member that the parameter names.
	name string
	// frame is the frame of the sequence that holds step, nil when it is out of reach.
	frame *seqFrame
	// step is the key of a step of the caller, empty for any other argument.
	step string
	// variable names the copy of a body that the parameter starts, nil for a step.
	variable *symbol.Symbol
	// path is the member of that copy of a body that the parameter names, or empty.
	path string
	// owned is true for a call, whose copy the stage or sequence that takes it owns.
	owned bool
	// bind returns the arguments of a new copy of the body of variable.
	bind func() (map[*symbol.Symbol]argument, bool)
}

// id returns text that is equal only for a parameter that names the same thing.
func (r *bodyRef) id() string {
	if r.variable != nil {
		return fmt.Sprintf("v%p.%s", r.variable, r.path)
	}
	return fmt.Sprintf("s%p.%s", r.frame, r.step)
}

// member returns what r names at the dotted path tail under it, or r for no path.
func (r *bodyRef) member(
	diag *diagnostics.Diagnostics,
	tail string,
) (*bodyRef, bool) {
	// A declaration with no call has no stage or sequence to check.
	if tail == "" || (r.step == "" && r.variable == nil) {
		return r, true
	}
	path := tail
	if r.path != "" {
		path = r.path + "." + tail
	}
	if r.variable == nil || r.variable.Target.BodyMember(path) == nil {
		diag.Add(
			codes.ChannelUndefined.Atf(
				r.site,
				"channel %s.%s does not exist",
				r.name,
				tail,
			),
		)
		return nil, false
	}
	use := strings.TrimSuffix(r.name, "."+r.path)
	if d, ok := flow.PartialStart(r.site, use, r.variable.Target, path); ok {
		diag.Add(d)
		return nil, false
	}
	m := *r
	m.path, m.name = path, r.name+"."+tail
	return &m, true
}

// declaration identifies one lowering of the copy of a body that a declaration makes.
type declaration struct {
	// site is the declaration of a variable.
	site antlr.ParserRuleContext
	// bound identifies each stage or sequence that the holder of site got.
	bound string
}

// declarationAt returns the declaration at site for the copy being lowered now.
func (s *shellBuilder) declarationAt(site antlr.ParserRuleContext) declaration {
	var bound []string
	for _, arg := range s.args {
		// A step cannot reach the copy of a body that a declaration makes.
		if ref := arg.body; ref != nil && ref.variable != nil {
			bound = append(bound, ref.id())
		}
	}
	slices.Sort(bound)
	return declaration{site: site, bound: strings.Join(bound, ",")}
}

// dispatcher pairs a variable's mux node with its ordered branch function keys.
type dispatcher struct {
	node     *ir.Node
	branches []string
}

// readNode returns the node a read of the variable references: the deref for
// an exprRead, the register for a const; an alias reads through channel nodes.
func (e varEntry) readNode(sym *symbol.Symbol) *ir.Node {
	if e.deref != nil {
		return e.deref
	}
	if sym.Type.Kind != types.KindChan {
		return e.register
	}
	return nil
}

func newShellBuilder(
	synthByAST map[antlr.ParserRuleContext]*symbol.Symbol,
) *shellBuilder {
	return &shellBuilder{
		activations: map[string][]ir.Activation{},
		synthByAST:  synthByAST,
		varNodes:    map[*symbol.Symbol]varEntry{},
		lines:       map[string]int{},
		places:      map[*ir.Scope]int{},
		hidden:      set.Set[*ir.Scope]{},
		names:       map[string]*symbol.Symbol{},
		members:     map[string]map[*symbol.Symbol]varEntry{},
		sources:     map[string]antlr.ParserRuleContext{},
		argNodes:    set.Set[string]{},
		indirect:    set.Set[string]{},
		uses:        map[string]string{},
		copied:      set.Set[*symbol.Symbol]{},
		declaring:   set.Set[declaration]{},
		reserved:    map[*symbol.Symbol]string{},
		lowering:    set.Set[*symbol.Symbol]{},
		callCopies:  map[antlr.ParserRuleContext]*symbol.Symbol{},
	}
}

// callCopy returns the variable of the copy of body that the call expr makes for param.
func (s *shellBuilder) callCopy(
	expr antlr.ParserRuleContext,
	param, body *symbol.Symbol,
) *symbol.Symbol {
	variable, ok := s.callCopies[expr]
	if !ok {
		// No line outside the stage or sequence of param can name the variable.
		variable = &symbol.Symbol{
			Name:   param.Name,
			Kind:   symbol.KindVariable,
			Type:   body.Type,
			Target: body,
			Parent: param.Parent,
		}
		s.callCopies[expr] = variable
	}
	return variable
}

// registerVar records sym's nodes for the end-of-analysis flush.
func (s *shellBuilder) registerVar(sym *symbol.Symbol, e varEntry) {
	s.varNodes[sym] = e
	if e.register != nil {
		s.rootNodes = append(s.rootNodes, e.register)
	}
	if e.deref != nil {
		s.rootNodes = append(s.rootNodes, e.deref)
	}
	if e.disp != nil {
		s.rootNodes = append(s.rootNodes, e.disp.node)
	}
}

// enter starts the lowering of an instance and returns the function that ends it.
func (s *shellBuilder) enter(key string, args map[*symbol.Symbol]argument) func() {
	outerKey, outerArgs, outerVars := s.instanceKey, s.args, s.varNodes
	// The body reads the variables and the parameters declared outside it.
	s.instanceKey, s.varNodes = key, maps.Clone(s.varNodes)
	s.args = make(map[*symbol.Symbol]argument, len(outerArgs)+len(args))
	maps.Copy(s.args, outerArgs)
	for param, arg := range args {
		// A copy of the same body around this one can bind param in the other map.
		delete(s.args, param)
		delete(s.varNodes, param)
		if arg.variable == nil {
			s.args[param] = arg
			continue
		}
		// The body reads a parameter that is not a constant as it reads a variable.
		s.varNodes[param] = varEntry{init: arg.init, register: arg.variable}
	}
	return func() {
		s.members[key] = s.varNodes
		s.instanceKey, s.args, s.varNodes = outerKey, outerArgs, outerVars
	}
}

// scopeKey returns the key of the body that sym names, unique for each instance.
func (s *shellBuilder) scopeKey(sym *symbol.Symbol) string {
	if s.instanceKey == "" {
		return sym.QualifiedName()
	}
	return s.instanceKey + "." + sym.Name
}

// channelKey returns the key of the channel that sym names, aliases, or is bound to.
func (s *shellBuilder) channelKey(sym *symbol.Symbol) uint32 {
	if arg, ok := s.args[sym]; ok {
		return arg.channel
	}
	return declaredKey(sym)
}

// channelName returns the name of the channel that sym names or is bound to.
func (s *shellBuilder) channelName(sym *symbol.Symbol) string {
	if arg, ok := s.args[sym]; ok {
		return arg.name
	}
	return sym.Name
}

// addArgNode records the node key if an argument binds the channel that sym names.
func (s *shellBuilder) addArgNode(sym *symbol.Symbol, key string) {
	if _, ok := s.args[sym]; ok {
		s.argNodes.Add(key)
	}
}

// addIndirect records the node key if sym reaches its channel through an argument or
// an alias.
func (s *shellBuilder) addIndirect(sym *symbol.Symbol, key string) {
	if _, ok := s.args[sym]; ok || sym.SourceID != nil {
		s.indirect.Add(key)
	}
}

// declaredKey returns the key of the channel that sym names or aliases, with no
// argument bound.
func declaredKey(sym *symbol.Symbol) uint32 {
	if sym.SourceID != nil {
		return uint32(*sym.SourceID)
	}
	return uint32(sym.ID)
}

// pushSeq declares a new sequential frame with the given steps.
func (s *shellBuilder) pushSeq(name string, steps []stepInfo) *seqFrame {
	frame := &seqFrame{
		name:       name,
		memberKeys: make([]string, len(steps)),
		names:      make(set.Set[string], len(steps)),
	}
	for i, step := range steps {
		frame.memberKeys[i] = step.key
		if step.named {
			frame.names.Add(step.key)
		}
	}
	s.stack = append(s.stack, frame)
	return frame
}

// popSeq removes the innermost sequence frame.
func (s *shellBuilder) popSeq() {
	if len(s.stack) > 0 {
		s.stack = s.stack[:len(s.stack)-1]
	}
}

// top returns the innermost sequence frame, or nil when no sequence is being
// analyzed (module-scope flow).
func (s *shellBuilder) top() *seqFrame {
	if len(s.stack) == 0 {
		return nil
	}
	return s.stack[len(s.stack)-1]
}

// addTransition appends a transition to the innermost sequence frame. Panics
// if no sequence is active; callers must check top() first.
func (s *shellBuilder) addTransition(t ir.Transition) {
	s.stack[len(s.stack)-1].transitions = append(
		s.stack[len(s.stack)-1].transitions, t,
	)
}

// addTransitionTo appends a transition to a specific frame, not necessarily
// the innermost. Used when a cross-level `=> X` resolves to a frame further
// up the stack — the transition must live on the frame that owns X so the
// scheduler advances that frame's active step.
func (s *shellBuilder) addTransitionTo(f *seqFrame, t ir.Transition) {
	f.transitions = append(f.transitions, t)
}

// addCompletion wires the completion of the innermost frame's active member with the
// given kind: it advances to the next member, or completes the sequence through the
// nearest frame that can take it.
func (s *shellBuilder) addCompletion(on ir.Handle, kind ir.EdgeKind) {
	for i := len(s.stack) - 1; ; i-- {
		f := s.stack[i]
		if next := f.nextMember(); next != "" {
			s.addTransitionTo(f, ir.Transition{
				On:     on,
				Kind:   kind,
				Target: ir.Target{Variant: ir.StepTarget{Key: next}},
			})
			return
		}
		if !f.escalatesCompletion || i == 0 {
			s.addTransitionTo(f, ir.Transition{
				On:     on,
				Kind:   kind,
				Target: ir.Target{Variant: ir.ExitTarget{}},
			})
			return
		}
	}
}

// resolveTargetFrame walks the shell stack innermost-first and returns the
// first frame that declares a member with name, or nil if none does. This
// implements the lexical-scope rule for `=> X`: innermost enclosing sequence
// that has X as a member wins (so local names shadow outer ones).
func (s *shellBuilder) resolveTargetFrame(name string) *seqFrame {
	for _, v := range slices.Backward(s.stack) {
		if v.names.Contains(name) {
			return v
		}
	}
	return nil
}

// registerActivation records that the scope named key should be activated by
// the given handle. The activation is stamped onto the emitted Scope by the
// main Analyze loop once all top-level items have been processed.
func (s *shellBuilder) registerActivation(key string, on ir.Handle, kind ir.EdgeKind) {
	s.activations[key] = append(s.activations[key], ir.Activation{On: on, Kind: kind})
}

// ownExits makes exits the destination of `next` and returns the function that
// restores the destination before it.
func (s *shellBuilder) ownExits(exits *[]ir.Transition) func() {
	outer := s.exits
	s.exits = exits
	return func() { s.exits = outer }
}

// ownOuter makes exits the transitions of the top-level stage or sequence, unless one
// already holds what is being lowered. It returns the function that undoes this.
func (s *shellBuilder) ownOuter(exits *[]ir.Transition) func() {
	if s.outer != nil {
		return func() {}
	}
	s.outer = exits
	return func() { s.outer = nil }
}

// frameStarts returns the start of each line that goes to a part of a step of f.
func (s *shellBuilder) frameStarts(f *seqFrame) []ir.Activation {
	starts := make([]ir.Activation, 0, len(f.starts))
	for _, start := range f.starts {
		// The sequence goes to the step of the variable, which starts at the member.
		a := s.memberKeys(start)
		a.Path = append([]string{start.key}, a.Path...)
		starts = append(starts, a)
	}
	return starts
}

// labelScopes gives each scope in members the label that a status shows for it.
func labelScopes(members ir.Members, shell *shellBuilder) {
	starts := map[string]int{}
	for _, m := range members {
		if m.Scope != nil {
			starts[m.Scope.Label]++
		}
	}
	for _, m := range members {
		if m.Scope == nil {
			continue
		}
		// One of several copies of a body shows the variable or the line that names it.
		if name := m.Scope.Label; name != "" && starts[name] > 1 {
			tag := strconv.Itoa(shell.lines[m.Scope.Key])
			if variable, named := shell.names[m.Scope.Key]; named &&
				variable.AST != nil {
				tag = variable.QualifiedName()
			}
			m.Scope.Label = fmt.Sprintf("%s[%s]", name, tag)
		}
		labelMembers(m.Scope, shell, true)
	}
}

// labelMembers labels each scope in scope. A status shows a scope in a stage only if
// a variable names it, so only that scope and the steps under it have a label.
func labelMembers(scope *ir.Scope, shell *shellBuilder, shown bool) {
	if !shown {
		scope.Label = ""
	} else if scope.Label == "" {
		scope.Label = scope.Key
	}
	var (
		members = slices.Concat(slices.Concat(scope.Strata...), scope.Steps)
		first   = len(members) - len(scope.Steps)
		copies  = map[string]int{}
		tags    = make([]string, len(members))
	)
	for i, m := range members {
		if m.Scope == nil || m.Scope.Label == "" {
			continue
		}
		if variable := shell.names[m.Scope.Key]; variable != nil {
			tags[i] = variable.Name
		} else if line, placed := shell.places[m.Scope]; placed && shown && i >= first {
			tags[i] = strconv.Itoa(line)
		}
		if tags[i] != "" {
			copies[m.Scope.Label]++
		}
	}
	for i, m := range members {
		if m.Scope == nil {
			continue
		}
		// One of several copies of a body shows the variable or the line that names it.
		if tags[i] != "" && copies[m.Scope.Label] > 1 {
			m.Scope.Label = fmt.Sprintf("%s[%s]", m.Scope.Label, tags[i])
		}
		// SY-8086: a call in a stage has no variable, so a status shows no row for it.
		named := shell.names[m.Scope.Key] != nil
		labelMembers(
			m.Scope,
			shell,
			(named || (shown && i >= first)) && !shell.hidden.Contains(m.Scope),
		)
	}
}

// applyTransitionIntent records a transition or an activation against the shell
// for a firing handle. Exactly one of isNext, memberKey, activateKey, and variable is
// honored, in that priority. A zero intent is a no-op.
func (s *shellBuilder) applyTransitionIntent(
	on ir.Handle,
	kind ir.EdgeKind,
	intent transitionIntent,
) {
	switch {
	case intent.isNext:
		if s.exits == nil {
			s.addCompletion(on, kind)
			return
		}
		*s.exits = append(*s.exits, ir.Transition{
			On:     on,
			Kind:   kind,
			Target: ir.Target{Variant: ir.ExitTarget{}},
		})
	case intent.memberKey != "":
		frame := intent.targetFrame
		if frame == nil {
			frame = s.top()
		}
		s.addTransitionTo(
			frame,
			ir.Transition{
				On:     on,
				Kind:   kind,
				Target: ir.Target{Variant: ir.StepTarget{Key: intent.memberKey}},
			},
		)
	case intent.activateKey != "":
		s.registerActivation(intent.activateKey, on, kind)
	case intent.variable != nil:
		e := s.varNodes[intent.variable]
		if e.key == "" {
			e.key = s.reserved[intent.variable]
		}
		a := ir.Activation{On: on, Kind: kind, Path: intent.path}
		start := pathStart{variable: intent.variable, key: e.key, a: a}
		if e.frame != nil {
			e.frame.starts = append(e.frame.starts, start)
			return
		}
		if s.outer != nil {
			// A go to a top-level variable ends the top-level copy that holds the line.
			*s.outer = append(*s.outer, ir.Transition{
				On:     on,
				Kind:   kind,
				Target: ir.Target{Variant: ir.ExitTarget{}},
			})
		}
		if len(a.Path) > 0 {
			s.starts = append(s.starts, start)
			return
		}
		s.activations[e.key] = append(s.activations[e.key], a)
	}
}

// startVariable builds the intent of a line that goes to the copy of a body of
// variable.
func (s *shellBuilder) startVariable(variable *symbol.Symbol) transitionIntent {
	// A sequence changes its step to the copy. A top-level copy starts at its own line.
	if e := s.varNodes[variable]; e.frame != nil {
		return transitionIntent{memberKey: e.key, targetFrame: e.frame}
	}
	return transitionIntent{variable: variable}
}

// goTo returns the result of a line that goes where intent says. site names the target.
func goTo[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	site antlr.ParserRuleContext,
	intent transitionIntent,
	kg *keyGenerator,
	shell *shellBuilder,
) (flowNodeResult, bool) {
	v := intent.variable
	switch {
	case v == nil:
	case shell.lowering.Contains(v):
		// The go to ends the copy, and nothing in the same cycle starts it again.
		ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
			site, "a line inside the copy of '%s' cannot go to '%s'", v.Name, v.Name,
		))
		return flowNodeResult{}, false
	case shell.varNodes[v].key == "":
		// A line can go to a variable before the copy of the variable is lowered.
		shell.reserve(v, kg)
	}
	return flowNodeResult{transition: &intent}, true
}

// reserve returns the key of the copy of the top-level variable, new at the first call.
func (s *shellBuilder) reserve(variable *symbol.Symbol, kg *keyGenerator) string {
	key, ok := s.reserved[variable]
	if !ok {
		key = variableCopyKey(variable, kg)
		s.reserved[variable] = key
	}
	return key
}

// startMember builds the intent of a line that starts the member at path of variable.
func startMember(variable *symbol.Symbol, path string) transitionIntent {
	return transitionIntent{variable: variable, path: strings.Split(path, ".")}
}

// startBound builds the intent of a line that names what ref holds after an arrow.
func (s *shellBuilder) startBound(ref *bodyRef) transitionIntent {
	switch {
	case ref.variable == nil:
		// With no call, the step is empty and the line goes nowhere.
		return transitionIntent{memberKey: ref.step, targetFrame: ref.frame}
	case ref.path == "":
		return s.startVariable(ref.variable)
	}
	return startMember(ref.variable, ref.path)
}

// nodeResult describes an IR node produced by a flow-node analysis. args are
// the computed-input nodes the call samples; they fire with the call's trigger.
type nodeResult struct {
	node   ir.Node
	input  ir.Handle
	output ir.Handle
	args   []ir.Node
}

func newNodeResult(node ir.Node, inputParam, outputParam string) nodeResult {
	return nodeResult{
		node:   node,
		input:  ir.Handle{Node: node.Key, Param: inputParam},
		output: ir.Handle{Node: node.Key, Param: outputParam},
	}
}

// memberKeys returns the activation of start with the key of each member on its path.
func (s *shellBuilder) memberKeys(start pathStart) ir.Activation {
	var (
		a    = start.a
		key  = start.key
		body = start.variable
	)
	a.Path = slices.Clone(a.Path)
	for i, name := range a.Path {
		if body = body.BodyMember(name); body == nil {
			break
		}
		// A named stage or sequence has its name as its key. A variable has a new key.
		if e, ok := s.members[key][body.CopyOrigin()]; ok && e.key != "" {
			a.Path[i], key = e.key, e.key
		}
	}
	return a
}

// transitionIntent is emitted by `=> next`, `=> step_name`, and a flow that starts a
// stage or sequence. The flow-chain processor consumes the intent and, rather than
// emitting a dataflow edge, records a Transition on the enclosing sequence or
// registers an activation on the scope that the flow starts.
type transitionIntent struct {
	// isNext is true when the intent came from the `next` token. It ends the stage
	// that holds it, or completes the step that holds it.
	isNext bool
	// memberKey, when non-empty and isNext is false, names a sibling member
	// to transition to. The transition lives on targetFrame (or shell.top()
	// when targetFrame is nil — the same-level fallback).
	memberKey string
	// targetFrame is the frame that owns memberKey. When it is further up the
	// stack than shell.top(), the transition fires on an enclosing sequence, and
	// deactivating the step stops every scope inside it.
	targetFrame *seqFrame
	// activateKey, when non-empty, names the scope the firing handle activates.
	activateKey string
	// variable, when non-nil, names the copy of a body that the firing handle starts.
	variable *symbol.Symbol
	// path holds the key of each member from that copy down to the one that starts.
	path []string
}

// flowNodeResult is what analyzeFlowNode returns: either an actual IR node
// (the usual case) or a transition intent (for `=> next` / `=> scope_name`
// targets). Exactly one of node.node.Key or transition is non-zero.
type flowNodeResult struct {
	node       nodeResult
	transition *transitionIntent
	// bodyScope is the stage or sequence that the flow starts, to be placed as a
	// member of the scope enclosing this flow.
	bodyScope *ir.Scope
}

func firstOutputParam(outputs types.Params) string {
	if len(outputs) > 0 {
		return outputs[0].Name
	}
	return ir.DefaultOutputParam
}

// identifierAST is the common shape of sequence and stage declarations: both carry an
// optional IDENTIFIER token that is absent for anonymous blocks.
type identifierAST interface {
	antlr.ParserRuleContext
	IDENTIFIER() antlr.TerminalNode
}

// resolveDeclScope returns the symbol scope for a named or anonymous
// declaration. Named declarations resolve by identifier; anonymous ones are
// looked up via their parser rule (registered during the collect pass under a
// synthesized AutoName key).
func resolveDeclScope[T identifierAST](ctx acontext.Context[T]) (*symbol.Symbol, bool) {
	var (
		scope *symbol.Symbol
		err   error
	)
	if id := ctx.AST.IDENTIFIER(); id != nil {
		scope, err = ctx.Scope.Resolve(ctx, id.GetText())
	} else {
		scope, err = ctx.Scope.GetChildByParserRule(ctx.AST)
	}
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return nil, false
	}
	return scope, true
}

func analyzeFlowNode(
	ctx acontext.Context[parser.IFlowNodeContext],
	kg *keyGenerator,
	shell *shellBuilder,
	isFirst, isSink bool,
) (flowNodeResult, bool) {
	if id := ctx.AST.Identifier(); id != nil {
		if body := flow.UsedBody(ctx, id); body != nil {
			return startBody(ctx.Child(id), shell, func() (ir.Scope, bool) {
				return lowerUse(ctx.Child(id), body, kg, shell)
			})
		}
		return analyzeIdentifierByRole(
			ctx.Child(id),
			kg,
			shell,
			isFirst,
			isSink,
		)
	}
	if fn := ctx.AST.Function(); fn != nil {
		if body := flow.UsedBody(ctx, fn); body != nil {
			start := parser.MemberPathName(ctx.AST.MemberPath())
			return startBody(ctx.Child(fn), shell, func() (ir.Scope, bool) {
				scope, ok := lowerUse(ctx.Child(fn), body, kg, shell)
				return startAt(scope, start), ok
			})
		}
		r, ok := analyzeFunctionNode(ctx.Child(fn), kg, shell, !isFirst)
		return flowNodeResult{node: r}, ok
	}
	if expr := ctx.AST.Expression(); expr != nil {
		r, ok := analyzeExpression(ctx.Child(expr), kg, shell, !isFirst)
		return flowNodeResult{node: r}, ok
	}
	if ctx.AST.NEXT() != nil {
		return analyzeNextToken(ctx, shell)
	}
	if decl := parser.DeclarationOf(ctx.AST); decl != nil {
		synth := shell.synthByAST[decl]
		if synth == nil {
			ctx.Diagnostics.Add(diagnostics.Errorf(decl,
				"internal: synth scope not registered for anonymous body"))
			return flowNodeResult{}, false
		}
		return startBody(ctx.Child(decl), shell, func() (ir.Scope, bool) {
			return lowerUse(ctx.Child(decl), synth, kg, shell)
		})
	}
	return flowNodeResult{}, true
}

// startBody lowers the body that a flow node starts in place, gated on the flow.
func startBody[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	shell *shellBuilder,
	lower func() (ir.Scope, bool),
) (flowNodeResult, bool) {
	scope, ok := lower()
	if !ok {
		return flowNodeResult{}, false
	}
	scope.Liveness = ir.LivenessGated
	shell.lines[scope.Key] = ctx.AST.GetStart().GetLine()
	intent := transitionIntent{activateKey: scope.Key}
	return flowNodeResult{transition: &intent, bodyScope: &scope}, true
}

// startAt returns scope with its start at the member path start, if one is given.
func startAt(scope ir.Scope, start string) ir.Scope {
	if start != "" {
		scope.Start = strings.Split(start, ".")
	}
	return scope
}

// lowerUse lowers body at the place of ctx. An anonymous body lowers in place. A named
// body lowers to a copy, with the arguments of a call at ctx bound.
func lowerUse[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	body *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Scope, bool) {
	step := parser.InSequence(ctx.AST)
	if !body.IsTemplate() {
		scope, nodes, edges, ok := lowerBody(ctx, body, step, kg, shell)
		scope.Key = shell.scopeKey(body)
		shell.bodyNodes = append(shell.bodyNodes, nodes...)
		shell.edges = append(shell.edges, edges...)
		return scope, ok
	}
	if !hasSteps(ctx, body) {
		return ir.Scope{}, false
	}
	args, ok := bindUse(ctx, body, kg, shell)
	if !ok {
		return ir.Scope{}, false
	}
	key := copyKey(kg, body)
	return instantiate(ctx, body, args, key, step, kg, shell)
}

// bindDeclared returns what the declaration of variable binds to each parameter.
func bindDeclared[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	variable *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (map[*symbol.Symbol]argument, bool) {
	local, ok := variable.AST.(parser.ILocalVariableContext)
	if !ok || local.Expression() == nil {
		return nil, true
	}
	// The arguments resolve where the declaration is, not where the use is.
	return bindCopy(
		ctx.WithScope(variable),
		variable.Target,
		local.Expression(),
		kg,
		shell,
	)
}

// bindCopy returns what expr, the name or a call of body, binds to each parameter.
func bindCopy[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	body *symbol.Symbol,
	expr parser.IExpressionContext,
	kg *keyGenerator,
	shell *shellBuilder,
) (map[*symbol.Symbol]argument, bool) {
	name, call := parser.ExpressionCall(expr)
	var passed []symbol.Argument
	if call != nil {
		passed = symbol.CallArguments(call)
	}
	return bindArgs(ctx, body, name.String(), passed, kg, shell)
}

// hasSteps reports a sequence that the line at ctx starts and that has no steps.
func hasSteps[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	body *symbol.Symbol,
) bool {
	seq, ok := body.AST.(parser.ISequenceDeclarationContext)
	if !ok || len(parser.BodyItems(seq.Body())) > 0 {
		return true
	}
	ctx.Diagnostics.Add(codes.EmptySequence.Atf(
		ctx.AST, "sequence '%s' has no steps", body.Name,
	))
	return false
}

// bindUse returns what the call at ctx binds to each parameter of body, or nothing.
func bindUse[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	body *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (map[*symbol.Symbol]argument, bool) {
	call, ok := any(ctx.AST).(parser.IFunctionContext)
	if !ok {
		return nil, true
	}
	return bindArgs(
		ctx,
		body,
		parser.FunctionName(call),
		symbol.FunctionArguments(call),
		kg,
		shell,
	)
}

// bindArgs returns what a call of body, written as name, binds to each parameter.
func bindArgs[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	body *symbol.Symbol,
	name string,
	passed []symbol.Argument,
	kg *keyGenerator,
	shell *shellBuilder,
) (map[*symbol.Symbol]argument, bool) {
	exprs := make(map[string]parser.IExpressionContext)
	for _, a := range passed {
		name := a.Name
		if name == "" {
			name = body.Type.Inputs[a.Index].Name
		}
		exprs[name] = a.Expr
	}
	args := make(map[*symbol.Symbol]argument, len(body.Type.Inputs))
	for _, param := range body.Type.Inputs {
		expr, bound := exprs[param.Name]
		if param.Type.Kind == types.KindStruct {
			if !bound || !bindStruct(ctx, expr, body, name, param, args, kg, shell) {
				return nil, false
			}
			continue
		}
		arg := argument{value: param.Value}
		if bound {
			var ok bool
			if arg, ok = bindArg(ctx, expr, body, name, param, kg, shell); !ok {
				return nil, false
			}
		}
		args[body.FindChild(param.Name)] = arg
	}
	return args, true
}

// bindStruct binds each field of the struct parameter param of body to what expr gives.
func bindStruct[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	body *symbol.Symbol,
	name string,
	param types.Param,
	args map[*symbol.Symbol]argument,
	kg *keyGenerator,
	shell *shellBuilder,
) bool {
	var (
		holder = structs.Holder(ctx, expr)
		values = make(map[string]parser.IExpressionContext)
	)
	if value := parser.StructValueOf(expr); value != nil {
		for _, v := range value.AllStructFieldValue() {
			values[v.IDENTIFIER().GetText()] = v.Expression()
		}
	}
	for _, f := range param.Type.Inputs {
		var (
			field = types.Param{
				Name: symbol.FieldName(param.Name, f.Name),
				Type: f.Type,
			}
			sym = body.FindChild(field.Name)
			arg argument
			ok  bool
		)
		if value, given := values[f.Name]; given {
			arg, ok = bindArg(ctx, value, body, name, field, kg, shell)
		} else if holder != nil && holder.Field(f.Name) != nil {
			arg, ok = bindNamed(ctx, expr, holder.Field(f.Name), sym, field, kg, shell)
		}
		if !ok {
			return false
		}
		args[sym] = arg
	}
	return true
}

// bindArg returns what a call of body, written as name, binds to param for expr.
func bindArg[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	body *symbol.Symbol,
	name string,
	param types.Param,
	kg *keyGenerator,
	shell *shellBuilder,
) (argument, bool) {
	if sym := body.FindChild(param.Name); sym.IsBodyInput() {
		ref, ok := bindBody(ctx, expr, sym, kg, shell)
		ok = ok && passedOnFits(ctx, expr, ref, body, name, param)
		return argument{body: ref}, ok
	}
	if param.Type.Kind != types.KindChan && readsChannel(ctx, expr) {
		ctx.Diagnostics.Add(codes.FuncArgValue.Atf(expr,
			"argument for parameter '%s' of %s '%s' cannot read a channel",
			param.Name, flow.BodyNoun(body), name,
		).WithNote("pass the channel to a chan parameter"))
		return argument{}, false
	}
	sym := body.FindChild(param.Name)
	if named := namedSymbol(ctx, expr); named != nil {
		return bindNamed(ctx, expr, named, sym, param, kg, shell)
	}
	if value, ok := ctx.FloatConstant(expr); ok {
		return argument{value: types.EncodeFloat(value)}, true
	}
	if !parser.IsNegatedLiteral(expr) && !literal.IsConstant(expr) {
		if types.Zero(sym.Type) == nil {
			ctx.Diagnostics.Add(codes.NotConstant.Atf(expr,
				"parameter '%s' of type %s takes only a constant", sym.Name, sym.Type))
			return argument{}, false
		}
		// The expression reads its variables one time and nothing wakes it.
		res, ok := analyzeExpression(ctx.Child(expr), kg, shell, true)
		if !ok {
			return argument{}, false
		}
		return hold(res, sym, kg, shell), true
	}
	parsed, err := literal.ParseConst(expr, param.Type)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, expr))
		return argument{}, false
	}
	return argument{value: parsed.Value}, true
}

// bindNamed returns what the call binds to param, with the symbol sym, for named.
func bindNamed[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	named, sym *symbol.Symbol,
	param types.Param,
	kg *keyGenerator,
	shell *shellBuilder,
) (argument, bool) {
	if param.Type.Kind == types.KindChan {
		return argument{
			channel: shell.channelKey(named),
			name:    shell.channelName(named),
		}, true
	}
	return bindVariable(ctx, expr, named, sym, kg, shell)
}

// passedOnFits reports a member of a parameter of the caller that param cannot take.
func passedOnFits[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	ref *bodyRef,
	body *symbol.Symbol,
	name string,
	param types.Param,
) bool {
	n := parser.ExpressionName(expr)
	// The analyzer checks each other argument, and a declaration has no call.
	if n.Tail == "" || ref.variable == nil || ctx.Scope.BodyInput(n) == nil {
		return true
	}
	if ref.variable.Target.BodyMember(ref.path).Type.Kind == param.Type.Kind {
		return true
	}
	ctx.Diagnostics.Add(codes.FuncArgValue.Atf(ref.site,
		"argument '%s' for parameter '%s' of %s '%s' must be a %s",
		ref.name, param.Name, flow.BodyNoun(body), name, param.Type,
	))
	return false
}

// boundBody returns what the call of this copy of the body passed to param, at tail.
func boundBody[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	param *symbol.Symbol,
	tail string,
	shell *shellBuilder,
) (*bodyRef, bool) {
	ref := shell.args[param].body
	if ref == nil {
		ctx.Diagnostics.Add(diagnostics.Errorf(ctx.AST,
			"internal: parameter '%s' has no stage or sequence", param.Name))
		return nil, false
	}
	return ref.member(ctx.Diagnostics, tail)
}

// here returns bind with its arguments resolved in the copy being lowered now.
func (s *shellBuilder) here(
	bind func() (map[*symbol.Symbol]argument, bool),
) func() (map[*symbol.Symbol]argument, bool) {
	outer := s.args
	return func() (map[*symbol.Symbol]argument, bool) {
		inner := s.args
		s.args = outer
		defer func() { s.args = inner }()
		return bind()
	}
}

// passedBody returns what the argument expr names for the parameter param.
func passedBody[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	param *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (*bodyRef, bool) {
	if body, name, call := flow.CopiedBody(ctx, expr); body != nil && call != nil {
		return &bodyRef{
			site:     expr,
			name:     name.String() + "()",
			variable: shell.callCopy(expr, param, body),
			owned:    true,
			bind: shell.here(func() (map[*symbol.Symbol]argument, bool) {
				return bindCopy(ctx, body, expr, kg, shell)
			}),
		}, true
	}
	n := parser.ExpressionName(expr)
	if passed := ctx.Scope.BodyInput(n); passed != nil {
		// A parameter of the caller passes on what it names, and its owner keeps it.
		ref, ok := boundBody(ctx, passed, n.Tail, shell)
		if ok && ref.owned {
			lent := *ref
			lent.owned = false
			ref = &lent
		}
		return ref, ok
	}
	variable, tail, err := ctx.Scope.CopyVariable(ctx, n)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, expr))
		return nil, false
	}
	if variable == nil {
		return &bodyRef{
			site:  expr,
			name:  n.Head,
			frame: shell.resolveTargetFrame(n.Head),
			step:  n.Head,
		}, true
	}
	return &bodyRef{
		site:     expr,
		name:     n.String(),
		variable: variable,
		path:     tail,
		bind: shell.here(func() (map[*symbol.Symbol]argument, bool) {
			return bindDeclared(ctx, variable, kg, shell)
		}),
	}, true
}

// bindBody returns the stage or sequence that expr passes to param of a call.
func bindBody[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	param *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (*bodyRef, bool) {
	ref, ok := passedBody(ctx, expr, param, kg, shell)
	// A transition on the frame needs the callee to stay inside the step that holds it.
	if !ok || ref.step == "" || slices.Contains(shell.stack, ref.frame) {
		return ref, ok
	}
	ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
		expr, "a step can be passed only to a call in its sequence",
	))
	return nil, false
}

// readsChannel reports whether expr reads a channel, by name or through a function.
func readsChannel[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
) bool {
	synth, err := ctx.Scope.Root().GetChildByParserRule(expr)
	if err == nil && len(synth.Channels.Read) > 0 {
		return true
	}
	for _, primary := range parser.CollectNamedPrimaries(expr, ctx.FmtStrings) {
		sym, err := ctx.Scope.ResolveName(ctx, parser.PrimaryName(primary))
		if err == nil && sym.Type.Kind == types.KindChan {
			return true
		}
	}
	return false
}

// namedSymbol returns the variable or channel that expr names, or nil.
func namedSymbol[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
) *symbol.Symbol {
	n := parser.ExpressionName(expr)
	if n.Head == "" {
		return nil
	}
	sym, err := ctx.Scope.ResolveName(ctx, n)
	if err != nil || sym.Kind == symbol.KindConstant {
		return nil
	}
	return sym
}

// bindVariable returns what the call binds to the value parameter param for sym.
func bindVariable[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	sym, param *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (argument, bool) {
	var (
		from     = sym.Type.UnwrapChan()
		converts = types.WriteConverts(from.Unit, param.Type.Unit)
		write    = expression.Write{
			AST: expr, Value: expr, Source: sym.Type, Target: param.Type,
		}
	)
	outer, constant := shell.args[sym]
	if register := shell.varNodes[sym].register; !constant && register != nil {
		if !converts {
			read := buildVarReadNode(sym, register, kg)
			return hold(read, param, kg, shell), true
		}
		expression.CheckUnits(ctx, write)
		scale := buildScaleNode(from, param.Type, kg)
		// Cloned so the stamp stays off the params that the scale function shares.
		scale.node.Inputs = slices.Clone(scale.node.Inputs)
		scale.node.Inputs[0].Type = types.VarRef(from, register.Key)
		return hold(scale, param, kg, shell), true
	}
	value := sym.DefaultValue
	if constant {
		value = outer.value
	}
	if _, text := value.(string); !converts || value == nil || text {
		return argument{value: value}, true
	}
	parsed, err := literal.Convert(
		value, from.Unit, param.Type,
	)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, expr))
		return argument{}, false
	}
	if parsed.Truncated {
		expression.CheckUnits(ctx, write)
	}
	return argument{value: parsed.Value}, true
}

// hold returns the argument that holds the value res emits for the parameter param.
func hold(
	res nodeResult,
	param *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) argument {
	// The copy owns res, so res runs one time when the copy starts.
	arg := argument{
		variable: buildVariableNode(param, kg, "f0", types.Zero(param.Type)),
		init:     &res.node,
	}
	shell.rootNodes = append(shell.rootNodes, arg.variable)
	shell.edges = append(shell.edges, ir.Edge{
		Source: res.output,
		Target: varFeederRef(arg.variable).input,
		Kind:   ir.EdgeKindContinuous,
	})
	return arg
}

// copyKey returns a key for a copy of body. A declared name has no "$", so the key
// cannot match one.
func copyKey(kg *keyGenerator, body *symbol.Symbol) string {
	return kg.generate("$"+body.QualifiedName(), "")
}

// bodyLabel returns the name that a status shows for a copy of body.
func bodyLabel(body *symbol.Symbol) string {
	declared := parser.BodyVariable(body.AST)
	if declared == nil {
		return body.QualifiedName()
	}
	// A body that a variable declares has no name of its own.
	return body.Parent.FindChild(declared.IDENTIFIER().GetText()).QualifiedName()
}

// instantiate lowers a copy of the named stage or sequence body, keyed key, with args
// bound. step reports whether the copy is a step of a sequence.
func instantiate[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	body *symbol.Symbol,
	args map[*symbol.Symbol]argument,
	key string,
	step bool,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Scope, bool) {
	defer shell.enter(key, args)()
	shell.copied.Add(body)
	collectVarNodes(body, kg, shell)
	start := len(shell.bodyNodes)
	scope, nodes, edges, ok := lowerBody(ctx, body, step, kg, shell)
	if !ok {
		return ir.Scope{}, false
	}
	scope.Key, scope.Label = key, bodyLabel(body)
	finishDispatchers(ctx.WithScope(body), bodyDispatchers(body, shell), kg, shell)
	for _, param := range symbol.FlatParams(body.Type.Inputs) {
		if init := args[body.FindChild(param.Name)].init; init != nil {
			shell.bodyNodes = append(shell.bodyNodes, *init)
		}
	}
	shell.bodyNodes = append(shell.bodyNodes, nodes...)
	shell.edges = append(shell.edges, edges...)
	if body.Parent.Kind == symbol.KindModule {
		// The module reports its own loops, so only a node on an argument has a line.
		for _, n := range shell.bodyNodes[start:] {
			if shell.argNodes.Contains(n.Key) {
				shell.sources[n.Key] = ctx.AST
			} else {
				delete(shell.sources, n.Key)
			}
		}
		return scope, true
	}
	if antlr.ParserRuleContext(ctx.AST) == body.AST {
		return scope, true
	}
	note := fmt.Sprintf(
		"in the copy of '%s' from line %d",
		body.QualifiedName(),
		ctx.AST.GetStart().GetLine(),
	)
	for _, n := range shell.bodyNodes[start:] {
		// A node of a copy in this copy keeps the nearest line.
		if _, ok := shell.uses[n.Key]; !ok {
			shell.uses[n.Key] = note
		}
	}
	return scope, true
}

// checkDeclaration reports the errors of a named stage or sequence that only a use
// lowers, and records the channels of its body on its symbol.
func checkDeclaration[T identifierAST](
	ctx acontext.Context[T],
	shell *shellBuilder,
) bool {
	body, ok := resolveDeclScope(ctx)
	if !ok {
		return false
	}
	args := make(map[*symbol.Symbol]argument, len(body.Type.Inputs))
	for _, param := range symbol.FlatParams(body.Type.Inputs) {
		sym := body.FindChild(param.Name)
		args[sym] = argument{
			value:   types.Zero(param.Type),
			channel: uint32(sym.ID),
			name:    sym.Name,
			body:    &bodyRef{},
		}
	}
	// A builder and a key generator of its own keep the output out of the program.
	scratch := newShellBuilder(shell.synthByAST)
	scratch.varNodes = detachDispatchers(shell.varNodes)
	// A declared name has no "$", so no key of the program can match one.
	kg := newKeyGenerator(new(ir.Functions), "$"+body.QualifiedName())
	scope, ok := instantiate(ctx, body, args, body.QualifiedName(), false, kg, scratch)
	shell.drafts = append(shell.drafts, draft{body: body, scope: scope, shell: scratch})
	// A body that no line uses lowers to nothing, so its symbol holds its channels.
	body.Channels = types.NewChannels()
	for _, n := range scratch.bodyNodes {
		maps.Copy(body.Channels.Read, n.Channels.Read)
		maps.Copy(body.Channels.Write, n.Channels.Write)
	}
	for _, n := range scratch.rootNodes {
		maps.Copy(body.Channels.Read, n.Channels.Read)
		maps.Copy(body.Channels.Write, n.Channels.Write)
	}
	return ok
}

// loopIR returns i with the draft of each stage or sequence that has no copy in i, and
// with the program of each unit of deps.
func (s *shellBuilder) loopIR(i *ir.IR, deps []*unit) *ir.IR {
	var (
		check = ir.IR{
			Symbols: i.Symbols,
			Nodes:   slices.Clone(i.Nodes),
			Edges:   slices.Clone(i.Edges),
			Root:    i.Root,
		}
		members ir.Members
		drafts  []draft
		starts  []int
		taken   = set.Set[uint32]{}
		free    = uint32(math.MaxUint32)
	)
	for _, d := range s.drafts {
		if s.copied.Contains(d.body) {
			continue
		}
		drafts, starts = append(drafts, d), append(starts, len(check.Nodes))
		check.Nodes = append(check.Nodes, d.shell.bodyNodes...)
		check.Edges = append(check.Edges, d.shell.edges...)
		members = append(members, appendRootNodes(
			&check,
			ir.Members{{Scope: &d.scope}},
			d.shell.rootNodes,
		)...)
		maps.Copy(s.sources, d.shell.sources)
		maps.Copy(s.uses, d.shell.uses)
	}
	starts = append(starts, len(check.Nodes))
	for _, u := range deps {
		check.Nodes = append(check.Nodes, u.ir.Nodes...)
		check.Edges = append(check.Edges, u.ir.Edges...)
		members = append(members, slices.Concat(u.ir.Root.Strata...)...)
	}
	for _, n := range check.Nodes {
		taken.Add(slices.Collect(maps.Keys(n.Channels.Read))...)
		taken.Add(slices.Collect(maps.Keys(n.Channels.Write))...)
	}
	for n, d := range drafts {
		moveSlots(check.Nodes[starts[n]:starts[n+1]], d.body, taken, &free)
	}
	check.Root.Strata = append(slices.Clone(i.Root.Strata), members)
	return &check
}

// moveSlots gives each channel parameter of body in nodes a key that taken lacks.
func moveSlots(
	nodes []ir.Node,
	body *symbol.Symbol,
	taken set.Set[uint32],
	free *uint32,
) {
	keys := map[uint32]uint32{}
	for _, param := range symbol.FlatParams(body.Type.Inputs) {
		if param.Type.Kind != types.KindChan {
			continue
		}
		for taken.Contains(*free) {
			*free--
		}
		keys[uint32(body.FindChild(param.Name).ID)] = *free
		*free--
	}
	for n := range nodes {
		channels := nodes[n].Channels.Copy()
		for slot, key := range keys {
			if name, ok := channels.Read[slot]; ok {
				delete(channels.Read, slot)
				channels.Read[key] = name
			}
			if name, ok := channels.Write[slot]; ok {
				delete(channels.Write, slot)
				channels.Write[key] = name
			}
		}
		nodes[n].Channels = channels
	}
}

// detachDispatchers returns varNodes with its own copy of each dispatcher.
func detachDispatchers(
	varNodes map[*symbol.Symbol]varEntry,
) map[*symbol.Symbol]varEntry {
	detached := make(map[*symbol.Symbol]varEntry, len(varNodes))
	for sym, e := range varNodes {
		if e.disp != nil {
			node := *e.disp.node
			node.Inputs = slices.Clone(node.Inputs)
			node.Channels = node.Channels.Copy()
			e.disp = &dispatcher{node: &node, branches: slices.Clone(e.disp.branches)}
		}
		detached[sym] = e
	}
	return detached
}

// bodyDispatchers returns the dispatcher of each variable declared under scope.
func bodyDispatchers(scope *symbol.Symbol, shell *shellBuilder) []*dispatcher {
	var disps []*dispatcher
	for _, c := range scope.Children() {
		if c.Kind == symbol.KindModuleAlias {
			continue
		}
		if e := shell.varNodes[c]; e.disp != nil {
			disps = append(disps, e.disp)
		}
		disps = append(disps, bodyDispatchers(c, shell)...)
	}
	return disps
}

// lowerBody lowers the sequence or stage that body declares, as a step if step.
func lowerBody[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	body *symbol.Symbol,
	step bool,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Scope, []ir.Node, []ir.Edge, bool) {
	switch decl := body.AST.(type) {
	case parser.IStageDeclarationContext:
		if len(ownedCalls(body, shell)) > 0 {
			return lowerHolder(ctx.Child(decl), body, step, kg, shell)
		}
		return lowerStage(ctx.Child(decl), body, step, kg, shell)
	case parser.ISequenceDeclarationContext:
		return lowerSequence(ctx.Child(decl), body, step, kg, shell)
	}
	ctx.Diagnostics.Add(diagnostics.Errorf(ctx.AST,
		"internal: '%s' declares no sequence or stage", body.Name))
	return ir.Scope{}, nil, nil, false
}

func analyzeIdentifierByRole(
	ctx acontext.Context[parser.IIdentifierContext],
	kg *keyGenerator,
	shell *shellBuilder,
	isFirst, isSink bool,
) (flowNodeResult, bool) {
	sym, err := ctx.ResolveName(parser.IdentifierName(ctx.AST))
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return flowNodeResult{}, false
	}

	if intent, ok := memberStart(ctx); ok {
		return goTo(ctx, ctx.AST, intent, kg, shell)
	}
	switch sym.Kind {
	case symbol.KindConstant:
		return analyzeConstant(ctx, sym, kg)
	case symbol.KindSequence, symbol.KindStage:
		intent, ok := analyzeNamedRef(ctx, sym, shell)
		if !ok {
			return flowNodeResult{}, false
		}
		return flowNodeResult{transition: &intent}, true
	case symbol.KindVariable, symbol.KindStatefulVariable, symbol.KindChannel,
		symbol.KindFunction, symbol.KindBlock, symbol.KindInput, symbol.KindOutput,
		symbol.KindLoop, symbol.KindLoopVariable, symbol.KindModule,
		symbol.KindModuleAlias, symbol.KindAmbient, symbol.KindStruct:
		if sym.NamesBodyCopy() {
			return goTo(ctx, ctx.AST, shell.startVariable(sym.CopyOrigin()), kg, shell)
		}
		if sym.IsBodyInput() {
			ref, ok := boundBody(ctx, sym, parser.IdentifierName(ctx.AST).Tail, shell)
			if !ok {
				return flowNodeResult{}, false
			}
			return goTo(ctx, ref.site, shell.startBound(ref), kg, shell)
		}
		return analyzeValue(ctx, sym, kg, shell, isFirst, isSink)
	default:
		panic("unknown symbol kind " + sym.Kind.String())
	}
}

// analyzeConstant lowers a read of the constant sym.
func analyzeConstant(
	ctx acontext.Context[parser.IIdentifierContext],
	sym *symbol.Symbol,
	kg *keyGenerator,
) (flowNodeResult, bool) {
	value, ok := sym.DefaultValue.(float64)
	if !ok {
		ctx.Diagnostics.Add(diagnostics.Error(errors.Newf(
			"constant %s holds a %T, not a float64",
			sym.Name,
			sym.DefaultValue,
		), ctx.AST))
		return flowNodeResult{}, false
	}
	t := ctx.TypeMap[ctx.AST]
	n := newConstNode(kg.generate("const", sym.Name), t, t, types.EncodeFloat(value))
	return flowNodeResult{
		node: newNodeResult(n, ir.DefaultInputParam, ir.DefaultOutputParam),
	}, true
}

// analyzeValue lowers a write to the variable or channel sym when isSink, and a read of
// it otherwise. isFirst is true when no node of the flow comes before it.
func analyzeValue(
	ctx acontext.Context[parser.IIdentifierContext],
	sym *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
	isFirst, isSink bool,
) (flowNodeResult, bool) {
	name := parser.IdentifierName(ctx.AST).String()
	if isSink && sym.Root().UserDefined && sym.Root() != ctx.Scope.Root() {
		ctx.Diagnostics.Add(codes.ReadOnlyWrite.Atf(ctx.AST,
			"cannot write to '%s': it belongs to an imported module", name))
		return flowNodeResult{}, false
	}
	if rn := shell.varNodes[sym].readNode(sym); rn != nil {
		return analyzeVarNode(ctx, sym, rn, kg, isFirst, isSink)
	}
	if !isSink && isConstVar(sym) {
		return flowNodeResult{node: buildVarConstNode(sym, kg)}, true
	}
	if arg, bound := shell.args[sym]; bound && sym.Type.Kind != types.KindChan {
		n := newConstNode(
			kg.generate("const", sym.Name),
			sym.Type,
			sym.Type,
			arg.value,
		)
		return flowNodeResult{
			node: newNodeResult(n, ir.DefaultInputParam, ir.DefaultOutputParam),
		}, true
	}
	if isSink {
		r, ok := buildChannelWriteNode(name, sym, kg, shell)
		if e := shell.varNodes[sym]; ok && e.register != nil {
			bindWriteToAlias(shell, e.register, &r.node, sym)
		}
		return flowNodeResult{node: r}, ok
	}
	r, ok := buildChannelReadNode(name, sym, kg, shell)
	if e := shell.varNodes[sym]; ok && e.register != nil {
		bindReadToAlias(shell, e.register, &r.node, sym)
	}
	return flowNodeResult{node: r}, ok
}

// analyzeVarNode lowers a write to the variable sym when isSink, and a read of it
// otherwise. rn is the node that holds its value.
func analyzeVarNode(
	ctx acontext.Context[parser.IIdentifierContext],
	sym *symbol.Symbol,
	rn *ir.Node,
	kg *keyGenerator,
	isFirst, isSink bool,
) (flowNodeResult, bool) {
	if isSink && isExprReadVar(sym) {
		ctx.Diagnostics.Add(codes.ReadOnlyWrite.Atf(
			ctx.AST,
			"cannot write to channel-read variable '%s'",
			parser.IdentifierName(ctx.AST),
		))
		return flowNodeResult{}, false
	}
	if isSink {
		return flowNodeResult{node: varFeederRef(rn)}, true
	}
	if isFirst {
		return flowNodeResult{node: varReadRef(rn)}, true
	}
	return flowNodeResult{node: buildVarReadNode(sym, rn, kg)}, true
}

// bindReadToAlias feeds a read node's channel param from the alias's register
// node and declares every rebind candidate for dependency streaming.
func bindReadToAlias(shell *shellBuilder, vn, r *ir.Node, sym *symbol.Symbol) {
	shell.edges = append(shell.edges, ir.Edge{
		Source: ir.Handle{Node: vn.Key, Param: ir.DefaultOutputParam},
		Target: ir.Handle{Node: r.Key, Param: "channel"},
		Kind:   ir.EdgeKindContinuous,
	})
	maps.Copy(r.Channels.Read, sym.Channels.Read)
}

// bindWriteToAlias feeds a write node's channel param from the alias's register
// node and declares every rebind candidate for dependency streaming.
func bindWriteToAlias(shell *shellBuilder, vn, w *ir.Node, sym *symbol.Symbol) {
	shell.edges = append(shell.edges, ir.Edge{
		Source: ir.Handle{Node: vn.Key, Param: ir.DefaultOutputParam},
		Target: ir.Handle{Node: w.Key, Param: "channel"},
		Kind:   ir.EdgeKindContinuous,
	})
	maps.Copy(w.Channels.Write, sym.Channels.Write)
}

// isConstVar reports whether sym is a value variable holding a compile-time
// value, so a read of it collapses to a constant.
func isConstVar(sym *symbol.Symbol) bool {
	return sym.IsValueVariable() && !sym.IsReactive() && sym.SourceID == nil &&
		sym.DefaultValue != nil
}

// isExprReadVar reports whether sym holds a channel-read expression's value.
func isExprReadVar(sym *symbol.Symbol) bool {
	return sym.IsReactive() && sym.SourceID == nil
}

// collectVarNodes registers each variable's runtime nodes under s: a const
// holds its value in its register, an alias its key, an exprRead an index.
func collectVarNodes(s *symbol.Symbol, kg *keyGenerator, shell *shellBuilder) {
	for _, c := range s.Children() {
		// An alias lists its module's members. Their nodes come with the module.
		if c.Kind == symbol.KindModuleAlias {
			continue
		}
		// A named stage or sequence gets its variable nodes in each copy.
		if c.IsTemplate() {
			continue
		}
		if c.Reassigned && isConstVar(c) {
			shell.registerVar(c, varEntry{
				register: buildVariableNode(c, kg, "f0", c.DefaultValue),
			})
		}
		if zero := types.Zero(c.Type); c.IsComputed() && zero != nil {
			shell.registerVar(c, varEntry{
				register: buildVariableNode(c, kg, "f0", zero),
			})
		}
		if c.Reassigned && c.Kind == symbol.KindVariable &&
			c.Type.Kind == types.KindChan && c.SourceID != nil {
			shell.registerVar(
				c,
				varEntry{register: buildIndirectRegister(c, kg, shell)},
			)
		}
		if isExprReadVar(c) {
			e := varEntry{deref: buildVariableNode(c, kg, "value", nil)}
			if c.Reassigned {
				e.register = buildIndirectRegister(c, kg, shell)
				e.disp = buildDispatcher(c, e, kg, shell)
			}
			shell.registerVar(c, e)
		}
		collectVarNodes(c, kg, shell)
	}
}

// buildIndirectRegister builds the register naming sym's active source: the
// bound channel key for an alias, the active derivation index otherwise.
func buildIndirectRegister(
	sym *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) *ir.Node {
	value, outType := any(uint32(0)), types.U32()
	if sym.SourceID != nil {
		value, outType = shell.channelKey(sym), sym.Type
	}
	return &ir.Node{
		Key:      kg.generate("bind", sym.Name),
		Type:     "variable",
		Channels: types.NewChannels(),
		Inputs:   types.Params{{Name: "f0", Type: types.U32(), Value: value}},
		Outputs:  types.Params{{Name: ir.DefaultOutputParam, Type: outType}},
	}
}

// scopeVarMembers returns members for the variable nodes declared in scopeSym,
// in declaration order with each init node before its register.
func scopeVarMembers(scopeSym *symbol.Symbol, shell *shellBuilder) ir.Members {
	var members ir.Members
	for _, c := range scopeSym.Children() {
		e := shell.varNodes[c]
		// A copy owns the nodes of a parameter only when it sets it at its start.
		held := c.Kind == symbol.KindInput && e.init != nil
		if c.Kind != symbol.KindVariable && c.Kind != symbol.KindStatefulVariable &&
			!held {
			continue
		}
		for _, n := range []*ir.Node{e.init, e.register, e.deref} {
			if n != nil {
				members = append(members, ir.Member{NodeKey: new(n.Key)})
			}
		}
	}
	return members
}

// memberNodeKeys returns every node key owned as a member under members.
func memberNodeKeys(members ir.Members) set.Set[string] {
	owned := set.New[string]()
	var walk func(members ir.Members)
	walk = func(members ir.Members) {
		for i := range members {
			if m := &members[i]; m.NodeKey != nil {
				owned.Add(*m.NodeKey)
			} else if m.Scope != nil {
				for _, stratum := range m.Scope.Strata {
					walk(stratum)
				}
				walk(m.Scope.Steps)
			}
		}
	}
	walk(members)
	return owned
}

// buildVariableNode builds sym's variable node. Its first param holds the initial
// value, edge-fed for a computed `$=`. Value-variable assignments append edge-fed
// feeder params.
func buildVariableNode(
	sym *symbol.Symbol,
	kg *keyGenerator,
	param string,
	value any,
) *ir.Node {
	nodeType := "variable"
	if sym.Kind == symbol.KindStatefulVariable {
		nodeType = "stateful_variable"
	}
	// A reactive variable holds its derivation's value type; f0 is edge-fed.
	t := sym.Type
	if t.Kind == types.KindChan {
		t = t.Unwrap()
	}
	return &ir.Node{
		Key:      kg.generate("var", sym.Name),
		Type:     nodeType,
		Channels: types.NewChannels(),
		Inputs:   types.Params{{Name: param, Type: t, Value: value}},
		Outputs:  types.Params{{Name: ir.DefaultOutputParam, Type: t}},
	}
}

// lowerVarDecl lowers a declaration's initializer: a channel-read derivation
// feeds the deref; a computed expression's entry node feeds the register.
func lowerVarDecl(
	ctx acontext.Context[parser.IVariableDeclarationContext],
	kg *keyGenerator,
	shell *shellBuilder,
) (varEntry, bool) {
	if parser.VariableBody(ctx.AST) != nil {
		name := ctx.AST.LocalVariable().IDENTIFIER().GetText()
		sym, err := ctx.Scope.Resolve(ctx, name)
		if err != nil || !sym.NamesBodyCopy() {
			return varEntry{}, true
		}
		return lowerBodyCopy(ctx, sym, kg, shell)
	}
	var (
		ident string
		expr  parser.IExpressionContext
	)
	switch {
	case ctx.AST.LocalVariable() != nil:
		local := ctx.AST.LocalVariable()
		ident, expr = local.IDENTIFIER().GetText(), local.Expression()
	case ctx.AST.StatefulVariable() != nil:
		stateful := ctx.AST.StatefulVariable()
		ident, expr = stateful.IDENTIFIER().GetText(), stateful.Expression()
	default:
		return varEntry{}, true
	}
	sym, err := ctx.Scope.Resolve(ctx, ident)
	if err != nil || expr == nil {
		return varEntry{}, true
	}
	if sym.Origin != nil || sym.IsBodyInput() {
		return varEntry{}, true
	}
	if sym.NamesBodyCopy() {
		return lowerBodyCopy(ctx, sym, kg, shell)
	}
	return lowerVarInit(ctx, sym, expr, kg, shell)
}

// lowerVarInit lowers the initializer expr of the variable sym.
func lowerVarInit[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	sym *symbol.Symbol,
	expr parser.IExpressionContext,
	kg *keyGenerator,
	shell *shellBuilder,
) (varEntry, bool) {
	e := shell.varNodes[sym]
	if sym.IsComputed() {
		return lowerComputedDecl(ctx, expr, sym, e, kg, shell)
	}
	if e.deref == nil || !isExprReadVar(sym) {
		return varEntry{}, true
	}
	if sym.Reassigned {
		return varEntry{}, collectBranch(ctx, expr, sym, kg, shell)
	}
	return varEntry{}, lowerDerivation(ctx, expr, e.deref, "value", kg, shell)
}

// lowerStructVariable lowers the fields of the struct variable that ctx declares.
func lowerStructVariable(
	ctx acontext.Context[parser.IVariableDeclarationContext],
	kg *keyGenerator,
	shell *shellBuilder,
) (members ir.Members, nodes []ir.Node, isStruct, ok bool) {
	local := ctx.AST.LocalVariable()
	if local == nil {
		return nil, nil, false, true
	}
	value := parser.StructValueOf(local.Expression())
	if value == nil {
		return nil, nil, false, true
	}
	variable, err := ctx.Scope.Resolve(ctx, local.IDENTIFIER().GetText())
	if err != nil {
		return nil, nil, true, true
	}
	for _, fieldValue := range value.AllStructFieldValue() {
		field := variable.Field(fieldValue.IDENTIFIER().GetText())
		if field == nil {
			continue
		}
		e, ok := lowerVarInit(
			ctx.Child(fieldValue), field, fieldValue.Expression(), kg, shell,
		)
		if !ok {
			return nil, nil, true, false
		}
		if e.init == nil {
			continue
		}
		members = append(
			members,
			ir.Member{NodeKey: new(e.init.Key)},
			ir.Member{NodeKey: new(e.register.Key)},
		)
		nodes = append(nodes, *e.init)
	}
	return members, nodes, true, true
}

// lowerBodyCopy lowers the copy of a body that sym names. Only a flow starts it.
func lowerBodyCopy(
	ctx acontext.Context[parser.IVariableDeclarationContext],
	sym *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (varEntry, bool) {
	return lowerCopy(ctx, sym, ctx.AST, nil, kg, shell, func() (
		map[*symbol.Symbol]argument, bool,
	) {
		return bindDeclared(ctx, sym, kg, shell)
	})
}

// variableCopyKey returns a new key for the copy of a body that sym names.
func variableCopyKey(sym *symbol.Symbol, kg *keyGenerator) string {
	// A declared name has no "$", so the key cannot match one.
	return kg.generate("$"+sym.Name, "")
}

// lowerCall lowers the copy that a call alone on the line item makes, or nil for none.
func lowerCall[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	item parser.IBodyItemContext,
	kg *keyGenerator,
	shell *shellBuilder,
) (*ir.Scope, bool) {
	single := item.SingleInvocation()
	if single == nil || single.Function() == nil {
		return nil, true
	}
	body := flow.UsedBody(ctx, single.Function())
	if body == nil {
		return nil, true
	}
	copied, ok := lowerUse(ctx.Child(single.Function()), body, kg, shell)
	return &copied, ok
}

// lowerCallCopies lowers the copy of each call that is an argument of body as a step of
// frame. Only a go to starts the step.
func lowerCallCopies[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	body *symbol.Symbol,
	frame *seqFrame,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Members, bool) {
	var copies ir.Members
	for _, ref := range ownedCalls(body, shell) {
		e, ok := lowerCopy(
			ctx.Child(ref.site), ref.variable, ref.site, frame, kg, shell, ref.bind,
		)
		if !ok {
			return nil, false
		}
		copies = append(copies, ir.Member{Scope: e.scope})
	}
	return copies, true
}

// ownedCalls returns each call that the copy of body being lowered got as an argument.
func ownedCalls(body *symbol.Symbol, shell *shellBuilder) []*bodyRef {
	var calls []*bodyRef
	for _, input := range body.Type.Inputs {
		ref := shell.args[body.FindChild(input.Name)].body
		if ref != nil && ref.owned {
			calls = append(calls, ref)
		}
	}
	return calls
}

// lowerHolder lowers a stage that got a call as an argument to a sequence of the stage
// and the copy of each call. A go to a copy ends the stage, and the copy runs then.
func lowerHolder(
	ctx acontext.Context[parser.IStageDeclarationContext],
	stageScope *symbol.Symbol,
	step bool,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Scope, []ir.Node, []ir.Edge, bool) {
	var (
		name  = stageScope.QualifiedName()
		key   = copyKey(kg, stageScope)
		frame = shell.pushSeq(name, []stepInfo{{key: key}})
	)
	frame.escalatesCompletion = step
	defer shell.popSeq()
	defer shell.ownOuter(&frame.transitions)()
	// The copy of a call is no step of its own, so no step is next.
	frame.activeIdx = 1
	copies, ok := lowerCallCopies(
		ctx.WithScope(stageScope),
		stageScope,
		frame,
		kg,
		shell,
	)
	if !ok {
		return ir.Scope{}, nil, nil, false
	}
	frame.activeIdx = 0
	stage, nodes, edges, ok := lowerStage(ctx, stageScope, true, kg, shell)
	if !ok {
		return ir.Scope{}, nil, nil, false
	}
	stage.Key = key
	shell.hidden.Add(&stage)
	return ir.Scope{
		Key:         name,
		Mode:        ir.ScopeModeSequential,
		Liveness:    stage.Liveness,
		Steps:       append(ir.Members{{Scope: &stage}}, copies...),
		Transitions: frame.transitions,
		Activations: shell.frameStarts(frame),
	}, nodes, edges, true
}

// lowerCopy lowers the copy of a body that sym names at site, with what bind returns.
// frame is the frame of the sequence that holds the copy as a step, nil for no step.
func lowerCopy[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	sym *symbol.Symbol,
	site antlr.ParserRuleContext,
	frame *seqFrame,
	kg *keyGenerator,
	shell *shellBuilder,
	bind func() (map[*symbol.Symbol]argument, bool),
) (varEntry, bool) {
	body := sym.Target
	// A copy of a body that reaches its own declaration holds itself with no end.
	declared := shell.declarationAt(site)
	if shell.declaring.Contains(declared) {
		d := codes.CircularCall.Atf(
			site,
			"variable '%s' cannot name %s '%s', which goes back to this declaration",
			sym.Name, flow.BodyNoun(body), body.Name,
		)
		// The variable of a call has no declaration that the text can name.
		if sym.AST == nil {
			d = codes.CircularCall.Atf(
				site, "%s '%s' cannot hold a copy of itself",
				flow.BodyNoun(body), body.Name,
			)
		}
		ctx.Diagnostics.Add(d)
		return varEntry{}, false
	}
	shell.declaring.Add(declared)
	defer shell.declaring.Remove(declared)
	if !hasSteps(ctx, body) {
		return varEntry{}, false
	}
	args, ok := bind()
	if !ok {
		return varEntry{}, false
	}
	key := shell.varNodes[sym].key
	switch {
	case key != "":
	case frame == nil:
		key = shell.reserve(sym, kg)
		shell.lowering.Add(sym)
		defer shell.lowering.Remove(sym)
	default:
		key = variableCopyKey(sym, kg)
	}
	shell.names[key], shell.lines[key] = sym, site.GetStart().GetLine()
	scope, ok := instantiate(ctx, body, args, key, frame != nil, kg, shell)
	if !ok {
		return varEntry{}, false
	}
	scope.Liveness = ir.LivenessGated
	e := varEntry{scope: &scope, frame: frame, key: key}
	shell.varNodes[sym] = e
	return e, true
}

// lowerComputedDecl lowers a computed initializer as an entry node feeding the
// register. Its variable reads bind as VarRefs so it stays an entry node. A `:=`
// init feeds a feeder param and re-runs on every entry. A `$=` init feeds f0, which
// the schedulers run on the first entry only.
func lowerComputedDecl[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	sym *symbol.Symbol,
	e varEntry,
	kg *keyGenerator,
	shell *shellBuilder,
) (varEntry, bool) {
	if e.register == nil {
		ctx.Diagnostics.Add(codes.NotConstant.Atf(ctx.AST,
			"variable '%s' of type %s cannot have a computed initializer",
			sym.Name, sym.Type))
		return varEntry{}, false
	}
	res, ok := analyzeExpression(ctx.Child(expr), kg, shell, true)
	if !ok {
		return varEntry{}, false
	}
	e.init = &res.node
	shell.varNodes[sym] = e
	var target ir.Handle
	if sym.Kind == symbol.KindStatefulVariable {
		target = ir.Handle{Node: e.register.Key, Param: e.register.Inputs[0].Name}
	} else {
		target = varFeederRef(e.register).input
	}
	shell.edges = append(shell.edges, ir.Edge{
		Source: res.output,
		Target: target,
		Kind:   ir.EdgeKindContinuous,
	})
	return e, true
}

// collectBranch folds a derivation into sym's dispatcher: the branch function
// joins its body and the expression's lifted-var edges re-target its node.
func collectBranch[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	sym *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) bool {
	res, ok := analyzeExpression(ctx.Child(expr), kg, shell, false)
	if !ok {
		return false
	}
	d := shell.varNodes[sym].disp
	maps.Copy(d.node.Channels.Read, res.node.Channels.Read)
	if branch, err := ctx.Scope.Root().GetChildByParserRule(expr); err == nil &&
		branch.Kind == symbol.KindFunction {
		for _, p := range branch.Type.Inputs {
			if _, exists := d.node.Inputs.Get(p.Name); exists {
				continue
			}
			// A parameter of the instance has its argument on the input of the branch.
			bound, _ := res.node.Inputs.Get(p.Name)
			d.node.Inputs = append(
				d.node.Inputs,
				types.Param{Name: p.Name, Type: p.Type, Value: bound.Value},
			)
		}
	}
	retargetEdges(ctx, shell, res.node.Key, d.node)
	d.branches = append(d.branches, res.node.Type)
	return true
}

// lowerDerivation lowers a channel-read expression into an always-live root
// subgraph, its output edged into vn's param and its channels wired as triggers.
func lowerDerivation[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	vn *ir.Node,
	param string,
	kg *keyGenerator,
	shell *shellBuilder,
) bool {
	res, ok := analyzeExpression(ctx.Child(expr), kg, shell, false)
	if !ok {
		return false
	}
	shell.rootNodes = append(shell.rootNodes, &res.node)
	shell.edges = append(shell.edges, ir.Edge{
		Source: res.output,
		Target: ir.Handle{Node: vn.Key, Param: param},
		Kind:   ir.EdgeKindContinuous,
	})
	if exprSym, err := ctx.Scope.Root().GetChildByParserRule(expr); err == nil {
		tNodes, tEdges := lowerExprTriggers(ctx, exprSym, res.node.Key, kg, shell)
		for i := range tNodes {
			shell.rootNodes = append(shell.rootNodes, &tNodes[i])
		}
		shell.edges = append(shell.edges, tEdges...)
	}
	return true
}

// lowerExprTriggers builds an on node per channel exprSym reads, each edged
// into the expression's node so channel data drives recomputation.
func lowerExprTriggers[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	exprSym *symbol.Symbol,
	nodeKey string,
	kg *keyGenerator,
	shell *shellBuilder,
) ([]ir.Node, []ir.Edge) {
	var (
		nodes []ir.Node
		edges []ir.Edge
	)
	for _, key := range sortedReads(exprSym.Channels.Read) {
		name := exprSym.Channels.Read[key]
		chanSym, err := resolveChannelRead(ctx, key, name)
		if err != nil {
			continue
		}
		result, ok := buildChannelReadNode(name, chanSym, kg, shell)
		if !ok {
			continue
		}
		if e := shell.varNodes[chanSym]; e.register != nil {
			bindReadToAlias(shell, e.register, &result.node, chanSym)
		}
		nodes = append(nodes, result.node)
		edges = append(edges, ir.Edge{
			Source: result.output,
			Target: ir.Handle{Node: nodeKey, Param: ir.DefaultInputParam},
			Kind:   ir.EdgeKindContinuous,
		})
	}
	return nodes, edges
}

// sortedReads returns the keys of reads, ordered by channel name.
func sortedReads(reads map[uint32]string) []uint32 {
	keys := slices.Collect(maps.Keys(reads))
	slices.SortFunc(keys, func(a, b uint32) int {
		return cmp.Or(strings.Compare(reads[a], reads[b]), cmp.Compare(a, b))
	})
	return keys
}

// resolveChannelRead returns the symbol of the channel that a read of key resolves to.
// name is the name in the scope that reads it, such as a called module's read, which
// can be undefined or name another symbol in ctx's scope. The lookup records nothing in
// ctx's root: analysis already recorded the names that its text reads.
func resolveChannelRead[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	key uint32,
	name string,
) (*symbol.Symbol, error) {
	sym, err := ctx.Scope.Resolve(ctx, name, symbol.WithoutUsageTracking)
	if err == nil && declaredKey(sym) == key {
		return sym, nil
	}
	return ctx.Scope.ResolveChannelKey(ctx, key)
}

// varReadRef references vn's held value. The empty node Key tells the flow
// processor to wire the handle without re-appending the node.
func varReadRef(vn *ir.Node) nodeResult {
	return nodeResult{
		node:   ir.Node{Outputs: vn.Outputs},
		output: ir.Handle{Node: vn.Key, Param: ir.DefaultOutputParam},
	}
}

// buildScaleNode builds the node that converts a value of type from to the unit of to.
func buildScaleNode(from, to types.Type, kg *keyGenerator) nodeResult {
	key := kg.generate("scale", "")
	inputs := types.Params{{Name: "value", Type: from}}
	outputs := types.Params{{Name: ir.DefaultOutputParam, Type: to}}
	*kg.synthFuncs = append(*kg.synthFuncs, ir.Function{
		Key:      compiler.ScaleSyntheticPrefix + key,
		Inputs:   inputs,
		Outputs:  outputs,
		Channels: types.NewChannels(),
	})
	return newNodeResult(ir.Node{
		Key:      key,
		Type:     compiler.ScaleSyntheticPrefix + key,
		Channels: types.NewChannels(),
		Inputs:   inputs,
		Outputs:  outputs,
	}, "value", ir.DefaultOutputParam)
}

// varFeederRef appends a fresh feeder param to vn and returns a reference
// targeting it, so each write gets its own last-write-wins input.
func varFeederRef(vn *ir.Node) nodeResult {
	param := fmt.Sprintf("f%d", len(vn.Inputs))
	vn.Inputs = append(vn.Inputs, types.Param{Name: param, Type: vn.Inputs[0].Type})
	return nodeResult{
		node:   ir.Node{Outputs: vn.Outputs},
		input:  ir.Handle{Node: vn.Key, Param: param},
		output: ir.Handle{Node: vn.Key, Param: ir.DefaultOutputParam},
	}
}

// lowerAssignment lowers `x = <rhs>` to a feeder: the RHS subgraph edged into
// a fresh input param on x's variable node.
func lowerAssignment(
	ctx acontext.Context[parser.IAssignmentContext],
	kg *keyGenerator,
	shell *shellBuilder,
) ([]ir.Node, []ir.Edge, bool) {
	sym, err := ctx.Scope.ResolveName(ctx, parser.AssignmentName(ctx.AST))
	if err != nil {
		return nil, nil, true
	}
	e := shell.varNodes[sym]
	expr := ctx.AST.Expression()
	if e.register == nil || expr == nil {
		return nil, nil, true
	}
	if sym.Type.Kind == types.KindChan {
		if sym.SourceID != nil {
			return lowerAliasRebind(ctx, e.register, expr, kg, shell)
		}
		return lowerExprReadReassign(ctx, sym, e, expr, kg, shell)
	}
	if v := statement.CastConstValue(ctx, expr, sym.Type); v != nil {
		n := newConstNode(kg.generate("const", sym.Name), sym.Type, sym.Type, v)
		ref := varFeederRef(e.register)
		return []ir.Node{n}, []ir.Edge{{
			Source: ir.Handle{Node: n.Key, Param: ir.DefaultOutputParam},
			Target: ref.input,
			Kind:   ir.EdgeKindContinuous,
		}}, true
	}
	res, ok := analyzeExpression(ctx.Child(expr), kg, shell, false)
	if !ok {
		return nil, nil, false
	}
	ref := varFeederRef(e.register)
	return []ir.Node{res.node}, []ir.Edge{{
		Source: res.output,
		Target: ref.input,
		Kind:   ir.EdgeKindContinuous,
	}}, true
}

// lowerRebind re-points a register: a constant feeder carrying the new source
// fires once per entry of the scope it appears in.
func lowerRebind(
	register *ir.Node,
	source uint32,
	kg *keyGenerator,
) ([]ir.Node, []ir.Edge, bool) {
	n := newConstNode(kg.generate("const", ""), types.U32(), types.U32(), source)
	ref := varFeederRef(register)
	return []ir.Node{n}, []ir.Edge{{
		Source: ir.Handle{Node: n.Key, Param: ir.DefaultOutputParam},
		Target: ref.input,
		Kind:   ir.EdgeKindContinuous,
	}}, true
}

// lowerExprReadReassign lowers `x = <expr>` on an exprRead variable: the RHS
// joins x's dispatcher as a branch and the step re-points x's register to it.
func lowerExprReadReassign(
	ctx acontext.Context[parser.IAssignmentContext],
	sym *symbol.Symbol,
	e varEntry,
	expr parser.IExpressionContext,
	kg *keyGenerator,
	shell *shellBuilder,
) ([]ir.Node, []ir.Edge, bool) {
	if e.deref == nil {
		return nil, nil, true
	}
	idx := len(e.disp.branches)
	if !collectBranch(ctx, expr, sym, kg, shell) {
		return nil, nil, false
	}
	return lowerRebind(e.register, uint32(idx), kg)
}

// lowerAliasRebind lowers `alias = chan`: the step re-points the alias's
// register to the named channel's key.
func lowerAliasRebind(
	ctx acontext.Context[parser.IAssignmentContext],
	register *ir.Node,
	expr parser.IExpressionContext,
	kg *keyGenerator,
	shell *shellBuilder,
) ([]ir.Node, []ir.Edge, bool) {
	if register == nil {
		return nil, nil, true
	}
	n := parser.ExpressionName(expr)
	if n.Head == "" {
		return nil, nil, true
	}
	rhs, err := ctx.Scope.ResolveName(ctx, n)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, expr))
		return nil, nil, false
	}
	return lowerRebind(register, shell.channelKey(rhs), kg)
}

// buildDispatcher builds the $sel-keyed node folding sym's derivations,
// wired between the register ($sel) and the deref (value).
func buildDispatcher(
	sym *symbol.Symbol,
	e varEntry,
	kg *keyGenerator,
	shell *shellBuilder,
) *dispatcher {
	nodeKey := kg.generate("disp", sym.Name)
	n := &ir.Node{
		Key:      nodeKey,
		Type:     ir.DispatcherSyntheticPrefix + nodeKey,
		Channels: types.NewChannels(),
		Inputs:   types.Params{{Name: "$sel", Type: types.U32()}},
		Outputs: types.Params{
			{Name: ir.DefaultOutputParam, Type: e.deref.Outputs[0].Type},
		},
	}
	e.deref.Inputs = append(e.deref.Inputs, types.Param{Name: "sel", Type: types.U32()})
	shell.edges = append(shell.edges,
		ir.Edge{
			Source: ir.Handle{Node: e.register.Key, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: nodeKey, Param: "$sel"},
			Kind:   ir.EdgeKindContinuous,
		},
		ir.Edge{
			Source: ir.Handle{Node: nodeKey, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: e.deref.Key, Param: "value"},
			Kind:   ir.EdgeKindContinuous,
		},
		ir.Edge{
			Source: ir.Handle{Node: e.register.Key, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: e.deref.Key, Param: "sel"},
			Kind:   ir.EdgeKindContinuous,
		},
	)
	return &dispatcher{node: n}
}

// buildDispatcherTriggers wires one channel-read trigger per union channel.
func buildDispatcherTriggers[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	nodeKey string,
	union types.Channels,
	kg *keyGenerator,
	shell *shellBuilder,
) types.Params {
	params := make(types.Params, 0, len(union.Read))
	for ti, key := range sortedReads(union.Read) {
		name := union.Read[key]
		chanSym, err := resolveChannelRead(ctx, key, name)
		if err != nil {
			continue
		}
		result, ok := buildChannelReadNode(name, chanSym, kg, shell)
		if !ok {
			continue
		}
		if e := shell.varNodes[chanSym]; e.register != nil {
			bindReadToAlias(shell, e.register, &result.node, chanSym)
		}
		param := fmt.Sprintf("$t%d", ti)
		params = append(
			params,
			types.Param{Name: param, Type: result.node.Outputs[0].Type},
		)
		shell.rootNodes = append(shell.rootNodes, &result.node)
		shell.edges = append(shell.edges, ir.Edge{
			Source: result.output,
			Target: ir.Handle{Node: nodeKey, Param: param},
			Kind:   ir.EdgeKindContinuous,
		})
	}
	return params
}

// finishDispatchers adds each dispatcher's channel triggers and emits its function.
func finishDispatchers[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	disps []*dispatcher,
	kg *keyGenerator,
	shell *shellBuilder,
) {
	slices.SortFunc(disps, func(a, b *dispatcher) int {
		return strings.Compare(a.node.Key, b.node.Key)
	})
	for _, d := range disps {
		d.node.Inputs = append(d.node.Inputs,
			buildDispatcherTriggers(ctx, d.node.Key, d.node.Channels, kg, shell)...)
		*kg.synthFuncs = append(*kg.synthFuncs, ir.Function{
			Key:      d.node.Type,
			Body:     ir.Body{Raw: strings.Join(d.branches, ",")},
			Inputs:   d.node.Inputs,
			Outputs:  d.node.Outputs,
			Channels: d.node.Channels.Copy(),
		})
	}
}

// retargetEdges re-points edges targeting a folded branch node at the
// dispatcher, deduping repeats and rejecting conflicting param sources.
func retargetEdges[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	shell *shellBuilder,
	branchKey string,
	disp *ir.Node,
) {
	kept := shell.edges[:0]
	for _, e := range shell.edges {
		if e.Target.Node != branchKey {
			kept = append(kept, e)
			continue
		}
		e.Target.Node = disp.Key
		if prior, found := ir.Edges(kept).FindByTarget(e.Target); found {
			if prior.Source != e.Source {
				ctx.Diagnostics.Add(codes.TriggerBinding.Atf(ctx.AST,
					"conflicting sources for dispatcher input %q", e.Target.Param))
			}
			continue
		}
		kept = append(kept, e)
	}
	shell.edges = kept
}

// newConstNode builds a constant node emitting v, with the given input and
// output types.
func newConstNode(key string, inType, outType types.Type, v any) ir.Node {
	return ir.Node{
		Key:      key,
		Type:     "constant",
		Channels: types.NewChannels(),
		Inputs:   types.Params{{Name: "value", Type: inType, Value: v}},
		Outputs:  types.Params{{Name: ir.DefaultOutputParam, Type: outType}},
	}
}

// varValue returns sym's folded initializer, or the zero of its value type.
func varValue(sym *symbol.Symbol) any {
	if sym.DefaultValue != nil {
		return sym.DefaultValue
	}
	return types.Zero(sym.Type.UnwrapChan())
}

// buildVarReadNode lowers a triggered mid-chain variable read: a constant
// whose value input references the register, emitting the live value on fire.
func buildVarReadNode(sym *symbol.Symbol, vn *ir.Node, kg *keyGenerator) nodeResult {
	n := newConstNode(
		kg.generate("read", sym.Name),
		types.VarRef(sym.Type, vn.Key),
		sym.Type,
		varValue(sym),
	)
	return newNodeResult(n, ir.DefaultInputParam, ir.DefaultOutputParam)
}

func buildVarConstNode(sym *symbol.Symbol, kg *keyGenerator) nodeResult {
	n := newConstNode(
		kg.generate("const", sym.Name), sym.Type, sym.Type, sym.DefaultValue,
	)
	return newNodeResult(n, ir.DefaultInputParam, ir.DefaultOutputParam)
}

// memberStart builds the intent to start a copy of a body at the member that ctx names.
func memberStart(
	ctx acontext.Context[parser.IIdentifierContext],
) (transitionIntent, bool) {
	variable, tail, err := ctx.Scope.CopyVariable(ctx, parser.IdentifierName(ctx.AST))
	if err != nil || variable == nil || variable.Target.BodyMember(tail) == nil {
		return transitionIntent{}, false
	}
	return startMember(variable, tail), true
}

// analyzeNamedRef builds a transition intent for `=> X` where X is a step of an
// enclosing sequence. The innermost sequence that has the step X owns the transition.
func analyzeNamedRef(
	ctx acontext.Context[parser.IIdentifierContext],
	sym *symbol.Symbol,
	shell *shellBuilder,
) (transitionIntent, bool) {
	if frame := shell.resolveTargetFrame(sym.Name); frame != nil {
		return transitionIntent{memberKey: sym.Name, targetFrame: frame}, true
	}
	ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
		ctx.AST,
		"'%s' is not a step of an enclosing sequence",
		sym.Name,
	))
	return transitionIntent{}, false
}

func buildChannelReadNode(
	name string,
	sym *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (nodeResult, bool) {
	nodeKey := kg.generate("on", name)
	chKey := shell.channelKey(sym)
	n := ir.Node{
		Key:      nodeKey,
		Type:     "on",
		Channels: types.NewChannels(),
		Inputs:   types.Params{{Name: "channel", Type: sym.Type, Value: chKey}},
		Outputs:  types.Params{{Name: ir.DefaultOutputParam, Type: sym.Type.Unwrap()}},
	}
	n.Channels.Read[chKey] = shell.channelName(sym)
	shell.addArgNode(sym, nodeKey)
	return newNodeResult(n, "", ir.DefaultOutputParam), true
}

// channelWriteType is the type of a node that writes a value to a channel.
const channelWriteType = "write"

func buildChannelWriteNode(
	name string,
	sym *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (nodeResult, bool) {
	nodeKey := kg.generate("write", name)
	chKey := shell.channelKey(sym)
	n := ir.Node{
		Key:      nodeKey,
		Type:     channelWriteType,
		Channels: types.NewChannels(),
		Inputs: types.Params{
			{Name: ir.DefaultInputParam, Type: sym.Type.Unwrap()},
			{Name: "channel", Type: sym.Type, Value: chKey},
		},
		Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.U8()}},
	}
	n.Channels.Write[chKey] = shell.channelName(sym)
	shell.addArgNode(sym, nodeKey)
	shell.addIndirect(sym, nodeKey)
	return newNodeResult(n, ir.DefaultInputParam, ir.DefaultOutputParam), true
}

// analyzeNextToken emits the intent of `next`, which ends the stage that holds it or
// completes the step that holds it.
func analyzeNextToken(
	ctx acontext.Context[parser.IFlowNodeContext],
	shell *shellBuilder,
) (flowNodeResult, bool) {
	if shell.exits == nil && shell.top() == nil {
		ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
			ctx.AST, "'next' used outside of a stage or sequence",
		))
		return flowNodeResult{}, false
	}
	return flowNodeResult{transition: &transitionIntent{isNext: true}}, true
}

func analyzeFunctionNode(
	ctx acontext.Context[parser.IFunctionContext],
	kg *keyGenerator,
	shell *shellBuilder,
	triggered bool,
) (nodeResult, bool) {
	head, tail := parser.FunctionNameParts(ctx.AST)
	name := head
	if tail != "" {
		name = head + "." + tail
	}
	sym, err := ctx.ResolveCallee(head, tail)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return nodeResult{}, false
	}
	// A call that reads as an expression was registered as a synthetic function.
	synth, err := ctx.Scope.Root().GetChildByParserRule(ctx.AST)
	if err == nil {
		return lowerSynthNode(ctx, synth, kg, shell, triggered)
	}
	if sym.Exec == symbol.ExecWASM {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return nodeResult{}, false
	}
	if sym.Type.Kind != types.KindFunction {
		ctx.Diagnostics.Add(codes.NotCallable.Atf(
			ctx.AST,
			"expected function type, got %s",
			sym.Type,
		))
		return nodeResult{}, false
	}
	key := kg.generate(name, "")
	// Node.Type is the canonical module path so factories find it. After
	// alias indirection in Resolve, sym's tree position already points at
	// the canonical module member; QualifiedName joins the parts.
	nodeType := sym.QualifiedName()
	freshType := types.Freshen(sym.Type, key)
	n := ir.Node{
		Key:      key,
		Type:     nodeType,
		Channels: sym.Channels.Copy(),
		Inputs:   slices.Clone(symbol.FlatParams(freshType.Inputs)),
		Outputs:  slices.Clone(freshType.Outputs),
	}
	inputs, args, ok := extractInputValues(
		ctx.Child(ctx.AST.InputValues()), n.Inputs, n, sym, kg, shell,
	)
	if !ok {
		return nodeResult{}, false
	}
	n.Inputs = inputs
	inputParam := triggerParam
	if sym.Trigger.Target != "" {
		inputParam = sym.Trigger.Target
	}
	res := newNodeResult(n, inputParam, firstOutputParam(n.Outputs))
	res.args = args
	return res, true
}

// analyzeExpression lowers an expression into a node. triggered means the node
// sits behind a flow trigger, so lifted value-variable params bind as VarRefs
// sampled per fire rather than edges that wake the node on writes.
func analyzeExpression(
	ctx acontext.Context[parser.IExpressionContext],
	kg *keyGenerator,
	shell *shellBuilder,
	triggered bool,
) (nodeResult, bool) {
	sym, err := ctx.Scope.Root().GetChildByParserRule(ctx.AST)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return nodeResult{}, false
	}

	if sym.Kind == symbol.KindConstant {
		outputType := ctx.Constraints.ApplySubstitutions(sym.Type.Outputs[0].Type)
		parsedValue, err := literal.ParseConst(ctx.AST, outputType)
		if err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
			return nodeResult{}, false
		}
		n := newConstNode(
			kg.generate("const", ""), outputType, outputType, parsedValue.Value,
		)
		return newNodeResult(n, ir.DefaultInputParam, ir.DefaultOutputParam), true
	}

	return lowerSynthNode(ctx, sym, kg, shell, triggered)
}

// lowerSynthNode builds the node for a synthetic expression function.
func lowerSynthNode[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	sym *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
	triggered bool,
) (nodeResult, bool) {
	key := kg.generate(sym.Name, "")
	freshType := types.Freshen(sym.Type, key)
	if len(freshType.Outputs) == 0 || !freshType.Outputs[0].Type.IsValid() {
		ctx.Diagnostics.Add(codes.FlowConnection.Atf(
			ctx.AST,
			"%s has no output value",
			ctx.AST.GetText(),
		))
		return nodeResult{}, false
	}
	outputType := ctx.Constraints.ApplySubstitutions(freshType.Outputs[0].Type)
	n := ir.Node{
		Key:      key,
		Type:     sym.QualifiedName(),
		Channels: sym.Channels.Copy(),
		Inputs:   freshType.Inputs,
		Outputs:  types.Params{{Name: ir.DefaultOutputParam, Type: outputType}},
	}
	wireVarEdges(ctx, shell, kg, &n, triggered)
	return newNodeResult(n, ir.DefaultInputParam, ir.DefaultOutputParam), true
}

// wireVarEdges feeds each lifted variable-read param from its variable node.
// On a triggered node a register-backed value variable binds as a VarRef
// instead of an edge: sampled per fire, and writes never wake the node.
func wireVarEdges[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	shell *shellBuilder,
	kg *keyGenerator,
	n *ir.Node,
	triggered bool,
) {
	for i, p := range n.Inputs {
		// A lifted input carries the name its expression reads, such as m.doubled.
		head, tail, _ := strings.Cut(p.Name, ".")
		vsym, err := ctx.Scope.ResolveName(ctx, parser.Name{Head: head, Tail: tail})
		if err != nil {
			continue
		}
		if arg, bound := shell.args[vsym]; bound {
			// Cloned so the value stays off the params that every instance shares.
			n.Inputs = slices.Clone(n.Inputs)
			n.Inputs[i].Value = arg.value
			if p.Type.Kind == types.KindChan {
				n.Inputs[i].Value = arg.channel
				bindParameterChannel(&n.Channels, vsym, arg)
				shell.argNodes.Add(n.Key)
			}
			continue
		}
		e := shell.varNodes[vsym]
		// An alias lifts behind a register-bound read node, so the param
		// follows rebinds and gates on data arrival.
		if vsym.Type.Kind == types.KindChan && vsym.SourceID != nil &&
			e.register != nil {
			r, ok := buildChannelReadNode(p.Name, vsym, kg, shell)
			if !ok {
				continue
			}
			bindReadToAlias(shell, e.register, &r.node, vsym)
			shell.rootNodes = append(shell.rootNodes, &r.node)
			shell.edges = append(shell.edges, ir.Edge{
				Source: r.output,
				Target: ir.Handle{Node: n.Key, Param: p.Name},
				Kind:   ir.EdgeKindContinuous,
			})
			continue
		}
		if triggered && e.deref == nil && e.register != nil {
			// Cloned so the stamp stays off the synth function's shared params.
			n.Inputs = slices.Clone(n.Inputs)
			n.Inputs[i].Type = types.VarRef(p.Type, e.register.Key)
			continue
		}
		src := e.deref
		if src == nil {
			src = e.register
		}
		if src != nil {
			shell.edges = append(shell.edges, ir.Edge{
				Source: ir.Handle{Node: src.Key, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: n.Key, Param: p.Name},
				Kind:   ir.EdgeKindContinuous,
			})
		}
	}
}

// bindParameterChannel replaces the slot of the parameter in channels with its channel.
func bindParameterChannel(
	channels *types.Channels,
	param *symbol.Symbol,
	arg argument,
) {
	slot := uint32(param.ID)
	if _, ok := channels.Read[slot]; ok {
		delete(channels.Read, slot)
		channels.Read[arg.channel] = arg.name
	}
	if _, ok := channels.Write[slot]; ok {
		delete(channels.Write, slot)
		channels.Write[arg.channel] = arg.name
	}
}

// Analyze performs semantic analysis on parsed Arc code and builds the IR.
// Returns a partially complete IR even on errors for LSP support.
//
// The root parameter is the pre-built program root. Callers construct it
// (typically via symbol.NewRoot) so the text package never needs to know
// which built-ins are loaded or where external symbols come from.
func Analyze(
	ctx context.Context,
	t Text,
	root *symbol.Symbol,
	cfgs ...parser.Config,
) (ir.IR, *diagnostics.Diagnostics) {
	return analyze(ctx, t, root, false, cfgs)
}

// AnalyzeModule is Analyze under the module rules.
func AnalyzeModule(
	ctx context.Context,
	t Text,
	root *symbol.Symbol,
	cfgs ...parser.Config,
) (ir.IR, *diagnostics.Diagnostics) {
	return analyze(ctx, t, root, true, cfgs)
}

// AnalyzeLinkedModule is AnalyzeModule, with the functions of each module that root
// loaded in the result, so that it compiles.
func AnalyzeLinkedModule(
	ctx context.Context,
	t Text,
	root *symbol.Symbol,
	cfgs ...parser.Config,
) (ir.IR, *diagnostics.Diagnostics) {
	i, diag := AnalyzeModule(ctx, t, root, cfgs...)
	if l := loaderOf(root); l != nil {
		for _, u := range l.loaded() {
			i.Functions = append(i.Functions, u.ir.Functions...)
		}
	}
	return i, diag
}

func analyze(
	ctx context.Context,
	t Text,
	root *symbol.Symbol,
	module bool,
	cfgs []parser.Config,
) (ir.IR, *diagnostics.Diagnostics) {
	u, diag := analyzeUnit(ctx, t, root, module, cfgs)
	return u.ir, diag
}

// analyzeUnit lowers t into a unit. An automation links the modules its root
// loaded. A module lowers alone, so each module enters a program once.
func analyzeUnit(
	ctx context.Context,
	t Text,
	root *symbol.Symbol,
	module bool,
	cfgs []parser.Config,
) (unit, *diagnostics.Diagnostics) {
	var (
		aCtx = acontext.NewRoot(ctx, t.AST, root).
			WithConfig(parser.ConfigOf(cfgs...)).
			WithModule(module)
		i = ir.IR{
			Symbols:    aCtx.Scope,
			TypeMap:    aCtx.TypeMap,
			FmtStrings: aCtx.FmtStrings,
		}
	)

	analyzer.AnalyzeProgram(aCtx)
	i.Authorities = authority.Analyze(aCtx)
	if !aCtx.Diagnostics.Ok() {
		return unit{ir: i}, aCtx.Diagnostics
	}

	i.Functions = collectFunctions(i.Symbols)
	kg := newKeyGenerator(&i.Functions, root.Name)
	shell := newShellBuilder(collectSynthByAST(aCtx.Scope.Root()))
	collectVarNodes(aCtx.Scope.Root(), kg, shell)
	// Every unit reads the variable nodes of the modules loaded before it. Only an
	// automation links their code.
	deps := loadedDeps(root, &i, shell)
	var units []*unit
	if !module {
		units = deps
	}

	if !lowerRoot(aCtx, &i, root, kg, shell) {
		return unit{ir: i}, aCtx.Diagnostics
	}

	linkUnits(aCtx, &i, units, module, shell)
	if d := resolveAndStratify(aCtx, &i, deps, module); d != nil {
		return unit{ir: i}, d
	}
	// A module links no unit, but its flows can loop through the units it reads.
	var unlinked []*unit
	if module {
		unlinked = deps
	}
	checkChannelLoops(
		shell.loopIR(&i, unlinked),
		shell.sources,
		shell.uses,
		aCtx.Diagnostics,
	)
	for _, u := range units {
		shell.indirect.Add(u.indirect.Slice()...)
	}
	if !module {
		i.TimeGroups = timegroup.Analyze(ctx, i, shell.indirect)
	}
	return shell.unit(i), aCtx.Diagnostics
}

// linkUnits links units into i and binds their activations. Only an automation has each
// scope, so only it can label them and bind a module's.
func linkUnits(
	ctx acontext.Context[parser.IProgramContext],
	i *ir.IR,
	units []*unit,
	module bool,
	shell *shellBuilder,
) {
	link(i, units)
	shell.bindUnits(&i.Root, units)
	if module {
		return
	}
	checkActivationsBound(ctx, shell.activations)
	labelScopes(slices.Concat(i.Root.Strata...), shell)
}

// lowerRoot lowers the top-level items of the program of ctx into the root scope of i,
// with the nodes and edges that they add to shell.
func lowerRoot(
	ctx acontext.Context[parser.IProgramContext],
	i *ir.IR,
	root *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) bool {
	// The root scope is always parallel and always-live.
	i.Root = ir.Scope{
		Mode:     ir.ScopeModeParallel,
		Liveness: ir.LivenessAlways,
	}
	rootMembers, ok := lowerTopLevelItems(ctx, i, kg, shell)
	if !ok {
		return false
	}

	// Anonymous bodies live as members of their enclosing scope; their flat IR
	// still registers in the program's global node and edge lists.
	i.Nodes = append(i.Nodes, shell.bodyNodes...)
	appendDispatcherFunctions(ctx, root, kg, shell)
	rootMembers = appendRootNodes(i, rootMembers, shell.rootNodes)
	i.Edges = append(i.Edges, shell.edges...)

	if len(rootMembers) > 0 {
		i.Root.Strata = []ir.Members{rootMembers}
	}
	return true
}

// unit returns the unit of the program i, which s built.
func (s *shellBuilder) unit(i ir.IR) unit {
	return unit{
		ir:       i,
		varNodes: s.varNodes,
		members:  s.members,
		names:    s.names,
		lines:    s.lines,
		places:   s.places,
		hidden:   s.hidden,
		unbound:  s.activations,
		indirect: s.indirect,
	}
}

// bindUnits binds the activations of s and those that units left unbound to the scopes
// under root. It keeps only the ones that no scope matches.
func (s *shellBuilder) bindUnits(root *ir.Scope, units []*unit) {
	for _, u := range units {
		for key, a := range u.unbound {
			s.activations[key] = append(s.activations[key], a...)
		}
	}
	for _, start := range s.starts {
		s.activations[start.key] = append(
			s.activations[start.key], s.memberKeys(start),
		)
	}
	bound := set.New[string]()
	bindActivations(root, s.activations, bound)
	raiseStarts(root, nil, nil)
	maps.DeleteFunc(s.activations, func(key string, _ []ir.Activation) bool {
		return bound.Contains(key)
	})
}

func collectFunctions(scope *symbol.Symbol) []ir.Function {
	var fns []ir.Function
	for _, c := range scope.Children() {
		if c.Kind != symbol.KindFunction || c.AST == nil {
			continue
		}
		bodyAst := c.AST
		if fnDecl, ok := c.AST.(parser.IFunctionDeclarationContext); ok {
			bodyAst = fnDecl.Block()
		}
		fns = append(fns, ir.Function{
			Key:      c.QualifiedName(),
			Body:     ir.Body{Raw: bodyAst.GetText(), AST: bodyAst},
			Inputs:   symbol.FlatParams(c.Type.Inputs),
			Outputs:  c.Type.Outputs,
			Channels: c.Channels,
			Symbol:   c,
		})
	}
	return fns
}

func loadedDeps(root *symbol.Symbol, i *ir.IR, shell *shellBuilder) []*unit {
	l := loaderOf(root)
	if l == nil {
		return nil
	}
	deps := l.loaded()
	for _, u := range deps {
		maps.Copy(shell.varNodes, u.varNodes)
		maps.Copy(shell.members, u.members)
		maps.Copy(shell.names, u.names)
		maps.Copy(shell.lines, u.lines)
		maps.Copy(shell.places, u.places)
		maps.Copy(shell.hidden, u.hidden)
		maps.Copy(i.TypeMap, u.ir.TypeMap)
		maps.Copy(i.FmtStrings, u.ir.FmtStrings)
	}
	return deps
}

// appendRootNodes appends the always-live nodes to i, adds each one not already in
// members to it, and returns members.
func appendRootNodes(i *ir.IR, members ir.Members, nodes []*ir.Node) ir.Members {
	owned := memberNodeKeys(members)
	for _, vn := range nodes {
		i.Nodes = append(i.Nodes, *vn)
		if !owned.Contains(vn.Key) {
			members = append(members, ir.Member{NodeKey: new(vn.Key)})
		}
	}
	return members
}

// checkActivationsBound is a safety net: a flow that starts a stage or sequence
// places its scope in the scope that holds the flow, so every activation binds.
func checkActivationsBound(
	aCtx acontext.Context[parser.IProgramContext],
	unbound map[string][]ir.Activation,
) {
	for key := range unbound {
		aCtx.Diagnostics.Add(diagnostics.Errorf(
			aCtx.AST,
			"internal: activation target '%s' did not bind to any scope",
			key,
		))
	}
}

// lowerTopLevelItems lowers every top-level item into i and returns the members of
// the root scope. Module-scope flow nodes become leaf-node members; top-level
// sequence and stage declarations become nested Scope members.
func lowerTopLevelItems(
	aCtx acontext.Context[parser.IProgramContext],
	i *ir.IR,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Members, bool) {
	var rootMembers ir.Members
	for _, item := range aCtx.AST.AllTopLevelItem() {
		members, nodes, edges, ok := lowerTopLevelItem(aCtx, item, kg, shell)
		if !ok {
			return nil, false
		}
		rootMembers = append(rootMembers, members...)
		i.Nodes = append(i.Nodes, nodes...)
		i.Edges = append(i.Edges, edges...)
	}
	return rootMembers, true
}

func lowerTopLevelItem(
	aCtx acontext.Context[parser.IProgramContext],
	item parser.ITopLevelItemContext,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Members, []ir.Node, []ir.Edge, bool) {
	if decl := item.VariableDeclaration(); decl != nil {
		if members, nodes, isStruct, ok := lowerStructVariable(
			aCtx.Child(decl), kg, shell,
		); isStruct {
			return members, nodes, nil, ok
		}
		e, ok := lowerVarDecl(aCtx.Child(decl), kg, shell)
		if e.scope != nil {
			return ir.Members{{Scope: e.scope}}, nil, nil, true
		}
		if !ok || e.init == nil {
			return nil, nil, nil, ok
		}
		// The init node and register precede the flows that read them.
		members := ir.Members{
			{NodeKey: new(e.init.Key)},
			{NodeKey: new(e.register.Key)},
		}
		return members, []ir.Node{*e.init}, nil, true
	}
	if flow := item.FlowStatement(); flow != nil {
		nodes, edges, bodyMembers, _, ok := analyzeFlow(aCtx.Child(flow), kg, shell)
		if !ok {
			return nil, nil, nil, false
		}
		members := make(ir.Members, 0, len(nodes)+len(bodyMembers))
		for _, n := range nodes {
			members = append(members, ir.Member{NodeKey: new(n.Key)})
		}
		return append(members, bodyMembers...), nodes, edges, true
	}
	decl := parser.DeclarationOf(item)
	if decl == nil {
		return nil, nil, nil, true
	}
	// A named declaration is a template, and each use lowers a copy of it.
	if decl.IDENTIFIER() != nil {
		return nil, nil, nil, checkDeclaration(aCtx.Child(decl), shell)
	}
	scope, nodes, edges, ok := lowerDeclaration(aCtx.Child(decl), kg, shell)
	if !ok {
		return nil, nil, nil, false
	}
	shell.lines[scope.Key] = decl.GetStart().GetLine()
	return ir.Members{{Scope: &scope}}, nodes, edges, true
}

// appendDispatcherFunctions gives each reassigned variable's dispatcher in root its
// union channel triggers and appends its function to the program. A loaded module's
// dispatchers already carry theirs.
func appendDispatcherFunctions(
	aCtx acontext.Context[parser.IProgramContext],
	root *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) {
	disps := make([]*dispatcher, 0, len(shell.varNodes))
	for sym, e := range shell.varNodes {
		if e.disp != nil && sym.Root() == root {
			disps = append(disps, e.disp)
		}
	}
	finishDispatchers(aCtx, disps, kg, shell)
}

// raiseStarts moves each start at a member from a scope that no trigger starts to gate,
// the nearest scope above it that a trigger starts. path goes from gate to s.
func raiseStarts(s, gate *ir.Scope, path []string) {
	visit := func(m *ir.Member) {
		if m.Scope == nil {
			return
		}
		if m.Scope.Liveness == ir.LivenessGated {
			raiseStarts(m.Scope, m.Scope, nil)
			return
		}
		to := append(slices.Clone(path), m.Scope.Key)
		if gate != nil {
			for _, a := range m.Scope.Activations {
				a.Path = slices.Concat(to, a.Path)
				gate.Activations = append(gate.Activations, a)
			}
			m.Scope.Activations = nil
		}
		raiseStarts(m.Scope, gate, to)
	}
	for si := range s.Strata {
		for mi := range s.Strata[si] {
			visit(&s.Strata[si][mi])
		}
	}
	for mi := range s.Steps {
		visit(&s.Steps[mi])
	}
}

// bindActivations stamps each deferred activation of a stage or sequence that a flow
// starts onto the matching scope member under s, and adds the key of each bound
// scope to bound.
func bindActivations(
	s *ir.Scope,
	activations map[string][]ir.Activation,
	bound set.Set[string],
) {
	visit := func(m *ir.Member) {
		if m.Scope == nil {
			return
		}
		if a, ok := activations[m.Scope.Key]; ok {
			m.Scope.Activations = append(m.Scope.Activations, a...)
			bound.Add(m.Scope.Key)
		}
		bindActivations(m.Scope, activations, bound)
	}
	for si := range s.Strata {
		for mi := range s.Strata[si] {
			visit(&s.Strata[si][mi])
		}
	}
	for mi := range s.Steps {
		visit(&s.Steps[mi])
	}
}

// resolveAndStratify resolves the node types of i and stratifies it. It returns
// the diagnostics to report when either step fails, and nil otherwise.
func resolveAndStratify(
	aCtx acontext.Context[parser.IProgramContext],
	i *ir.IR,
	deps []*unit,
	module bool,
) *diagnostics.Diagnostics {
	if len(i.Nodes) == 0 {
		return nil
	}
	// A module's edges reach the variable nodes of the modules it imports,
	// so it is checked beside them and keeps only its own nodes after.
	own, ownEdges := len(i.Nodes), len(i.Edges)
	if module {
		for _, u := range deps {
			i.Nodes = append(i.Nodes, u.ir.Nodes...)
			i.Edges = append(i.Edges, u.ir.Edges...)
		}
	}
	ok := analyzer.ResolveNodeTypes(
		i.Nodes,
		i.Edges,
		aCtx.Constraints,
		aCtx.Diagnostics,
	)
	var d *diagnostics.Diagnostics
	if ok {
		d = stratifier.Stratify(i, aCtx.Diagnostics)
	}
	i.Nodes, i.Edges = i.Nodes[:own:own], i.Edges[:ownEdges:ownEdges]
	if !ok {
		return aCtx.Diagnostics
	}
	if d != nil && !d.Ok() {
		return d
	}
	return nil
}

type flowChainProcessor struct {
	kg                 *keyGenerator
	shell              *shellBuilder
	prevNode           *ir.Node
	ctx                acontext.Context[parser.IFlowStatementContext]
	prevOutput         ir.Handle
	nodes              []ir.Node
	edges              []ir.Edge
	additionalTriggers []nodeResult
	totalFlowNodes     int
	currentIndex       int
	lastOpIndex        int
	// transitionEmitted is set when the chain terminated in a transition
	// target (e.g. `=> main`, `=> next`). Used to distinguish valid chains
	// that emit zero edges (source -> scope activation) from orphan chains.
	transitionEmitted bool
	// bodyMembers collects lowered anonymous-body scopes for placement as members
	// of the scope enclosing this flow.
	bodyMembers []ir.Member
}

func newFlowChainProcessor(
	ctx acontext.Context[parser.IFlowStatementContext],
	kg *keyGenerator,
	shell *shellBuilder,
) *flowChainProcessor {
	var total int
	for _, child := range ctx.AST.GetChildren() {
		if _, ok := child.(parser.IFlowNodeContext); ok {
			total++
		}
	}
	return &flowChainProcessor{ctx: ctx, kg: kg, shell: shell, totalFlowNodes: total}
}

func (p *flowChainProcessor) edgeKind() ir.EdgeKind {
	children := p.ctx.AST.GetChildren()
	if p.lastOpIndex < 0 || p.lastOpIndex >= len(children) {
		return ir.EdgeKindContinuous
	}
	op, ok := children[p.lastOpIndex].(parser.IFlowOperatorContext)
	if !ok {
		return ir.EdgeKindContinuous
	}
	return flowOperatorEdgeKind(op)
}

// injectImplicitTriggers adds the implicit triggers of the flow statement's head.
func (p *flowChainProcessor) injectImplicitTriggers(
	head antlr.ParserRuleContext,
) bool {
	triggers, ok := implicitTriggers(p.ctx, p.kg, p.shell, head)
	if !ok {
		return false
	}
	for _, t := range triggers {
		if t.node.Key != "" {
			p.nodes = append(p.nodes, t.node)
		}
		p.addTrigger(t)
	}
	return true
}

// addTrigger makes result the head's trigger, or an extra one if it has one.
func (p *flowChainProcessor) addTrigger(result nodeResult) {
	if p.prevNode == nil {
		p.prevOutput = result.output
		p.prevNode = &result.node
		return
	}
	p.additionalTriggers = append(p.additionalTriggers, result)
}

// implicitTriggers returns a trigger for each channel or reactive variable that head
// reads, so `f(count * 2)` expands to `count -> f(count * 2)`.
func implicitTriggers[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	kg *keyGenerator,
	shell *shellBuilder,
	head antlr.ParserRuleContext,
) ([]nodeResult, bool) {
	var triggers []nodeResult
	reads := headChannelReads(ctx, shell, head)
	for _, key := range sortedReads(reads) {
		chName := reads[key]
		chanSym, err := resolveChannelRead(ctx, key, chName)
		if err != nil {
			continue
		}
		result, ok := buildChannelReadNode(chName, chanSym, kg, shell)
		if !ok {
			return nil, false
		}
		if e := shell.varNodes[chanSym]; e.register != nil {
			bindReadToAlias(shell, e.register, &result.node, chanSym)
		}
		triggers = append(triggers, result)
	}
	for _, vn := range headVarReads(ctx, shell, head) {
		triggers = append(triggers, varReadRef(vn))
	}
	return triggers, true
}

// headVarReads returns the nodes of the reactive variables a call's inputs read.
func headVarReads[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	shell *shellBuilder,
	head antlr.ParserRuleContext,
) []*ir.Node {
	fn, ok := head.(parser.IFunctionContext)
	if !ok {
		return nil
	}
	var nodes []*ir.Node
	for _, arg := range symbol.FunctionArguments(fn) {
		for _, pe := range parser.CollectNamedPrimaries(arg.Expr, ctx.FmtStrings) {
			sym, err := ctx.Scope.ResolveName(ctx, parser.PrimaryName(pe))
			if err != nil || !isExprReadVar(sym) {
				continue
			}
			rn := shell.varNodes[sym].readNode(sym)
			if rn != nil && !slices.Contains(nodes, rn) {
				nodes = append(nodes, rn)
			}
		}
	}
	return nodes
}

// headChannelReads returns the channels a flow head reads, through its own
// expression, a call's computed inputs, or the body of the function it calls. A
// constant reads none.
func headChannelReads[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	shell *shellBuilder,
	head antlr.ParserRuleContext,
) map[uint32]string {
	root := ctx.Scope.Root()
	reads := make(map[uint32]string)
	if sym, err := root.GetChildByParserRule(head); err == nil {
		if sym.Kind == symbol.KindConstant {
			return nil
		}
		maps.Copy(reads, sym.Channels.Read)
	}
	fn, ok := head.(parser.IFunctionContext)
	if !ok {
		return reads
	}
	args := symbol.FunctionArguments(fn)
	for _, arg := range args {
		if synth, err := root.GetChildByParserRule(arg.Expr); err == nil {
			maps.Copy(reads, synth.Channels.Read)
		}
	}
	maps.Copy(reads, calleeChannelReads(ctx, shell, fn, args))
	return reads
}

// calleeChannelReads returns the channels that the body of the function fn calls
// reads. A read through a channel input resolves to the channel its argument names.
func calleeChannelReads[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	shell *shellBuilder,
	fn parser.IFunctionContext,
	args []symbol.Argument,
) map[uint32]string {
	callee, err := ctx.ResolveCallee(parser.FunctionNameParts(fn))
	if err != nil {
		return nil
	}
	positional := slices.DeleteFunc(
		slices.Clone(callee.Type.Inputs),
		func(p types.Param) bool { return p.Name == callee.Trigger.Target },
	)
	exprs := make(map[string]parser.IExpressionContext, len(args))
	for _, arg := range args {
		if arg.Name != "" {
			exprs[arg.Name] = arg.Expr
		} else if arg.Index < len(positional) {
			exprs[positional[arg.Index].Name] = arg.Expr
		}
	}
	children := callee.Children()
	reads := make(map[uint32]string, len(callee.Channels.Read))
	for id, name := range callee.Channels.Read {
		i := slices.IndexFunc(children, func(c *symbol.Symbol) bool {
			return c.Kind == symbol.KindInput && uint32(c.ID) == id
		})
		if i < 0 {
			reads[id] = name
			continue
		}
		n := parser.ExpressionName(exprs[children[i].Name])
		// A field of a struct parameter reads what the struct argument gives the field.
		if param, field, ok := strings.Cut(children[i].Name, "."); ok {
			n = structFieldName(exprs[param], field)
		}
		if n.Head == "" {
			continue
		}
		if arg, err := ctx.Scope.ResolveName(ctx, n); err == nil {
			reads[shell.channelKey(arg)] = n.String()
		}
	}
	return reads
}

// structFieldName returns the name that the struct argument expr gives field.
func structFieldName(expr parser.IExpressionContext, field string) parser.Name {
	if value := parser.StructValueOf(expr); value != nil {
		for _, v := range value.AllStructFieldValue() {
			if v.IDENTIFIER().GetText() == field {
				return parser.ExpressionName(v.Expression())
			}
		}
		return parser.Name{}
	}
	n := parser.ExpressionName(parser.Unparen(expr))
	if n.Head != "" {
		n.Tail = strings.TrimPrefix(n.Tail+"."+field, ".")
	}
	return n
}

func (p *flowChainProcessor) processFlowNode(flowNode parser.IFlowNodeContext) bool {
	p.currentIndex++
	isLast := p.currentIndex == p.totalFlowNodes
	isSink := isLast && flowNode.Identifier() != nil

	hadPrev := p.prevNode != nil
	if p.currentIndex == 1 && !hadPrev && !p.triggerHead(flowNode) {
		return false
	}
	implicit := !hadPrev && p.prevNode != nil

	isFirst := p.prevNode == nil
	result, ok := analyzeFlowNode(
		p.ctx.Child(flowNode), p.kg, p.shell, isFirst, isSink,
	)
	if !ok {
		return false
	}
	// An implicit trigger activates the head and never feeds a declared trigger.
	if implicit {
		result.node.input.Param = triggerParam
	}

	if result.bodyScope != nil {
		p.bodyMembers = append(p.bodyMembers, ir.Member{Scope: result.bodyScope})
	}

	if result.transition != nil {
		return p.consumeTransition(*result.transition, flowNode)
	}

	node := result.node
	if isSink && node.node.Key == "" && len(p.nodes) == 0 &&
		parser.InSequence(p.ctx.AST) {
		p.readStepSource()
	}
	if p.prevNode != nil && !p.connect(flowNode, node, isSink) {
		return false
	}
	p.addArgs(node.args)
	// Handle additional triggers (for expressions with multiple channel references)
	if len(p.additionalTriggers) > 0 {
		for _, trigger := range p.additionalTriggers {
			p.edges = append(p.edges, ir.Edge{
				Source: trigger.output,
				Target: node.input,
				Kind:   ir.EdgeKindContinuous,
			})
		}
		p.additionalTriggers = nil
	}

	if len(node.node.Outputs) > 0 {
		p.prevOutput = node.output
	}
	p.prevNode = &node.node
	if node.node.Key != "" {
		p.nodes = append(p.nodes, node.node)
	}
	return true
}

// triggerHead injects the implicit triggers of flowNode, the first node of the chain,
// when it is an expression or a function.
func (p *flowChainProcessor) triggerHead(flowNode parser.IFlowNodeContext) bool {
	if expr := flowNode.Expression(); expr != nil {
		return p.injectImplicitTriggers(expr)
	}
	if fn := flowNode.Function(); fn != nil {
		return p.injectImplicitTriggers(fn)
	}
	return true
}

// connect wires the output of the previous node to node, through a node that converts
// its value when node is a sink in another unit. It reports false when the previous
// node has no output.
func (p *flowChainProcessor) connect(
	flowNode parser.IFlowNodeContext,
	node nodeResult,
	isSink bool,
) bool {
	if len(p.prevNode.Outputs) == 0 {
		p.ctx.Diagnostics.Add(codes.FlowConnection.Atf(
			flowNode,
			"function '%s' has no output to connect in flow chain",
			p.prevNode.Type,
		))
		return false
	}
	from := p.prevNode.Outputs[0].Type
	if !checkEdge(p.ctx.Child(flowNode), from, p.edgeKind()) {
		return false
	}
	takeSeries(from, node)
	if scale, ok := sinkScale(p.ctx.Child(flowNode), from, node, isSink, p.kg); ok {
		p.edges = append(p.edges, ir.Edge{
			Source: p.prevOutput,
			Target: scale.input,
			Kind:   p.edgeKind(),
		})
		p.nodes = append(p.nodes, scale.node)
		p.prevOutput = scale.output
	}
	p.edges = append(p.edges, ir.Edge{
		Source: p.prevOutput,
		Target: node.input,
		Kind:   p.edgeKind(),
	})
	return true
}

// takeSeries makes node take a whole series when it writes a channel and the edge to it
// carries values of type from, a series.
func takeSeries(from types.Type, node nodeResult) {
	if from.Kind == types.KindSeries && node.node.Type == "write" {
		node.node.Inputs[0].Type = from
	}
}

// checkEdge reports whether an edge of kind can carry a value of type t to the node at
// ctx.AST. It is not decided when a series is true, so it cannot be a condition.
func checkEdge[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	t types.Type,
	kind ir.EdgeKind,
) bool {
	if kind != ir.EdgeKindConditional || t.Kind != types.KindSeries {
		return true
	}
	ctx.Diagnostics.Add(codes.FlowConnection.Atf(
		ctx.AST, "a %s cannot be a condition", t,
	).WithNote("give a bool, such as len(s) > 0 in a function"))
	return false
}

// checkStepEnd reports whether the step at ctx.AST, which ends with last over an edge
// of kind, can end. A step ends on a true value, which a series cannot be.
func checkStepEnd[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	last ir.Node,
	kind ir.EdgeKind,
) bool {
	if kind != ir.EdgeKindConditional || len(last.Outputs) == 0 ||
		last.Outputs[0].Type.Kind != types.KindSeries {
		return true
	}
	ctx.Diagnostics.Add(codes.FlowConnection.Atf(
		ctx.AST, "a step cannot end with a %s", last.Outputs[0].Type,
	).WithNote("end the step with a function that takes the series"))
	return false
}

// addArgs adds args, the nodes that compute the inputs of a call, to the chain. Each
// fires on the same trigger as its call and precedes it in member order, so the call
// samples the value computed in the same pass.
func (p *flowChainProcessor) addArgs(args []ir.Node) {
	for _, arg := range args {
		if p.prevNode != nil {
			p.edges = append(p.edges, ir.Edge{
				Source: p.prevOutput,
				Target: ir.Handle{Node: arg.Key, Param: ir.DefaultInputParam},
				Kind:   p.edgeKind(),
			})
		}
		for _, trigger := range p.additionalTriggers {
			p.edges = append(p.edges, ir.Edge{
				Source: trigger.output,
				Target: ir.Handle{Node: arg.Key, Param: ir.DefaultInputParam},
				Kind:   ir.EdgeKindContinuous,
			})
		}
		p.nodes = append(p.nodes, arg)
	}
}

// sinkScale returns the node that converts a value of type from for node when node, the
// node of the flow node of ctx, is a sink in another unit, such as a variable or a
// channel. It returns false when the value needs no conversion.
func sinkScale(
	ctx acontext.Context[parser.IFlowNodeContext],
	from types.Type,
	node nodeResult,
	isSink bool,
	kg *keyGenerator,
) (nodeResult, bool) {
	if !isSink {
		return nodeResult{}, false
	}
	// The output of a generic node gets its unit only when the edges are checked.
	if from.Kind == types.KindVariable {
		from = ctx.TypeMap[ctx.AST.Identifier()]
	}
	to := node.node.Outputs
	// The output of a channel write is its trigger, not the value.
	if node.node.Type == channelWriteType {
		to = node.node.Inputs
	}
	if len(to) == 0 || !types.WriteConverts(from.Unit, to[0].Type.Unit) {
		return nodeResult{}, false
	}
	// The analyzer types a sink that it checked. It checks no value of a function with
	// named outputs, which can be a difference of two temperatures.
	if _, checked := ctx.TypeMap[ctx.AST.Identifier()]; !checked &&
		types.TemperaturesDiffer(from.Unit, to[0].Type.Unit) {
		return nodeResult{}, false
	}
	return buildScaleNode(from, to[0].Type, kg), true
}

// readStepSource reads the source variable of a variable-to-variable step through a
// node in the step, so the step has an output to complete on.
func (p *flowChainProcessor) readStepSource() {
	t := p.prevNode.Outputs[0].Type
	read := newConstNode(
		p.kg.generate("read", ""),
		types.VarRef(t, p.prevOutput.Node),
		t,
		types.Zero(t),
	)
	p.edges = append(p.edges, ir.Edge{
		Source: p.prevOutput,
		Target: ir.Handle{Node: read.Key, Param: ir.DefaultInputParam},
		Kind:   ir.EdgeKindContinuous,
	})
	p.nodes = append(p.nodes, read)
	p.prevOutput = ir.Handle{Node: read.Key, Param: ir.DefaultOutputParam}
}

// consumeTransition records a transition and/or activation for a flow chain
// whose terminal token is `=> next`, `=> scope_name`, or a scope-valued
// identifier. The firing handle is the previous node's output.
func (p *flowChainProcessor) consumeTransition(
	intent transitionIntent,
	ast parser.IFlowNodeContext,
) bool {
	if p.prevNode == nil {
		p.ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
			ast, "transition target requires a source",
		))
		return false
	}
	if len(p.prevNode.Outputs) == 0 {
		p.ctx.Diagnostics.Add(codes.FlowConnection.Atf(
			ast,
			"function '%s' has no output to drive a transition",
			p.prevNode.Type,
		))
		return false
	}
	if !checkEdge(p.ctx.Child(ast), p.prevNode.Outputs[0].Type, p.edgeKind()) {
		return false
	}
	// When a multi-channel expression drives a transition there is no IR
	// node to route the extra triggers into; the primary channel output
	// already carries the firing signal, so the extras are dropped.
	p.additionalTriggers = nil

	p.shell.applyTransitionIntent(p.prevOutput, p.edgeKind(), intent)
	p.transitionEmitted = true
	return true
}

func (p *flowChainProcessor) processRoutingTable(rt parser.IRoutingTableContext) bool {
	// SY-5483: a table with no node before it is an input table, which is unsupported.
	if p.prevNode == nil {
		p.ctx.Diagnostics.Add(codes.RoutingTable.Atf(
			p.ctx.AST,
			"input routing tables are not supported",
		))
		return false
	}
	newNodes, newEdges, bodyMembers, ok := analyzeOutputRoutingTable(
		p.ctx.Child(rt),
		*p.prevNode,
		p.kg,
		p.shell,
	)
	if !ok {
		return false
	}
	p.nodes = append(p.nodes, newNodes...)
	p.edges = append(p.edges, newEdges...)
	p.bodyMembers = append(p.bodyMembers, bodyMembers...)
	p.prevNode = nil
	// Routing entries dispatch via their own transitions/activations; suppress
	// the enclosing sequence's auto-advance so it does not double-fire.
	p.transitionEmitted = true
	return true
}

// analyzeFlow processes a single flow statement. In addition to the IR nodes
// and edges it produced, it reports whether the flow chain terminated in an
// explicit transition target (`=> next`, `=> name`, or a scope-valued
// identifier). Callers that auto-wire a terminal transition for the flow
// step should suppress that auto-wire when transitionEmitted is true, since
// the explicit transition already covers (and may target a different frame
// than) the auto-wire would.
func analyzeFlow(
	ctx acontext.Context[parser.IFlowStatementContext],
	kg *keyGenerator,
	shell *shellBuilder,
) (nodes []ir.Node, edges []ir.Edge, bodyMembers []ir.Member, transitionEmitted, ok bool) {
	p := newFlowChainProcessor(ctx, kg, shell)
	for i, child := range ctx.AST.GetChildren() {
		switch c := child.(type) {
		case parser.IFlowNodeContext:
			if !p.processFlowNode(c) {
				return nil, nil, nil, false, false
			}
		case parser.IFlowOperatorContext:
			p.lastOpIndex = i
		case parser.IRoutingTableContext:
			if !p.processRoutingTable(c) {
				return nil, nil, nil, false, false
			}
		}
	}
	if len(p.edges) < 1 && !p.transitionEmitted {
		ctx.Diagnostics.Add(diagnostics.Errorf(
			ctx.AST,
			"flow statement requires at least two nodes",
		))
		return nil, nil, nil, false, false
	}
	for _, n := range p.nodes {
		shell.sources[n.Key] = ctx.AST
	}
	return p.nodes, p.edges, p.bodyMembers, p.transitionEmitted, true
}

func extractInputValues(
	ctx acontext.Context[parser.IInputValuesContext],
	input types.Params,
	node ir.Node,
	fnSym *symbol.Symbol,
	kg *keyGenerator,
	shell *shellBuilder,
) (types.Params, []ir.Node, bool) {
	if ctx.AST == nil {
		return input, nil, true
	}
	p := inputParser{ctx: ctx, node: &node, fnSym: fnSym, kg: kg, shell: shell}
	ok := true
	if named := ctx.AST.NamedInputValues(); named != nil {
		ok = p.parseNamed(named, input)
	} else if anon := ctx.AST.AnonymousInputValues(); anon != nil {
		ok = p.parseAnonymous(anon, input)
	}
	if !ok {
		return nil, nil, false
	}
	return input, p.args, true
}

type inputParser struct {
	ctx   acontext.Context[parser.IInputValuesContext]
	node  *ir.Node
	fnSym *symbol.Symbol
	kg    *keyGenerator
	shell *shellBuilder
	// args holds the nodes lowered from non-literal input expressions.
	args []ir.Node
}

func (p *inputParser) parseNamed(
	named parser.INamedInputValuesContext,
	input types.Params,
) bool {
	for _, cv := range named.AllNamedInputValue() {
		expr := cv.Expression()
		if expr == nil {
			continue
		}
		key := cv.IDENTIFIER().GetText()
		if param, _ := p.fnSym.Type.Inputs.Get(
			key,
		); param.Type.Kind == types.KindStruct {
			if !p.parseStruct(expr, param, input) {
				return false
			}
			continue
		}
		idx := input.GetIndex(key)
		value, typ, ok := p.parse(expr, input[idx].Type, key)
		if !ok {
			return false
		}
		input[idx].Value = value
		input[idx].Type = typ
	}
	return true
}

// parseStruct parses expr, the argument for param, into the input of each field.
func (p *inputParser) parseStruct(
	expr parser.IExpressionContext,
	param types.Param,
	input types.Params,
) bool {
	var (
		holder = structs.Holder(p.ctx, expr)
		values = make(map[string]parser.IExpressionContext)
	)
	if value := parser.StructValueOf(expr); value != nil {
		for _, v := range value.AllStructFieldValue() {
			values[v.IDENTIFIER().GetText()] = v.Expression()
		}
	}
	for _, f := range param.Type.Inputs {
		var (
			name  = symbol.FieldName(param.Name, f.Name)
			idx   = input.GetIndex(name)
			value any
			typ   types.Type
			ok    bool
		)
		if fieldExpr, given := values[f.Name]; given {
			value, typ, ok = p.parse(fieldExpr, input[idx].Type, name)
		} else if holder != nil && holder.Field(f.Name) != nil {
			value, typ, ok = p.parseField(
				expr, holder.Field(f.Name), input[idx].Type, name,
			)
		}
		if !ok {
			return false
		}
		input[idx].Value, input[idx].Type = value, typ
	}
	return true
}

// parseField parses the input paramName that takes sym, a field of a struct.
func (p *inputParser) parseField(
	expr parser.IExpressionContext,
	sym *symbol.Symbol,
	paramType types.Type,
	paramName string,
) (any, types.Type, bool) {
	if paramType.Kind == types.KindChan {
		return p.parseChannelSymbol(expr, sym, paramType, paramName)
	}
	value, typ, ok, done := p.parseSymbol(expr, sym, paramType)
	if !done {
		p.ctx.Diagnostics.Add(codes.NotConstant.Atf(
			expr, "input value for '%s' is not fixed at compile time", paramName,
		))
	}
	return value, typ, ok && done
}

func (p *inputParser) parseAnonymous(
	anon parser.IAnonymousInputValuesContext,
	input types.Params,
) bool {
	exprs := anon.AllExpression()
	pos := 0
	for _, param := range p.fnSym.Type.Inputs {
		if param.Name == p.fnSym.Trigger.Target {
			continue
		}
		if pos >= len(exprs) {
			break
		}
		expr := exprs[pos]
		pos++
		if param.Type.Kind == types.KindStruct {
			if !p.parseStruct(expr, param, input) {
				return false
			}
			continue
		}
		i := input.GetIndex(param.Name)
		value, typ, ok := p.parse(expr, input[i].Type, input[i].Name)
		if !ok {
			return false
		}
		input[i].Value = value
		input[i].Type = typ
	}
	return true
}

func (p *inputParser) parse(
	expr parser.IExpressionContext,
	paramType types.Type,
	paramName string,
) (any, types.Type, bool) {
	if paramType.Kind == types.KindChan {
		return p.parseChannel(expr, paramType, paramName)
	}
	// Top-level literal variables cannot be reassigned, so they inline; so
	// does any literal variable with no write sites in the source. Any
	// other value variable stamps a var ref to its node instead.
	if n := parser.ExpressionName(expr); n.Head != "" {
		if value, typ, ok, done := p.parseName(expr, n, paramType); done {
			return value, typ, ok
		}
	}
	if value, ok := p.ctx.FloatConstant(expr); ok {
		return types.EncodeFloat(value), paramType, true
	}
	// Any other expression becomes a node that fires with the call and is
	// sampled through a var ref, so its value is the one at fire time.
	if !literal.IsConstant(expr) {
		res, ok := analyzeExpression(p.ctx.Child(expr), p.kg, p.shell, true)
		if !ok {
			return nil, paramType, false
		}
		p.args = append(p.args, res.node)
		t := res.node.Outputs[0].Type
		return types.Zero(t), types.VarRef(t, res.node.Key), true
	}
	parsedValue, err := literal.ParseConst(expr, paramType)
	if err != nil {
		p.ctx.Diagnostics.Add(diagnostics.Error(err, expr))
		return nil, paramType, false
	}
	return parsedValue.Value, paramType, true
}

// parseName parses an input expression that names a symbol. done is false when
// the expression falls through to the other input forms.
func (p *inputParser) parseName(
	expr parser.IExpressionContext,
	n parser.Name,
	paramType types.Type,
) (value any, typ types.Type, ok, done bool) {
	sym, err := p.ctx.Scope.ResolveName(p.ctx, n)
	if err != nil {
		return nil, paramType, false, false
	}
	return p.parseSymbol(expr, sym, paramType)
}

// parseSymbol parses an input that takes the value of sym, if a known form fits.
func (p *inputParser) parseSymbol(
	expr parser.IExpressionContext,
	sym *symbol.Symbol,
	paramType types.Type,
) (value any, typ types.Type, ok, done bool) {
	if arg, bound := p.shell.args[sym]; bound && sym.Type.Kind != types.KindChan {
		value, ok = p.convertArgument(expr, sym, arg.value, paramType)
		return value, paramType, ok, true
	}
	// A node holds a variable that can change, and a parameter bound to one.
	rn := p.shell.varNodes[sym].readNode(sym)
	if rn != nil || (sym.IsLiteral() && !sym.Reassigned && sym.DefaultValue != nil) {
		value, typ, ok = p.parseVariable(expr, sym, rn, paramType)
		return value, typ, ok, true
	}
	return nil, paramType, false, false
}

// parseVariable parses an input that reads the variable sym, in the unit of the
// input. rn is the node that holds the variable, or nil for a variable that inlines.
func (p *inputParser) parseVariable(
	expr parser.IExpressionContext,
	sym *symbol.Symbol,
	rn *ir.Node,
	paramType types.Type,
) (any, types.Type, bool) {
	t, value := sym.Type.UnwrapChan(), varValue(sym)
	convertible := types.WriteConverts(t.Unit, paramType.Unit)
	check, truncated := convertible && rn != nil, false
	_, nonFinite := sym.DefaultValue.(string)
	if convertible && sym.DefaultValue != nil && !nonFinite {
		parsed, err := literal.Convert(
			sym.DefaultValue, t.Unit, paramType,
		)
		if err != nil {
			p.ctx.Diagnostics.Add(diagnostics.Error(err, expr))
			return nil, paramType, false
		}
		value, truncated = parsed.Value, parsed.Truncated
	}
	if check || truncated {
		expression.CheckUnits(p.ctx, expression.Write{
			AST: expr, Value: expr, Source: sym.Type, Target: paramType,
			RoundsToZero: truncated,
		})
	}
	if rn == nil {
		return value, paramType, true
	}
	ref := types.VarRef(t, rn.Key)
	if !convertible {
		return value, ref, true
	}
	// A native node converts the register when it reads it. Any other node reads a
	// scale node that fires with the call.
	if p.fnSym.Exec != symbol.ExecFlow {
		scale := buildScaleNode(ref, paramType, p.kg)
		p.args = append(p.args, scale.node)
		return value, types.VarRef(paramType, scale.node.Key), true
	}
	ref.Unit = paramType.Unit
	return value, ref, true
}

// convertArgument returns the value bound to the parameter sym in the unit of
// paramType.
func (p *inputParser) convertArgument(
	expr parser.IExpressionContext,
	sym *symbol.Symbol,
	value any,
	paramType types.Type,
) (any, bool) {
	// A value that is not finite is text, the same in each unit.
	_, nonFinite := value.(string)
	if value == nil || nonFinite ||
		!types.WriteConverts(sym.Type.Unit, paramType.Unit) {
		return value, true
	}
	parsed, err := literal.Convert(
		value, sym.Type.Unit, paramType,
	)
	if err != nil {
		p.ctx.Diagnostics.Add(diagnostics.Error(err, expr))
		return nil, false
	}
	// The stage body warns about an integer that the parameter truncates.
	if parsed.Truncated && types.UnitsReciprocal(sym.Type.Unit, paramType.Unit) {
		expression.CheckUnits(p.ctx, expression.Write{
			AST: expr, Source: sym.Type, Target: paramType, RoundsToZero: true,
		})
	}
	return parsed.Value, true
}

func (p *inputParser) parseChannel(
	expr parser.IExpressionContext,
	paramType types.Type,
	paramName string,
) (any, types.Type, bool) {
	sym, err := p.ctx.Scope.ResolveName(p.ctx, parser.ExpressionName(expr))
	if err != nil {
		p.ctx.Diagnostics.Add(diagnostics.Error(err, expr))
		return nil, paramType, false
	}
	return p.parseChannelSymbol(expr, sym, paramType, paramName)
}

// parseChannelSymbol parses the channel input paramName that takes the channel of sym.
func (p *inputParser) parseChannelSymbol(
	expr parser.IExpressionContext,
	sym *symbol.Symbol,
	paramType types.Type,
	paramName string,
) (any, types.Type, bool) {
	if isExprReadVar(sym) {
		p.ctx.Diagnostics.Add(codes.ChannelExpected.Atf(
			expr,
			"input value for '%s' must be a channel",
			paramName,
		))
		return nil, paramType, false
	}
	if err := paramType.ChanDirection.CheckCompatibility(
		sym.Type.ChanDirection,
	); err != nil {
		p.ctx.Diagnostics.Add(codes.ReadOnlyWrite.Wrap(err, expr))
		return nil, paramType, false
	}
	// Top-level channel aliases cannot be rebound, so they collapse into
	// their declared channel; so does any alias with no rebind sites in
	// the source. Any other alias reads its register's live key instead.
	if e := p.shell.varNodes[sym]; e.register != nil && sym.IsValueVariable() &&
		sym.Type.Kind == types.KindChan {
		p.bindAliasRegister(sym, e.register, paramName)
		p.shell.indirect.Add(p.node.Key)
		return nil, paramType, true
	}
	key, name := p.shell.channelKey(sym), p.shell.channelName(sym)
	symbol.ResolveInputChannel(&p.node.Channels, p.fnSym, paramName, key, name)
	if _, writes := p.node.Channels.Write[key]; writes &&
		!atypes.CheckWritable(p.ctx.Child(expr), sym) {
		return nil, paramType, false
	}
	p.shell.addArgNode(sym, p.node.Key)
	p.shell.addIndirect(sym, p.node.Key)
	return key, paramType, true
}

// bindAliasRegister feeds the live key of a channel alias into the paramName input
// from the alias's register.
func (p *inputParser) bindAliasRegister(
	sym *symbol.Symbol,
	register *ir.Node,
	paramName string,
) {
	p.shell.edges = append(p.shell.edges, ir.Edge{
		Source: ir.Handle{Node: register.Key, Param: ir.DefaultOutputParam},
		Target: ir.Handle{Node: p.node.Key, Param: paramName},
		Kind:   ir.EdgeKindContinuous,
	})
	channels, bound := &p.node.Channels, p.shell.channelKey(sym)
	symbol.ResolveInputChannel(channels, p.fnSym, paramName, bound, sym.Name)
	for key, name := range sym.Channels.Read {
		symbol.ResolveInputChannel(channels, p.fnSym, paramName, key, name)
	}
	for key, name := range sym.Channels.Write {
		symbol.ResolveInputChannel(channels, p.fnSym, paramName, key, name)
	}
}

// collectSynthByAST returns a map from each anonymous-body declaration in the tree
// rooted at root to its synth scope, keyed by the declaration's parser node.
func collectSynthByAST(root *symbol.Symbol) map[antlr.ParserRuleContext]*symbol.Symbol {
	m := map[antlr.ParserRuleContext]*symbol.Symbol{}
	var walk func(s *symbol.Symbol)
	walk = func(s *symbol.Symbol) {
		for _, child := range s.Children() {
			if child.AST != nil && strings.HasPrefix(child.Name, ir.AnonymousPrefix) {
				m[child.AST] = child
			}
			walk(child)
		}
	}
	walk(root)
	return m
}

// flowOperatorEdgeKind maps a flow operator to its edge kind:
// `=>` conditional, `->` continuous.
func flowOperatorEdgeKind(op parser.IFlowOperatorContext) ir.EdgeKind {
	if op != nil && op.TRANSITION() != nil {
		return ir.EdgeKindConditional
	}
	return ir.EdgeKindContinuous
}

// routingEntryEdgeKinds returns the edge kind feeding each flow node, aligned to
// entry.AllFlowNode() (`=>` conditional, `->` continuous).
func routingEntryEdgeKinds(entry parser.IRoutingEntryContext) []ir.EdgeKind {
	kinds := make([]ir.EdgeKind, len(entry.AllFlowNode()))
	kinds[0] = ir.EdgeKindContinuous
	for i, op := range entry.AllFlowOperator() {
		kinds[i+1] = flowOperatorEdgeKind(op)
	}
	return kinds
}

func analyzeOutputRoutingTable(
	ctx acontext.Context[parser.IRoutingTableContext],
	sourceNode ir.Node,
	kg *keyGenerator,
	shell *shellBuilder,
) ([]ir.Node, []ir.Edge, []ir.Member, bool) {
	var (
		nodes       []ir.Node
		edges       []ir.Edge
		bodyMembers []ir.Member
	)
	for _, entry := range ctx.AST.AllRoutingEntry() {
		n, e, m, ok := analyzeOutputRoutingEntry(
			ctx.Child(entry), sourceNode, kg, shell,
		)
		if !ok {
			return nil, nil, nil, false
		}
		nodes = append(nodes, n...)
		edges = append(edges, e...)
		bodyMembers = append(bodyMembers, m...)
	}
	return nodes, edges, bodyMembers, true
}

// analyzeOutputRoutingEntry lowers the chain that one entry of a routing table feeds
// from the output of sourceNode that the entry names.
func analyzeOutputRoutingEntry(
	ctx acontext.Context[parser.IRoutingEntryContext],
	sourceNode ir.Node,
	kg *keyGenerator,
	shell *shellBuilder,
) ([]ir.Node, []ir.Edge, []ir.Member, bool) {
	outputName := ctx.AST.RoutingKey().GetText()
	routed, ok := sourceNode.Outputs.Get(outputName)
	if !ok {
		ctx.Diagnostics.Add(codes.RoutingName.Atf(
			ctx.AST,
			"node '%s' does not have output '%s'",
			sourceNode.Key,
			outputName,
		))
		return nil, nil, nil, false
	}

	flowNodes := ctx.AST.AllFlowNode()
	if len(flowNodes) == 0 {
		return nil, nil, nil, true
	}
	var (
		edgeKinds = routingEntryEdgeKinds(ctx.AST)
		chain     = routeChain{
			output:     ir.Handle{Node: sourceNode.Key, Param: outputName},
			outputType: routed.Type,
		}
	)
	for i, flowNode := range flowNodes {
		isLast := i == len(flowNodes)-1
		isSink := isLast && flowNode.Identifier() != nil

		result, ok := analyzeFlowNode(ctx.Child(flowNode), kg, shell, false, isSink)
		if !ok {
			return nil, nil, nil, false
		}

		if result.bodyScope != nil {
			chain.members = append(chain.members, ir.Member{Scope: result.bodyScope})
		}

		if result.transition != nil {
			kind := startEdgeKind(ctx.AST, edgeKinds[i])
			if !checkEdge(ctx.Child(flowNode), chain.outputType, kind) {
				return nil, nil, nil, false
			}
			shell.applyTransitionIntent(chain.output, kind, *result.transition)
			continue
		}

		if isLast && !retargetRoute(ctx, &result.node) {
			return nil, nil, nil, false
		}
		if !checkEdge(ctx.Child(flowNode), chain.outputType, edgeKinds[i]) {
			return nil, nil, nil, false
		}
		chain.add(ctx.Child(flowNode), result.node, isSink, edgeKinds[i], kg)
	}
	return chain.nodes, chain.edges, chain.members, true
}

// routeChain is the chain that one entry of an output routing table feeds.
type routeChain struct {
	nodes   []ir.Node
	edges   []ir.Edge
	members []ir.Member
	// output is the output that feeds the next node, of type outputType.
	output     ir.Handle
	outputType types.Type
}

// add wires the output of c to node over an edge of kind, through a node that converts
// its value when node is a sink in another unit, and makes node the end of c.
func (c *routeChain) add(
	ctx acontext.Context[parser.IFlowNodeContext],
	node nodeResult,
	isSink bool,
	kind ir.EdgeKind,
	kg *keyGenerator,
) {
	takeSeries(c.outputType, node)
	if scale, ok := sinkScale(ctx, c.outputType, node, isSink, kg); ok {
		c.connect(scale.input, kind)
		c.nodes = append(c.nodes, scale.node)
		c.output = scale.output
	}
	c.connect(node.input, kind)
	for _, arg := range node.args {
		c.connect(ir.Handle{Node: arg.Key, Param: ir.DefaultInputParam}, kind)
		c.nodes = append(c.nodes, arg)
	}
	if len(node.node.Outputs) > 0 {
		c.output, c.outputType = node.output, node.node.Outputs[0].Type
	}
	if node.node.Key != "" {
		c.nodes = append(c.nodes, node.node)
	}
}

// connect adds an edge of kind from the output of c to target.
func (c *routeChain) connect(target ir.Handle, kind ir.EdgeKind) {
	c.edges = append(c.edges, ir.Edge{Source: c.output, Target: target, Kind: kind})
}

// startEdgeKind returns the kind of the edge that starts the target of a node of entry,
// which op feeds. A bare stage, sequence, or next starts only on a true value.
func startEdgeKind(entry parser.IRoutingEntryContext, op ir.EdgeKind) ir.EdgeKind {
	nodes := entry.AllFlowNode()
	if len(nodes) == 1 && (nodes[0].Identifier() != nil ||
		nodes[0].Function() != nil || nodes[0].NEXT() != nil) {
		return ir.EdgeKindConditional
	}
	return op
}

// retargetRoute makes the input of node the one that the routing entry of ctx names, if
// any. It reports false when node has no such input.
func retargetRoute(
	ctx acontext.Context[parser.IRoutingEntryContext],
	node *nodeResult,
) bool {
	if ctx.AST.IDENTIFIER() == nil {
		return true
	}
	param := ctx.AST.IDENTIFIER().GetText()
	if !node.node.Inputs.Has(param) {
		ctx.Diagnostics.Add(codes.RoutingName.Atf(
			ctx.AST,
			"node '%s' does not have input '%s'",
			node.node.Key,
			param,
		))
		return false
	}
	node.input.Param = param
	return true
}

// stepInfo collects metadata about a step for computing member keys.
type stepInfo struct {
	key  string
	item parser.IBodyItemContext
	// named is true when the source declares the step by name.
	named bool
	// variable is the variable that item declares with the copy that is the step.
	variable *symbol.Symbol
}

// collectStepKeys pre-scans a sequence's items to compute their member keys.
// Named stages and nested sequences keep their source-level name; anonymous
// flow and single-invocation steps receive a synthesized "step_N" key, or a new key
// from kg when a sibling has the name step_N. The step of a variable gets its key
// later.
func collectStepKeys(
	items []parser.IBodyItemContext,
	kg *keyGenerator,
	stepVariable func(parser.IBodyItemContext) *symbol.Symbol,
) []stepInfo {
	var (
		steps = make([]stepInfo, 0, len(items))
		names = make(set.Set[string], len(items))
	)
	for _, item := range items {
		if name := stepName(item); name != "" {
			names.Add(name)
		}
	}
	for i, item := range items {
		if item.VariableDeclaration() != nil {
			if variable := stepVariable(item); variable != nil {
				steps = append(steps, stepInfo{item: item, variable: variable})
			}
			continue
		}
		key := stepName(item)
		named := key != ""
		if !named {
			key = fmt.Sprintf("step_%d", i)
			// A declared name has no "$", so the key cannot match one. The key
			// generator keeps it apart from the key of the copy of a variable.
			if names.Contains(key) {
				key = kg.generate("$step", "")
			}
		}
		steps = append(steps, stepInfo{key: key, item: item, named: named})
	}
	return steps
}

// stepVariable returns the variable that item declares with a copy of its own, or nil.
func stepVariable[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	item parser.IBodyItemContext,
) *symbol.Symbol {
	decl := item.VariableDeclaration()
	if decl == nil || decl.LocalVariable() == nil {
		return nil
	}
	sym, err := ctx.Scope.GetChildByParserRule(decl.LocalVariable())
	if err != nil || !sym.NamesBodyCopy() || sym.Origin != nil {
		return nil
	}
	return sym
}

// stepName returns the name of the stage or sequence that item declares, or "".
func stepName(item parser.IBodyItemContext) string {
	if decl := parser.DeclarationOf(item); decl != nil && decl.IDENTIFIER() != nil {
		return decl.IDENTIFIER().GetText()
	}
	return ""
}

// flowScope wraps a set of flow-step nodes into a parallel+gated scope whose
// single stratum contains them in source order. The stratifier will later
// re-layer this stratum; for now all members sit in stratum 0.
func flowScope(key string, nodes []ir.Node) ir.Scope {
	scope := ir.Scope{
		Key:      key,
		Mode:     ir.ScopeModeParallel,
		Liveness: ir.LivenessGated,
	}
	if len(nodes) == 0 {
		return scope
	}
	members := make(ir.Members, 0, len(nodes))
	for _, n := range nodes {
		members = append(members, ir.Member{NodeKey: new(n.Key)})
	}
	scope.Strata = []ir.Members{members}
	return scope
}

// addBodyMembers appends anonymous-body scope members to scope's stratum 0,
// creating the stratum when the scope has none yet.
func addBodyMembers(scope *ir.Scope, members []ir.Member) {
	if len(members) == 0 {
		return
	}
	if len(scope.Strata) == 0 {
		scope.Strata = []ir.Members{members}
		return
	}
	scope.Strata[0] = append(scope.Strata[0], members...)
}

// autoWireTransition advances past a step, or completes a terminal one, when its last
// node emits a value that passes kind, or runs with no outputs.
func autoWireTransition(
	shell *shellBuilder,
	lastNode ir.Node,
	nextMemberKey string,
	kind ir.EdgeKind,
) {
	on := ir.Handle{Node: lastNode.Key, Param: ir.DoneParam}
	if len(lastNode.Outputs) > 0 {
		on.Param = firstOutputParam(lastNode.Outputs)
	} else {
		kind = ir.EdgeKindContinuous
	}
	if nextMemberKey == "" {
		shell.addCompletion(on, kind)
		return
	}
	shell.addTransition(ir.Transition{
		On:     on,
		Kind:   kind,
		Target: ir.Target{Variant: ir.StepTarget{Key: nextMemberKey}},
	})
}

// lowerDeclaration lowers the stage or sequence that ctx declares, in place.
func lowerDeclaration[T identifierAST](
	ctx acontext.Context[T],
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Scope, []ir.Node, []ir.Edge, bool) {
	body, ok := resolveDeclScope(ctx)
	if !ok {
		return ir.Scope{}, nil, nil, false
	}
	return lowerBody(ctx, body, parser.InSequence(ctx.AST), kg, shell)
}

// lowerSequence lowers a sequence declaration to a sequential scope. A sequence that
// is a step escalates its completion to enclosing frames.
func lowerSequence(
	ctx acontext.Context[parser.ISequenceDeclarationContext],
	seqScope *symbol.Symbol,
	step bool,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Scope, []ir.Node, []ir.Edge, bool) {
	seqName := seqScope.QualifiedName()
	scope := ir.Scope{
		Key:      seqName,
		Mode:     ir.ScopeModeSequential,
		Liveness: ir.LivenessAlways,
	}
	if ctx.AST.IDENTIFIER() != nil {
		scope.Liveness = ir.LivenessGated
	}
	ctx = ctx.WithScope(seqScope)
	items := parser.BodyItems(ctx.AST.Body())
	steps := collectStepKeys(
		items,
		kg,
		func(item parser.IBodyItemContext) *symbol.Symbol {
			return stepVariable(ctx, item)
		},
	)
	frame := shell.pushSeq(seqName, steps)
	frame.body, frame.escalatesCompletion = seqScope, step
	defer shell.popSeq()
	defer shell.ownExits(nil)()
	defer shell.ownOuter(&frame.transitions)()

	// A line above a step can go to it, so the copy of each step gets its key first.
	keyStepCopies(steps, frame, kg, shell)
	// The copy of a call that is an argument is no step of its own, so no step is next.
	frame.activeIdx = len(steps)
	allNodes, ok := lowerSequenceVars(ctx, items, kg, shell)
	if !ok {
		return ir.Scope{}, nil, nil, false
	}
	copies, ok := lowerCallCopies(ctx, seqScope, frame, kg, shell)
	if !ok {
		return ir.Scope{}, nil, nil, false
	}
	if vm := scopeVarMembers(seqScope, shell); len(vm) > 0 {
		scope.Strata = []ir.Members{vm}
	}
	if len(steps) == 0 && len(copies) > 0 {
		// Only a go to starts a copy, so the sequence starts at a step that is empty.
		scope.Steps = ir.Members{{Scope: new(flowScope(kg.generate("step", ""), nil))}}
	}

	members, nodes, edges, ok := lowerSteps(ctx, steps, frame, kg, shell)
	if !ok {
		return ir.Scope{}, nil, nil, false
	}
	scope.Steps = append(scope.Steps, members...)
	scope.Steps = append(scope.Steps, copies...)
	scope.Transitions = frame.transitions
	scope.Activations = shell.frameStarts(frame)
	return scope, append(allNodes, nodes...), edges, true
}

// lowerSteps lowers steps in order. Each one is the active step of frame while it
// lowers.
func lowerSteps(
	ctx acontext.Context[parser.ISequenceDeclarationContext],
	steps []stepInfo,
	frame *seqFrame,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Members, []ir.Node, []ir.Edge, bool) {
	var (
		allMembers ir.Members
		allNodes   []ir.Node
		allEdges   []ir.Edge
	)
	for i, si := range steps {
		frame.activeIdx = i
		members, nodes, edges, ok := lowerStep(ctx, si, frame.nextMember(), kg, shell)
		if !ok {
			return nil, nil, nil, false
		}
		allMembers = append(allMembers, members...)
		allNodes = append(allNodes, nodes...)
		allEdges = append(allEdges, edges...)
	}
	return allMembers, allNodes, allEdges, true
}

// keyStepCopies gives a key to the copy that frame makes of each step that a variable
// declares.
func keyStepCopies(
	steps []stepInfo,
	frame *seqFrame,
	kg *keyGenerator,
	shell *shellBuilder,
) {
	for i, s := range steps {
		if s.variable == nil {
			continue
		}
		key := variableCopyKey(s.variable, kg)
		shell.varNodes[s.variable] = varEntry{key: key, frame: frame}
		steps[i].key, frame.memberKeys[i] = key, key
	}
}

// lowerSequenceVars lowers the declarations of items that are no step, and returns the
// nodes that set their first values.
func lowerSequenceVars(
	ctx acontext.Context[parser.ISequenceDeclarationContext],
	items []parser.IBodyItemContext,
	kg *keyGenerator,
	shell *shellBuilder,
) ([]ir.Node, bool) {
	var inits []ir.Node
	for _, item := range items {
		decl := item.VariableDeclaration()
		if decl == nil || stepVariable(ctx, item) != nil {
			continue
		}
		e, ok := lowerVarDecl(ctx.Child(decl), kg, shell)
		if !ok {
			return nil, false
		}
		if e.init != nil {
			inits = append(inits, *e.init)
		}
	}
	return inits, true
}

// lowerStep lowers the step si of a sequence, which the step keyed nextKey follows.
func lowerStep(
	ctx acontext.Context[parser.ISequenceDeclarationContext],
	si stepInfo,
	nextKey string,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Members, []ir.Node, []ir.Edge, bool) {
	if decl := parser.DeclarationOf(si.item); decl != nil {
		scope, nodes, edges, ok := lowerDeclaration(ctx.Child(decl), kg, shell)
		if !ok {
			return nil, nil, nil, false
		}
		// An anonymous step takes the key that the steps before it address.
		if decl.IDENTIFIER() == nil {
			scope.Key = si.key
		}
		return ir.Members{{Scope: &scope}}, nodes, edges, true
	}
	if si.variable != nil {
		decl := si.item.VariableDeclaration()
		e, ok := lowerCopy(
			ctx.Child(decl), si.variable, decl, shell.top(), kg, shell,
			func() (map[*symbol.Symbol]argument, bool) {
				return bindDeclared(ctx, si.variable, kg, shell)
			},
		)
		return ir.Members{{Scope: e.scope}}, nil, nil, ok
	}
	if scope, ok := lowerCall(ctx, si.item, kg, shell); scope != nil {
		scope.Key = si.key
		shell.places[scope] = si.item.GetStart().GetLine()
		return ir.Members{{Scope: scope}}, nil, nil, ok
	}
	return lowerLeafStep(ctx, si, nextKey, kg, shell)
}

// lowerLeafStep lowers a flow, assignment, or call step and wires its way out.
func lowerLeafStep(
	ctx acontext.Context[parser.ISequenceDeclarationContext],
	si stepInfo,
	nextKey string,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Members, []ir.Node, []ir.Edge, bool) {
	if flowStmt := si.item.FlowStatement(); flowStmt != nil {
		return lowerFlowStep(ctx.Child(flowStmt), si.key, nextKey, kg, shell)
	}
	if assign := si.item.Assignment(); assign != nil {
		aNodes, aEdges, ok := lowerAssignment(ctx.Child(assign), kg, shell)
		if !ok {
			return nil, nil, nil, false
		}
		child := flowScope(si.key, aNodes)
		if len(aNodes) > 0 {
			autoWireTransition(
				shell, aNodes[len(aNodes)-1], nextKey, ir.EdgeKindContinuous,
			)
		}
		return ir.Members{{Scope: &child}}, aNodes, aEdges, true
	}
	if single := si.item.SingleInvocation(); single != nil {
		nodes, ok := analyzeSingleInvocation(ctx.Child(single), kg, shell)
		if !ok {
			return nil, nil, nil, false
		}
		last := nodes[len(nodes)-1]
		if !checkStepEnd(ctx.Child(single), last, ir.EdgeKindConditional) {
			return nil, nil, nil, false
		}
		child := flowScope(si.key, nodes)
		autoWireTransition(shell, last, nextKey, ir.EdgeKindConditional)
		return ir.Members{{Scope: &child}}, nodes, nil, true
	}
	return nil, nil, nil, true
}

// lowerFlowStep lowers the flow in ctx as the step key and wires its end to the step
// nextKey, unless the flow has its own transition.
func lowerFlowStep(
	ctx acontext.Context[parser.IFlowStatementContext],
	key, nextKey string,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Members, []ir.Node, []ir.Edge, bool) {
	nodes, edges, bodyMembers, transitionEmitted, ok := analyzeFlow(ctx, kg, shell)
	if !ok {
		return nil, nil, nil, false
	}
	child := flowScope(key, nodes)
	addBodyMembers(&child, bodyMembers)
	// An explicit `=> X` can target an outer frame. An auto-wire next to it makes the
	// inner frame clear the mark of the firing node before the outer frame sees it, so
	// the jump never fires.
	if !transitionEmitted && len(nodes) > 0 {
		kind := ir.EdgeKindConditional
		flowNodes := ctx.AST.AllFlowNode()
		if flowNodes[len(flowNodes)-1].Identifier() != nil {
			ops := ctx.AST.AllFlowOperator()
			kind = flowOperatorEdgeKind(ops[len(ops)-1])
		}
		if !checkStepEnd(ctx, nodes[len(nodes)-1], kind) {
			return nil, nil, nil, false
		}
		autoWireTransition(shell, nodes[len(nodes)-1], nextKey, kind)
	}
	return ir.Members{{Scope: &child}}, nodes, edges, true
}

// lowerStage lowers a stage declaration to a parallel scope. A stage that is not a
// step holds the exits that `next` makes.
func lowerStage(
	ctx acontext.Context[parser.IStageDeclarationContext],
	stageScope *symbol.Symbol,
	step bool,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Scope, []ir.Node, []ir.Edge, bool) {
	liveness := ir.LivenessAlways
	if ctx.AST.IDENTIFIER() != nil {
		liveness = ir.LivenessGated
	}
	scope := ir.Scope{
		Key:      stageScope.QualifiedName(),
		Mode:     ir.ScopeModeParallel,
		Liveness: liveness,
	}
	var (
		nodes   []ir.Node
		edges   []ir.Edge
		members []ir.Member
	)

	var exits *[]ir.Transition
	if !step {
		exits = &scope.Transitions
	}
	defer shell.ownExits(exits)()
	defer shell.ownOuter(&scope.Transitions)()
	ctx = ctx.WithScope(stageScope)
	for _, item := range parser.BodyItems(ctx.AST.Body()) {
		itemMembers, itemNodes, itemEdges, ok := lowerStageItem(ctx, item, kg, shell)
		if !ok {
			return ir.Scope{}, nil, nil, false
		}
		members = append(members, itemMembers...)
		nodes = append(nodes, itemNodes...)
		edges = append(edges, itemEdges...)
	}

	members = append(scopeVarMembers(stageScope, shell), members...)
	if len(members) > 0 {
		scope.Strata = []ir.Members{members}
	}
	return scope, nodes, edges, true
}

// lowerStageItem lowers one item of a stage body to its members, nodes, and edges.
func lowerStageItem(
	ctx acontext.Context[parser.IStageDeclarationContext],
	item parser.IBodyItemContext,
	kg *keyGenerator,
	shell *shellBuilder,
) (ir.Members, []ir.Node, []ir.Edge, bool) {
	var members ir.Members
	if decl := item.VariableDeclaration(); decl != nil {
		e, ok := lowerVarDecl(ctx.Child(decl), kg, shell)
		if !ok || e.init == nil {
			return nil, nil, nil, ok
		}
		return nil, []ir.Node{*e.init}, nil, true
	}
	if flowStmt := item.FlowStatement(); flowStmt != nil {
		nodes, edges, bodyMembers, _, ok := analyzeFlow(
			ctx.Child(flowStmt),
			kg,
			shell,
		)
		if !ok {
			return nil, nil, nil, false
		}
		for _, n := range nodes {
			members = append(members, ir.Member{NodeKey: new(n.Key)})
		}
		return append(members, bodyMembers...), nodes, edges, true
	}
	if assign := item.Assignment(); assign != nil {
		aNodes, aEdges, ok := lowerAssignment(ctx.Child(assign), kg, shell)
		if !ok {
			return nil, nil, nil, false
		}
		for _, n := range aNodes {
			members = append(members, ir.Member{NodeKey: new(n.Key)})
		}
		return members, aNodes, aEdges, true
	}
	if scope, ok := lowerCall(ctx, item, kg, shell); scope != nil {
		// A body with no trigger runs while the stage that holds it runs.
		scope.Liveness = ir.LivenessAlways
		return ir.Members{{Scope: scope}}, nil, nil, ok
	}
	if single := item.SingleInvocation(); single != nil {
		nodes, ok := analyzeSingleInvocation(ctx.Child(single), kg, shell)
		if !ok {
			return nil, nil, nil, false
		}
		for _, n := range nodes {
			members = append(members, ir.Member{NodeKey: new(n.Key)})
		}
		return members, nodes, nil, true
	}
	if decl := parser.DeclarationOf(item); decl != nil {
		scope, nodes, edges, ok := lowerDeclaration(ctx.Child(decl), kg, shell)
		scope.Liveness = ir.LivenessAlways
		return ir.Members{{Scope: &scope}}, nodes, edges, ok
	}
	return nil, nil, nil, true
}

// analyzeSingleInvocation lowers a bare call or expression step, with its node last. A
// call fires on the implicit triggers of a flow head.
func analyzeSingleInvocation(
	ctx acontext.Context[parser.ISingleInvocationContext],
	kg *keyGenerator,
	shell *shellBuilder,
) ([]ir.Node, bool) {
	if fn := ctx.AST.Function(); fn != nil {
		triggers, ok := implicitTriggers(ctx, kg, shell, fn)
		if !ok {
			return nil, false
		}
		result, ok := analyzeFunctionNode(ctx.Child(fn), kg, shell, len(triggers) > 0)
		if !ok {
			return nil, false
		}
		// An implicit trigger activates the call and never feeds a declared trigger.
		targets := []ir.Handle{{Node: result.node.Key, Param: triggerParam}}
		for _, arg := range result.args {
			targets = append(targets, ir.Handle{
				Node:  arg.Key,
				Param: ir.DefaultInputParam,
			})
		}
		var nodes []ir.Node
		for _, t := range triggers {
			if t.node.Key != "" {
				nodes = append(nodes, t.node)
			}
			for _, target := range targets {
				shell.edges = append(shell.edges, ir.Edge{
					Source: t.output,
					Target: target,
					Kind:   ir.EdgeKindContinuous,
				})
			}
		}
		nodes = append(nodes, result.args...)
		nodes = append(nodes, result.node)
		for _, n := range nodes {
			shell.sources[n.Key] = ctx.AST
		}
		return nodes, true
	}
	if expr := ctx.AST.Expression(); expr != nil {
		result, ok := analyzeExpression(ctx.Child(expr), kg, shell, false)
		if !ok {
			return nil, false
		}
		return []ir.Node{result.node}, true
	}
	return nil, false
}
