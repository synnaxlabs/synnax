// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package join defines the node that pairs the inputs of a calculation by sample time,
// over the join of arc/go/join. A calculation's compiler puts the node in its graph;
// Arc text cannot name it.
package join

import (
	"context"
	"strconv"

	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	xtypes "github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
	"github.com/synnaxlabs/x/zyn"
)

// Type is the node type of a join. It holds U+0000, which no channel name or Arc
// identifier holds, so the symbol of a join never shadows a channel.
const Type = "\x00join"

const primaryParam = "primary"

func inputParam(i int) string   { return "in_" + strconv.Itoa(i) }
func outputParam(i int) string  { return "out_" + strconv.Itoa(i) }
func arrivalParam(i int) string { return "arrival_" + strconv.Itoa(i) }

// Symbol returns the symbol of a join of inputs of the given types. Its node takes
// input i at in_<i> and gives the joined samples of input i at out_<i>, in input order.
// arrival holds a flag for each input, true for an input with no clock, which holds its
// newest sample in a live join. primary is the index of the input whose stamps time the
// outputs, or join.Automatic.
func Symbol(inputs []types.Type, arrival []bool, primary int) *symbol.Symbol {
	props := types.FunctionProperties{
		Inputs:  make(types.Params, 0, 2*len(inputs)+1),
		Outputs: make(types.Params, 0, len(inputs)),
	}
	for i, t := range inputs {
		props.Inputs = append(props.Inputs, types.Param{Name: inputParam(i), Type: t})
		props.Outputs = append(
			props.Outputs,
			types.Param{Name: outputParam(i), Type: t},
		)
	}
	props.Inputs = append(props.Inputs, types.Param{
		Name:  primaryParam,
		Type:  types.I64(),
		Value: int64(primary),
	})
	for i, a := range arrival {
		props.Inputs = append(props.Inputs, types.Param{
			Name:  arrivalParam(i),
			Type:  types.U8(),
			Value: xtypes.BoolToUint8(a),
		})
	}
	return &symbol.Symbol{
		Name: Type,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecFlow,
		Type: types.Function(props),
	}
}

// Config configures a Host.
type Config struct {
	// Live makes the joins those of a live calculation.
	//
	// [OPTIONAL] - Defaults to false.
	Live bool
	// Clock is the clock of the outputs of a join with no primary.
	//
	// [REQUIRED] for a join with no primary.
	Clock uint32
	// ClockOf returns the clock that the Clock of an input series stands for. A join
	// with no primary counts the clocks of its samples, which must be the same ones in
	// a live join and in a history read.
	//
	// [OPTIONAL] - Defaults to the Clock itself.
	ClockOf func(uint32) uint32
	// Give returns the alignment under which the outputs of a pass go on, one after the
	// other, for the alignments that they have and the domains of those that no earlier
	// call had. A history read uses it so that the outputs of a join with no primary
	// are one series, whatever steps their alignments take. The slices are valid only
	// during the call, but the Sources of a domain stay valid.
	//
	// [OPTIONAL] - Defaults to nil, for a series for each stretch of alignments that
	// touch. Not for a Live join.
	Give func(telem.Alignments, []join.Domain) telem.Alignment
	// Given returns the alignments that Give took for the samples of t, whose Clock
	// ClockOf returned, or nil when t has none of Give.
	//
	// [REQUIRED] with Give.
	Given func(t telem.Series) telem.Alignments
	// From is the first stamp that gets an output. The samples before it only fill the
	// held samples.
	//
	// [OPTIONAL] - Defaults to 0.
	From telem.TimeStamp
	// To is the stamp from which on no sample gets an output, in a join with no
	// primary. Such a history read steps its inputs join.Stop past it.
	//
	// [OPTIONAL] - Defaults to telem.TimeStampMax.
	To telem.TimeStamp
	// Until returns the stamp up to which a history read has stepped each input that it
	// still steps, or telem.TimeStampMax once it has read all of them. A join gives no
	// output for a stamp after it.
	//
	// [REQUIRED] when not Live.
	Until func() telem.TimeStamp
	// More reports whether a later pass of the same step brings more samples of an
	// input. A join gives no output while it does, as those samples can change it.
	//
	// [OPTIONAL] - Defaults to never.
	More func() bool
	// Load returns the stored samples of an input that its pushes may not bring, in
	// parts of one stretch each. A join calls it once for each input other than its
	// primary that has a clock, in input order. It returns the newest count samples at
	// or before at and each later one, of the samples before the stamp before. The
	// count is 1, or join.LookBack with no primary. For a live join, at is the first
	// stamp of the primary, or of any input with no primary, and before is the first
	// pushed stamp of the input, or telem.TimeStampMax when it has none. For a history
	// read, both are From. It runs on the scheduler's goroutine, so the join's pass
	// waits for it.
	//
	// [OPTIONAL]
	Load func(
		ctx context.Context,
		input int,
		at, before telem.TimeStamp,
		count int64,
	) ([]Part, error)
	// Missing receives the inputs that left a primary stamp with no output because they
	// had no sample at or before it, after each pass of a join that found one. It runs
	// on the scheduler's goroutine, so it must not block, and the slice is valid only
	// during the call.
	//
	// [OPTIONAL]
	Missing func([]int)
}

