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
// arrival holds a flag for each input, true for an input with no clock, which a live
// join pairs by arrival. primary is the index of the input whose stamps time the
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
	// Live makes the joins judge late inputs by arrival, for a live calculation.
	//
	// [OPTIONAL] - Defaults to false.
	Live bool
	// Now returns the arrival of a frame. It must be monotonic.
	//
	// [REQUIRED] when Live.
	Now func() telem.TimeStamp
	// From is the first stamp that gets an output. The samples before it only fill the
	// hold limits and the held samples.
	//
	// [OPTIONAL] - Defaults to 0.
	From telem.TimeStamp
	// Until returns the stamp up to which a history read has stepped each input that it
	// still steps, or telem.TimeStampMax once it has read all of them. A join gives no
	// output for a stamp after it.
	//
	// [REQUIRED] when not Live.
	Until func() telem.TimeStamp
	// Load returns the stored samples of an input from before a live open, with their
	// stamps. A join calls it once for each input other than its primary that has a
	// clock, before its first push. It runs on the scheduler's goroutine, so the join's
	// first pass waits for it.
	//
	// [OPTIONAL] - Only when Live.
	Load func(ctx context.Context, input int) (data, time telem.Series, err error)
	// Stale receives the inputs that left a primary stamp with no output, after each
	// pass of a join that found one once the join settled. While runs of joined samples
	// wait for their passes, it receives each input once. It runs on the scheduler's
	// goroutine, so it must not block, and the slice is valid only during the call.
	//
	// [OPTIONAL]
	Stale func([]join.Stale)
}

// Host creates the join nodes of a calculation.
type Host struct{ cfg Config }

// NewHost returns a Host of cfg, or a validation error when cfg is not complete.
func NewHost(cfg Config) (*Host, error) {
	v := validate.New("join")
	if cfg.Live {
		v.NotNil("now", cfg.Now)
	} else {
		v.NotNil("until", cfg.Until)
		v.Ternary("load", cfg.Load != nil, "only a live host loads samples")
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
		primary: primary,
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
		n.inputs[i] = idx
		if h.cfg.Load != nil && i != primary && !arrival {
			n.loads = append(n.loads, i)
		}
	}
	j, err := join.New(join.Config{
		Inputs:  inputs,
		Primary: primary,
		From:    h.cfg.From,
		Live:    h.cfg.Live,
		Now:     h.cfg.Now,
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
	// next is the index of the run of out that the node emits next, and reported counts
	// the entries of out.Stale that the Stale hook has had.
	next     int
	reported int
	// inputs holds the index in the node's state of each input of the join.
	inputs  []int
	primary int
	// loads holds the inputs that the node loads at its first pass, and opened is true
	// after that pass.
	loads  []int
	opened bool
	// clock and newest are the clock and the last stamp of the primary's last push.
	clock  uint32
	newest telem.TimeStamp
}

// Next pushes each input's new samples to the join, passes them, and emits one run of
// joined samples per pass. While runs remain, it wakes itself on a timer that fires at
// once, so the runtime starts a cycle with no new input. While a history read has not
// passed the primary's last stamp, it wakes itself on the next cycle.
func (n *joinNode) Next(ctx node.Context) {
	if !n.opened {
		n.opened = true
		n.load(ctx)
	}
	for i, idx := range n.inputs {
		data, time, ok := n.ConsumeInput(idx)
		if !ok {
			continue
		}
		if err := n.join.Push(i, data, time); err != nil {
			ctx.ReportError(err)
			continue
		}
		if i == n.primary && time.Len() > 0 {
			n.clock = data.Clock
			n.newest = time.ValueAt[telem.TimeStamp](-1)
		}
	}
	until := telem.TimeStampMax
	if !n.cfg.Live {
		until = n.cfg.Until()
	}
	if n.next == len(n.out.Runs) {
		n.out.Reset()
		n.next, n.reported = 0, 0
	}
	n.join.Next(until, &n.out)
	n.report()
	if n.next < len(n.out.Runs) {
		n.emit(ctx, &n.out.Runs[n.next])
		n.next++
	}
	if n.next < len(n.out.Runs) {
		ctx.MarkSelfChanged()
		ctx.SetDeadline(ctx.Elapsed)
	} else if n.newest > until {
		ctx.MarkSelfChanged()
	}
}

// load gives the join the stored samples of each input in loads.
func (n *joinNode) load(ctx node.Context) {
	for _, i := range n.loads {
		data, time, err := n.cfg.Load(ctx, i)
		if err == nil && data.Len() > 0 {
			err = n.join.Load(i, data, time)
		}
		if err != nil {
			ctx.ReportError(err)
		}
	}
}

// report gives the Stale hook each input that the last Next found stale and the hook
// has not had. It drops the ones that a join found before it settled.
func (n *joinNode) report() {
	if !n.out.Settled {
		n.out.Stale = n.out.Stale[:n.reported]
		return
	}
	if n.cfg.Stale != nil && len(n.out.Stale) > n.reported {
		n.cfg.Stale(n.out.Stale[n.reported:])
	}
	n.reported = len(n.out.Stale)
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
