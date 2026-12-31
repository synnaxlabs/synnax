// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package node

import (
	"fmt"
	"math"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type value struct {
	data telem.Series
	time telem.Series
	// rev is the program-wide revision at which this value was last written.
	// Zero means never written. Consumers compare it against what they last
	// consumed; ordering across values is the program's true write order.
	rev uint64
}

// ProgramState holds the output values of the nodes of an Arc program.
type ProgramState struct {
	ir      ir.IR
	outputs map[ir.Handle]*value
	// rev counts writes across every output in the program. Every cycle stamps
	// one timestamp, so the stamp cannot tell a consumer that a value is new;
	// this counter does.
	rev uint64
	// unitOverflow is set when the value of an input stopped at the bounds of its type
	// in the unit of the input.
	unitOverflow bool
}

// TakeUnitOverflow reports whether the value of an input stopped at the bounds of its
// type in the unit of the input since the last call.
func (s *ProgramState) TakeUnitOverflow() bool {
	overflowed := s.unitOverflow
	s.unitOverflow = false
	return overflowed
}

// New creates a state manager for the given program IR, with the storage of every node
// output. It fails when a node output has a type that holds no data type, such as the
// type of a flow over a bytes channel.
func New(inter ir.IR) (*ProgramState, error) {
	s := &ProgramState{
		ir:      inter,
		outputs: make(map[ir.Handle]*value),
	}
	for _, node := range inter.Nodes {
		for _, p := range node.Outputs {
			dt, ok := slotDataType(p.Type)
			if !ok {
				return nil, errors.Wrapf(
					validate.ErrValidation,
					"node %s output %s has type %s, which has no data type",
					node.Key,
					p.Name,
					p.Type,
				)
			}
			s.outputs[ir.Handle{Node: node.Key, Param: p.Name}] = &value{
				data: telem.Series{DataType: dt},
				time: telem.Series{DataType: telem.TimestampT},
			}
		}
	}
	return s, nil
}

// Node returns the State of the node at key, with its inputs bound to their sources.
func (s *ProgramState) Node(key string) *State {
	n := s.ir.Nodes.Get(key)
	nd := &State{
		params:       n.Inputs,
		inputs:       make([]input, 0, len(n.Inputs)),
		progRev:      &s.rev,
		unitOverflow: &s.unitOverflow,
	}
	for _, p := range n.Inputs {
		in := s.bindInput(key, p)
		nd.edgeFed = nd.edgeFed || !in.reference && !in.literal
		nd.inputs = append(nd.inputs, in)
	}
	// A node with no edge-fed data input never re-arms on its own; its trigger
	// edges register as gating-only entries so each fire re-runs it exactly once.
	// SY-4495: registering unconditionally would make multi-trigger nodes await
	// fresh values on every trigger before running.
	if !nd.edgeFed {
		s.appendTriggerInputs(nd, n)
	}
	for _, p := range n.Outputs {
		nd.outputs = append(nd.outputs, s.outputs[ir.Handle{Node: key, Param: p.Name}])
	}
	return nd
}

// bindInput returns the input p of the node at key, wired to its source.
func (s *ProgramState) bindInput(key string, p types.Param) input {
	target := ir.Handle{Node: key, Param: p.Name}
	edge, found := s.ir.Edges.FindByTarget(target)
	if p.Type.Kind == types.KindChan {
		// A channel input is a reference resolved by key in the host functions, not
		// a value stream. It carries no data series and never gates execution.
		return input{
			reference: true,
			source:    s.outputs[edge.Source],
			rearm:     s.rearmRule(key, edge.Source.Node),
		}
	}
	if p.Type.Kind == types.KindVarRef {
		// A var input names its variable's node in Type.Name. It binds that
		// node's output slot directly: no edge, never gates or wakes.
		src := ir.Handle{Node: p.Type.Name, Param: ir.DefaultOutputParam}
		return input{
			reference: true,
			computed:  !s.isVariable(src.Node),
			source:    s.outputs[src],
			rearm:     s.rearmRule(key, src.Node),
		}
	}
	if found {
		in := input{
			source: s.outputs[edge.Source],
			rearm:  s.rearmRule(key, edge.Source.Node),
			time:   telem.Series{DataType: telem.TimestampT},
		}
		in.data.DataType = in.source.data.DataType
		return in
	}
	dt, ok := slotDataType(p.Type)
	if !ok {
		panic("arc: type " + p.Type.String() + " has no data type")
	}
	configured := value{
		data: telem.NewSeriesFromAny(types.DecodeValue(p.Value, p.Type), dt),
		time: telem.NewSeriesV[telem.TimeStamp](0),
	}
	return input{
		literal: true,
		source:  &configured,
		taken:   configured,
		data:    configured.data,
		time:    configured.time,
	}
}

// appendTriggerInputs registers the edges into the node that feed no declared input
// as gating-only entries.
func (s *ProgramState) appendTriggerInputs(nd *State, n ir.Node) {
	// A node that feeds a register it reads by var ref is an entry one-shot:
	// its trigger entries latch on Reset, matching the edge-fed read latch.
	oneShot := s.writesVarRef(n)
	for _, e := range s.ir.Edges {
		if e.Target.Node != n.Key {
			continue
		}
		if _, ok := n.Inputs.Get(e.Target.Param); ok {
			continue
		}
		in := input{
			source: s.outputs[e.Source],
			rearm:  s.rearmRule(n.Key, e.Source.Node),
			time:   telem.Series{DataType: telem.TimestampT},
		}
		if oneShot {
			in.rearm = rearmOnReset
		}
		nd.inputs = append(nd.inputs, in)
		nd.edgeFed = true
	}
}

// rearmRule selects the rearm rule of an input of the node at key that source feeds.
// Register reads re-arm on fresh values; deref reads on post-entry values; self-write
// feeders on Reset only.
func (s *ProgramState) rearmRule(key, source string) rearmRule {
	if !s.isVariable(source) {
		return rearmAlways
	}
	srcNode := s.ir.Nodes.Get(source)
	if s.hasEdge(key, srcNode.Key) {
		return rearmOnReset
	}
	if len(srcNode.Inputs) > 0 && srcNode.Inputs[0].Value == nil {
		return rearmOnArrival
	}
	return rearmOnFresh
}

// isVariable reports whether the node at key holds a variable.
func (s *ProgramState) isVariable(key string) bool {
	n, found := s.ir.Nodes.Find(key)
	return found && (n.Type == "variable" || n.Type == "stateful_variable")
}

// writesVarRef reports whether the node feeds a variable it reads by var ref.
func (s *ProgramState) writesVarRef(n ir.Node) bool {
	for _, p := range n.Inputs {
		if p.Type.Kind == types.KindVarRef && s.hasEdge(n.Key, p.Type.Name) {
			return true
		}
	}
	return false
}

func (s *ProgramState) hasEdge(source, target string) bool {
	for _, e := range s.ir.Edges {
		if e.Source.Node == source && e.Target.Node == target {
			return true
		}
	}
	return false
}

// input is one input of a node: where its values come from, and what the node took.
type input struct {
	// source is the value that the input reads, or nil when nothing feeds it.
	source *value
	// reference marks a channel or variable reference. It carries no data series and
	// never gates execution.
	reference bool
	// computed marks a reference to a node that computes the argument of a call, not to
	// a variable.
	computed bool
	// literal marks an input fed by a configured value rather than an edge. A
	// configured value has no time of its own.
	literal bool
	// rearm selects when the input fires again after it is consumed.
	rearm rearmRule
	// taken is the value last taken from source.
	taken value
	// consumed is true once the node ran on taken.
	consumed bool
	// stale marks an input whose series an earlier run consumed. It holds only its
	// last sample until new data arrives.
	stale bool
	// data and time are the series that the last run read.
	data, time telem.Series
}

// pending reports whether the input holds data that the node has not consumed.
func (in *input) pending() bool {
	return !in.reference && in.source != nil && in.source.data.Len() > 0 &&
		(in.source.rev > in.taken.rev || !in.consumed)
}

// consume takes the current value of the source and marks it consumed.
func (in *input) consume() {
	in.taken, in.consumed = *in.source, true
}

// reset makes the input fire again on the value that its source holds now.
func (in *input) reset() {
	in.taken.rev, in.consumed = 0, false
}

// rearmRule selects when a consumed input re-arms and fires again.
type rearmRule uint8

const (
	// rearmAlways re-arms on scope Reset and on fresh data.
	rearmAlways rearmRule = iota
	// rearmOnFresh re-arms only on fresh data: reads fire on unseen values.
	rearmOnFresh
	// rearmOnReset re-arms only on scope Reset: self-writes fire once per entry.
	rearmOnReset
	// rearmOnArrival absorbs pending data on Reset: only post-entry values fire.
	rearmOnArrival
)

// State gives one node its inputs and outputs, and tracks which input values the node
// consumed.
type State struct {
	// inputs are the declared inputs in order, then the trigger edges that gate a node
	// with no edge-fed input.
	inputs []input
	// params are the declared inputs with their configured values.
	params types.Params
	// edgeFed is true when an edge feeds an input or gates the node. Reset leaves the
	// literals of such a node consumed, so only fresh edge data re-runs it.
	edgeFed bool
	outputs []*value
	// progRev points at the owning ProgramState's write counter.
	progRev *uint64
	// unitOverflow points at the flag of the owning ProgramState.
	unitOverflow *bool
}

// Emit publishes the value the node just wrote to the output at paramIndex:
// downstream readers see it as unconsumed, and the scheduler runs them. Every
// producer calls it once per write.
func (s *State) Emit(ctx Context, paramIndex int) {
	s.MarkFresh(paramIndex)
	ctx.MarkChanged(paramIndex)
}

// MarkFresh makes the output at paramIndex unconsumed for downstream readers
// without waking them. A cycle stamps one timestamp on everything it produces,
// so a reader cannot tell a new value from the one it already consumed; the
// revision this records is what tells it. Producers writing during Next call
// Emit instead; this is for a write on Reset, which has no running node for the
// scheduler to propagate from.
func (s *State) MarkFresh(paramIndex int) {
	*s.progRev++
	s.outputs[paramIndex].rev = *s.progRev
}

// Reset re-arms the node's inputs when its stage is (re)activated, so a node
// whose inputs are all literal-valued re-runs instead of staying consumed. An
// edge-fed input keeps what it consumed: re-arming one makes the node re-emit a
// value it already emitted, which duplicates writes downstream.
func (s *State) Reset(Context) {
	for i := range s.inputs {
		in := &s.inputs[i]
		switch in.rearm {
		case rearmOnFresh:
		case rearmOnArrival:
			s.absorbInput(i)
		case rearmAlways:
			if in.literal && !s.edgeFed {
				in.reset()
			}
		case rearmOnReset:
			in.reset()
		default:
			panic(fmt.Sprintf("unknown rearm rule %d", in.rearm))
		}
	}
}

// RefreshInputs performs temporal alignment of node inputs and returns whether
// the node should execute.
func (s *State) RefreshInputs() (recalculate bool) {
	hasDataInput, hasUnconsumed := false, false
	for i := range s.inputs {
		in := &s.inputs[i]
		if in.reference {
			continue
		}
		hasDataInput = true
		refreshed := in.source != nil && in.source.rev > in.taken.rev
		in.stale = !refreshed && in.consumed
		if refreshed {
			in.taken = *in.source
			in.consumed = in.consumed && in.rearm == rearmOnReset
		}
		if in.taken.data.Len() == 0 {
			return false
		}
		if !in.consumed {
			hasUnconsumed = true
		}
	}
	if !hasDataInput {
		return true
	}
	if !hasUnconsumed {
		return false
	}
	for i := range s.inputs {
		in := &s.inputs[i]
		if in.reference {
			continue
		}
		in.data, in.time = in.taken.data, in.taken.time
		if in.stale {
			if in.data.Len() > 1 {
				in.data = in.data.Last()
			}
			if in.time.Len() > 1 {
				in.time = in.time.Last()
			}
		}
		in.consumed = true
	}
	return true
}

// InputStale reports whether the input at paramIndex was consumed by an earlier run.
func (s *State) InputStale(paramIndex int) bool {
	return paramIndex >= 0 && paramIndex < len(s.inputs) && s.inputs[paramIndex].stale
}

// computedArguments returns the outputs of the nodes that compute the arguments of this
// node.
func (s *State) computedArguments() []*value {
	var arguments []*value
	for i := range s.inputs {
		if in := &s.inputs[i]; in.computed && in.source != nil {
			arguments = append(arguments, in.source)
		}
	}
	return arguments
}

// RefSourced reports whether the reference input at paramIndex is edge-fed.
func (s *State) RefSourced(paramIndex int) bool {
	return paramIndex >= 0 && paramIndex < len(s.inputs) &&
		s.inputs[paramIndex].reference && s.inputs[paramIndex].source != nil
}

// RefInput returns the current data of an edge-fed reference input, or an
// empty series when the input has no edge.
func (s *State) RefInput(paramIndex int) telem.Series {
	if !s.RefSourced(paramIndex) {
		return telem.Series{}
	}
	return s.inputs[paramIndex].source.data
}

// StringInput returns the named input's current value: the referenced
// variable's value when var-bound (its declared initial until first written),
// else the configured value.
func (s *State) StringInput(name string) string {
	i, err := s.ResolveInput(name)
	if err != nil {
		return ""
	}
	if ref := s.RefInput(i); ref.Len() > 0 {
		return string(ref.At(-1))
	}
	if v, ok := s.params[i].Value.(string); ok {
		return v
	}
	return ""
}

// NumericInput returns the named input's current value: the referenced
// variable's value when var-bound (its declared initial until first written),
// else the configured value.
func (s *State) NumericInput[T telem.NumericSample](name string) T {
	i, err := s.ResolveInput(name)
	if err != nil {
		return 0
	}
	p := s.params[i]
	if ref := s.RefInput(i); ref.Len() > 0 {
		v := ref.ValueAt[T](-1)
		if factor := types.InputPeriod(p.Type); factor != 0 {
			return periodInput(v, factor)
		}
		up, down := types.InputScale(p.Type)
		scaled, fits := scaleInput(v, up, down)
		if !fits {
			*s.unitOverflow = true
		}
		return scaled
	}
	if p.Value != nil {
		return telem.CastNumeric[T](types.DecodeValue(p.Value, p.Type))
	}
	return 0
}

// scaleInput multiplies v by up, or divides it by down. A whole factor keeps an integer
// exact. An integer that does not fit T stops at the bounds of T, and fits is false.
func scaleInput[T telem.NumericSample](v T, up, down float64) (scaled T, fits bool) {
	float := false
	switch any(v).(type) {
	case float32, float64:
		float = true
	}
	multiplier, divisor := T(up), T(down)
	exact := float64(multiplier) == up
	if exact {
		product := v * multiplier
		if float || product/multiplier == v {
			return product, true
		}
	} else if float64(divisor) == down {
		return v / divisor, true
	}
	product := float64(v) * up
	if float {
		return T(product), true
	}
	dt := telem.InferDataType[T]()
	data, fits := telem.AppendSaturated(nil, dt, product)
	return telem.Series{DataType: dt, Data: data}.ValueAt[T](0), fits && !exact
}

// periodInput returns the period of the rate v, which an integer rounds, or 0 for 0.
func periodInput[T telem.NumericSample](v T, factor float64) T {
	if v == 0 {
		return 0
	}
	period := factor / float64(v)
	switch any(v).(type) {
	case float32, float64:
		return T(period)
	}
	return T(math.RoundToEven(period))
}

// AbsorbInputs marks every data input consumed at its current source revision,
// so only writes after this call re-fire the node.
func (s *State) AbsorbInputs() {
	for i := range s.inputs {
		s.absorbInput(i)
	}
}

// absorbInput marks input i consumed at its current source revision.
func (s *State) absorbInput(i int) {
	if in := &s.inputs[i]; !in.reference && in.source != nil {
		in.consume()
	}
}

// ConsumeInput returns input i's unconsumed data and its stamps, marking them consumed.
// ok is false when input i is a reference or has no new data.
func (s *State) ConsumeInput(i int) (data, time telem.Series, ok bool) {
	if !s.InputFresh(i) {
		return telem.Series{}, telem.Series{}, false
	}
	in := &s.inputs[i]
	in.consume()
	return in.taken.data, in.taken.time, true
}

// InputFresh reports whether input i has unconsumed data, without consuming it.
func (s *State) InputFresh(i int) bool {
	return i >= 0 && i < len(s.inputs) && s.inputs[i].pending()
}

// LastChanged returns the series of the most-recently-changed input and marks every
// input consumed, so an older write never follows a newer one. ok is false when no
// input has new data.
func (s *State) LastChanged() (telem.Series, bool) {
	var best *input
	for i := range s.inputs {
		in := &s.inputs[i]
		if !in.pending() {
			continue
		}
		in.consume()
		if best == nil || in.taken.rev > best.taken.rev {
			best = in
		}
	}
	if best == nil {
		return telem.Series{}, false
	}
	return best.taken.data, true
}

// TimeSourceIdx returns the index of the input a node copies its output timestamps
// from, or -1 when no input has time and the node stamps the cycle instead. Among the
// inputs that have time it picks the longest, matching how nodes broadcast a shorter
// input up to a longer one.
func (s *State) TimeSourceIdx() int {
	best, bestLen := -1, int64(0)
	for i := range s.inputs {
		if !s.HasTime(i) {
			continue
		}
		if l := s.inputs[i].data.Len(); l > bestLen {
			best, bestLen = i, l
		}
	}
	return best
}

// HasTime reports whether the input at paramIndex holds upstream timestamps a node
// can copy. Literal and reference inputs never do: a configured value has no time.
func (s *State) HasTime(paramIndex int) bool {
	in := &s.inputs[paramIndex]
	return !in.reference && !in.literal && in.time.Len() > 0
}

// StampCycle overwrites the output's time series with a single sample of the
// cycle stamp, reusing its buffer. Nodes with no input time to copy use it.
func (s *State) StampCycle(ctx Context, outputIdx int) {
	t := s.OutputTime(outputIdx)
	*t = t.Resized(1)
	t.SetValueAt(0, ctx.Now)
}

// InputTime returns the timestamp series for the input at the given parameter
// index.
func (s *State) InputTime(paramIndex int) telem.Series {
	return s.inputs[paramIndex].time
}

// InitInput initializes an input's source output with dummy values.
func (s *State) InitInput(paramIndex int, data, time telem.Series) {
	if paramIndex < 0 || paramIndex >= len(s.inputs) {
		return
	}
	if v := s.inputs[paramIndex].source; v != nil {
		*s.progRev++
		*v = value{data: data, time: time, rev: *s.progRev}
	}
}

// Input returns the data series for the input at the given parameter index.
func (s *State) Input(paramIndex int) telem.Series {
	return s.inputs[paramIndex].data
}

// ErrInputNotFound is returned by ResolveInput when a node has no input param
// matching the requested name.
var ErrInputNotFound = errors.New("input not found")

// ResolveInput returns the position of the named input, or ErrInputNotFound if
// the node has no such param. Resolve at construction so wiring mistakes fail at
// load.
func (s *State) ResolveInput(name string) (int, error) {
	idx := s.params.GetIndex(name)
	if idx < 0 {
		return 0, errors.Wrapf(ErrInputNotFound, "node has no input named %q", name)
	}
	return idx, nil
}

// Output returns a mutable pointer to the data series for the output at the
// given parameter index.
func (s *State) Output(paramIndex int) *telem.Series {
	return &s.outputs[paramIndex].data
}

// OutputTime returns a mutable pointer to the timestamp series for the output
// at the given parameter index.
func (s *State) OutputTime(paramIndex int) *telem.Series {
	return &s.outputs[paramIndex].time
}

// IsOutputTruthy reports whether the output at the given 0-based ordinal
// is truthy. Out-of-range ordinals report false.
func (s *State) IsOutputTruthy(outputIdx int) bool {
	if outputIdx < 0 || outputIdx >= len(s.outputs) {
		return false
	}
	return isSeriesTruthy(s.outputs[outputIdx].data)
}

func isSeriesTruthy(s telem.Series) bool {
	if s.Len() == 0 {
		return false
	}
	dt := s.DataType
	switch dt {
	case telem.Float64T:
		return s.ValueAt[float64](-1) != 0
	case telem.Float32T:
		return s.ValueAt[float32](-1) != 0
	case telem.Int64T:
		return s.ValueAt[int64](-1) != 0
	case telem.Int32T:
		return s.ValueAt[int32](-1) != 0
	case telem.Int16T:
		return s.ValueAt[int16](-1) != 0
	case telem.Int8T:
		return s.ValueAt[int8](-1) != 0
	case telem.Uint64T:
		return s.ValueAt[uint64](-1) != 0
	case telem.Uint32T:
		return s.ValueAt[uint32](-1) != 0
	case telem.Uint16T:
		return s.ValueAt[uint16](-1) != 0
	case telem.Uint8T:
		return s.ValueAt[uint8](-1) != 0
	case telem.BooleanT:
		return s.ValueAt[bool](-1)
	case telem.TimestampT:
		return s.ValueAt[telem.TimeStamp](-1) != 0
	case telem.StringT:
		return len(s.At(-1)) > 0
	case telem.UUIDT, telem.BytesT, telem.JSONT, telem.VideoT:
	default:
		panic("unknown data type " + string(dt))
	}
	return false
}

// slotDataType returns the data type of the series that a value slot of type t holds,
// and false when t holds none. A channel slot holds channel keys. Each sample of a
// series slot holds one whole series, as the bytes of its elements.
func slotDataType(t types.Type) (telem.DataType, bool) {
	switch {
	case t.Kind == types.KindChan:
		return telem.Uint32T, true
	case t.Kind == types.KindSeries && t.Elem != nil:
		_, ok := t.Elem.ToTelem()
		return telem.BytesT, ok
	}
	return t.ToTelem()
}