// Part is a stretch of stored samples of one input and their stamps, whose Alignment
// and Clock are those of the samples.
type Part struct{ Data, Time telem.Series }

// Host creates the join nodes of a calculation.
type Host struct{ cfg Config }

// NewHost returns a Host of cfg, or a validation error when cfg is not complete.
func NewHost(cfg Config) (*Host, error) {
	v := validate.New()
	if !cfg.Live {
		v.NotNil("until", cfg.Until)
	}
	if cfg.Give != nil {
		v.NotNil("given", cfg.Given)
	}
	if err := v.Error(); err != nil {
		return nil, err
	}
	return &Host{cfg: cfg}, nil
}

var (
	primarySchema = zyn.Int64().Coerce()
	arrivalSchema = zyn.Bool()
)

// Create returns a join node for a node of Type, or query.ErrNotFound for another type.
// It returns a validation error when the join refuses the node's inputs.
func (h *Host) Create(cfg node.Config) (node.Node, error) {
	if cfg.Node.Type != Type {
		return nil, query.ErrNotFound
	}
	var (
		values  = cfg.Node.Inputs.ValueMap()
		count   = len(cfg.Node.Outputs)
		primary int
	)
	if err := primarySchema.Parse(values[primaryParam], &primary); err != nil {
		return nil, err
	}
	n := &joinNode{
		State:   cfg.State,
		cfg:     h.cfg,
		inputs:  make([]int, count),
		types:   make([]telem.DataType, count),
		arrival: make([]bool, count),
		firsts:  make([]telem.TimeStamp, count),
		primary: primary,
	}
	before := h.cfg.From
	if h.cfg.Live {
		before = telem.TimeStampMax
	}
	for i := range n.firsts {
		n.firsts[i] = before
	}
	inputs, err := n.resolveInputs(cfg, values)
	if err != nil {
		return nil, err
	}
	if primary == join.Automatic {
		if h.cfg.Clock == 0 {
			return nil, errors.Wrap(
				validate.ErrValidation,
				"a join with no primary needs a clock for its outputs",
			)
		}
		n.clock = h.cfg.Clock
	}
	j, err := join.New(join.Config{
		Inputs:  inputs,
		Primary: primary,
		From:    h.cfg.From,
		To:      h.cfg.To,
		Now:     func() telem.TimeStamp { return n.now },
		Live:    h.cfg.Live,
		Whole:   h.cfg.Give != nil && primary == join.Automatic,
	})
	if err != nil {
		return nil, err
	}
	n.join = j
	return n, nil
}

// resolveInputs sets the state index, data type, and arrival of each input of n from
// cfg
// and values, the values of its params, and returns the inputs of the join.
func (n *joinNode) resolveInputs(
	cfg node.Config,
	values map[string]any,
) ([]join.Input, error) {
	inputs := make([]join.Input, len(n.inputs))
	for i := range inputs {
		idx, err := cfg.State.ResolveInput(inputParam(i))
		if err != nil {
			return nil, err
		}
		dataType, ok := cfg.Node.Inputs[idx].Type.ToTelem()
		if !ok {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"input %d has no data type",
				i,
			)
		}
		var arrival bool
		if err := arrivalSchema.Parse(values[arrivalParam(i)], &arrival); err != nil {
			return nil, err
		}
		inputs[i] = join.Input{DataType: dataType, ArrivalTimed: arrival}
		n.inputs[i], n.types[i], n.arrival[i] = idx, dataType, arrival
		if n.cfg.Load != nil && i != n.primary && !arrival {
			n.loads = append(n.loads, i)
		}
	}
	return inputs, nil
}

type joinNode struct {
	*node.State
	cfg  Config
	join *join.Join
	out  join.Output
	// next is the index of the run of out that the node emits next.
	next int
	// inputs holds the index in the node's state of each input of the join, and types
	// its data type.
	inputs  []int
	types   []telem.DataType
	arrival []bool
	primary int
	// loads holds the inputs that the node has not loaded yet.
	loads []int
	// firsts holds the stamp that a load of each input stops before: in a live join,
	// that of its first push.
	firsts []telem.TimeStamp
	// clock is the clock of the outputs: that of the primary's last push, or the Clock
	// of cfg with no primary.
	clock uint32
	// now is the time since the runtime started, as of the running pass. A join with no
	// primary finds by it that an input stopped.
	now telem.TimeStamp
}

