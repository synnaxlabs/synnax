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
// outputs.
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
		var flag uint8
		if a {
			flag = 1
		}
		props.Inputs = append(props.Inputs, types.Param{
			Name:  arrivalParam(i),
			Type:  types.U8(),
			Value: flag,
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
	// Live makes the joins those of a live calculation, which wait for no input.
	//
	// [OPTIONAL] - Defaults to false.
	Live bool
	// From is the first stamp that gets an output. The samples before it only fill the
	// held samples.
	//
	// [OPTIONAL] - Defaults to 0.
	From telem.TimeStamp
	// Until returns the stamp up to which a history read has stepped each input that it
	// still steps, or telem.TimeStampMax once it has read all of them. A join gives no
	// output for a stamp after it.
	//
	// [REQUIRED] when not Live.
	Until func() telem.TimeStamp
	// Load returns the stored samples of an input that its pushes may not bring, with
	// their stamps. A join calls it once for each input other than its primary that has
	// a clock. It returns the newest sample at or before at and each later one, of the
	// samples before the stamp before. For a live join, at is the first stamp of the
	// primary, and before is the first pushed stamp of the input, or telem.TimeStampMax
	// when it has none. For a history read, both are From. It runs on the scheduler's
	// goroutine, so the join's pass waits for it.
	//
	// [OPTIONAL]
	Load func(
		ctx context.Context,
		input int,
		at, before telem.TimeStamp,
	) (data, time telem.Series, err error)
	// Missing receives the inputs that left a primary stamp with no output because they
	// had no sample at or before it, after each pass of a join that found one. It runs
	// on the scheduler's goroutine, so it must not block, and the slice is valid only
	// during the call.
	//
	// [OPTIONAL]
	Missing func([]int)
}

// Host creates the join nodes of a calculation.
type Host struct{ cfg Config }

// NewHost returns a Host of cfg, or a validation error when cfg is not complete.
func NewHost(cfg Config) (*Host, error) {
	v := validate.New()
	if !cfg.Live {
		v.NotNil("until", cfg.Until)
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
	inputs := make([]join.Input, count)
	for i := range count {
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
		n.inputs[i], n.types[i] = idx, dataType
		if h.cfg.Load != nil && i != primary && !arrival {
			n.loads = append(n.loads, i)
		}
	}
	j, err := join.New(join.Config{
		Inputs:  inputs,
		Primary: primary,
		From:    h.cfg.From,
		Live:    h.cfg.Live,
	})
	if err != nil {
		return nil, err
	}
	n.join = j
	return n, nil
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
	primary int
	// loads holds the inputs that the node has not loaded yet.
	loads []int
	// firsts holds the stamp that a load of each input stops before: in a live join,
	// that of its first push.
	firsts []telem.TimeStamp
	// clock is the clock of the primary's last push.
	clock uint32
}

// Next pushes each input's new samples to the join, passes them, and emits one run of
// joined samples per pass. While runs remain, it wakes itself on a timer that fires at
// once, so the runtime starts a cycle with no new input. While the join holds primary
// samples that it has not passed, the node wakes itself on the next cycle.
func (n *joinNode) Next(ctx node.Context) {
	if !n.cfg.Live {
		n.load(ctx, n.cfg.From)
	}
	var (
		first   telem.TimeStamp
		started bool
	)
	for i, idx := range n.inputs {
		data, time, ok := n.ConsumeInput(idx)
		if !ok {
			continue
		}
		if err := n.join.Push(i, data, time); err != nil {
			ctx.ReportError(err)
			continue
		}
		if time.Len() == 0 {
			continue
		}
		pushed := time.ValueAt[telem.TimeStamp](0)
		if n.firsts[i] == telem.TimeStampMax {
			n.firsts[i] = pushed
		}
		if i == n.primary {
			n.clock = data.Clock
			first, started = pushed, true
		}
	}
	// The store can hold samples of the frame that this pass pushed, so a live join
	// loads by the stamp that its first output needs, and not the newest sample.
	if n.cfg.Live && started {
		n.load(ctx, first)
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
	} else if n.join.Waits() {
		ctx.MarkSelfChanged()
	}
}

// load gives the join the stored samples of each input in loads for the stamp at, and
// empties loads.
func (n *joinNode) load(ctx node.Context, at telem.TimeStamp) {
	for _, i := range n.loads {
		data, time, err := n.cfg.Load(ctx, i, at, n.firsts[i])
		if err == nil && data.Len() > 0 {
			// The store gives the channel's type, and an Arc reads some, such as JSON,
			// as strings.
			if data, err = telem.Convert(data, n.types[i]); err == nil {
				err = n.join.Load(i, data, time)
			}
		}
		if err != nil {
			ctx.ReportError(err)
		}
	}
	n.loads = nil
}

// emit sets each output to the samples of its input in run, with the primary's stamps,
// alignment, and clock.
func (n *joinNode) emit(ctx node.Context, run *join.Run) {
	run.Time.Clock = n.clock
	for i, values := range run.Values {
		values.Alignment = run.Time.Alignment
		values.TimeRange = run.Time.TimeRange
		values.Clock = n.clock
		*n.Output(i) = values
		*n.OutputTime(i) = run.Time
		n.Emit(ctx, i)
	}
}