// Next pushes each input's new samples to the join, passes them, and emits one run of
// joined samples per pass. While runs remain, it wakes itself on a timer that fires at
// once, so the runtime starts a cycle with no new input. While samples of a live join
// with no primary wait for an input that can stop, the timer fires when it has. The
// node of a history read wakes itself on each next cycle until the read has all of its
// inputs, as a later until can pass samples that the join holds. A node whose step has
// More samples to come also wakes itself, as the last pass can bring it none.
func (n *joinNode) Next(ctx node.Context) {
	n.now = telem.TimeStamp(ctx.Elapsed)
	if !n.cfg.Live {
		n.load(ctx, n.cfg.From)
	}
	// The store can hold samples of the frame that this pass pushed, so a live join
	// loads by the stamp that its first output needs, and not the newest sample.
	if first, ok := n.push(ctx); ok && n.cfg.Live {
		n.load(ctx, first)
	}
	if n.cfg.More != nil && n.cfg.More() {
		ctx.MarkSelfChanged()
		return
	}
	until := telem.TimeStampMax
	if !n.cfg.Live {
		until = n.cfg.Until()
	}
	if n.next == len(n.out.Runs) {
		n.out.Reset()
		n.next = 0
	}
	found := len(n.out.Missing)
	n.join.Next(until, &n.out)
	if n.cfg.Missing != nil && len(n.out.Missing) > found {
		n.cfg.Missing(n.out.Missing[found:])
	}
	if n.next < len(n.out.Runs) {
		n.emit(ctx, &n.out.Runs[n.next])
		n.next++
	}
	if n.next < len(n.out.Runs) {
		ctx.MarkSelfChanged()
		ctx.SetDeadline(ctx.Elapsed)
	} else if until < telem.TimeStampMax {
		ctx.MarkSelfChanged()
	}
	if at, ok := n.join.Wake(); ok {
		ctx.MarkSelfChanged()
		ctx.SetDeadline(max(telem.TimeSpan(at), ctx.Elapsed))
	}
}

// push gives the join the new samples of each input. It returns the first stamp of the
// inputs that time the outputs, and false when they have no new sample.
func (n *joinNode) push(ctx node.Context) (first telem.TimeStamp, ok bool) {
	for i, idx := range n.inputs {
		data, time, fresh := n.ConsumeInput(idx)
		if !fresh {
			continue
		}
		if n.primary == join.Automatic {
			time.Clock = data.Clock
			if n.cfg.ClockOf != nil {
				time.Clock = n.cfg.ClockOf(data.Clock)
			}
		}
		var err error
		if n.cfg.Give != nil && n.primary == join.Automatic {
			err = n.join.PushNumbered(i, data, time, n.cfg.Given(time))
		} else {
			err = n.join.Push(i, data, time)
		}
		if err != nil {
			ctx.ReportError(err)
			continue
		}
		if time.Len() == 0 || n.arrival[i] {
			continue
		}
		at := time.ValueAt[telem.TimeStamp](0)
		if n.firsts[i] == telem.TimeStampMax {
			n.firsts[i] = at
		}
		if n.primary != join.Automatic && i != n.primary {
			continue
		}
		if i == n.primary {
			n.clock = data.Clock
		}
		if !ok || at < first {
			first, ok = at, true
		}
	}
	return first, ok
}

// load gives the join the stored samples of each input in loads for the stamp at, and
// empties loads.
func (n *joinNode) load(ctx node.Context, at telem.TimeStamp) {
	count := int64(1)
	if n.primary == join.Automatic {
		count = join.LookBack
	}
	for _, i := range n.loads {
		parts, err := n.cfg.Load(ctx, i, at, n.firsts[i], count)
		for k := 0; err == nil && k < len(parts); k++ {
			// The store gives the channel's type, and an Arc reads some, such as JSON,
			// as strings.
			var data telem.Series
			if data, err = telem.Convert(parts[k].Data, n.types[i]); err == nil {
				err = n.join.Load(i, data, parts[k].Time)
			}
		}
		if err != nil {
			ctx.ReportError(err)
		}
	}
	n.loads = nil
}

// emit sets each output to the samples of its input in run, with the stamps and the
// alignment of run and the clock of n.
func (n *joinNode) emit(ctx node.Context, run *join.Run) {
	run.Time.Clock = n.clock
	if len(run.Numbers) > 0 {
		run.Time.Alignment = n.cfg.Give(run.Numbers, run.Domains)
	}
	for i, values := range run.Values {
		values.Alignment = run.Time.Alignment
		values.TimeRange = run.Time.TimeRange
		values.Clock = n.clock
		*n.Output(i) = values
		*n.OutputTime(i) = run.Time
		n.Emit(ctx, i)
	}
}
