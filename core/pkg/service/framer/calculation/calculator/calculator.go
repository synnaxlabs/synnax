// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package calculator runs the compiled expression of a calculated channel on incoming
// frames.
package calculator

import (
	"context"
	"fmt"
	"slices"

	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/runtime/scheduler"
	stlchannels "github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/constant"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	stljoin "github.com/synnaxlabs/arc/stl/join"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	stlop "github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/stl/selector"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stable"
	"github.com/synnaxlabs/arc/stl/stateful"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/variable"
	"github.com/synnaxlabs/arc/stl/wasm"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"github.com/tetratelabs/wazero"
)

type calcState struct {
	nodes   *node.ProgramState
	channel *stlchannels.ProgramState
	series  *series.ProgramState
	strings *stlstrings.ProgramState
}

// Calculator is an engine for executing expressions and operations in calculated
// channels.
type Calculator struct {
	state     calcState
	scheduler *scheduler.Scheduler
	cfg       Config
	deps      runtime.Dependencies
	start     telem.TimeStamp
	// timeKey is the key of the time of the output in the frame that Next returns.
	timeKey uint32
	// clock stamps every cycle. Producers without an upstream timestamp to carry
	// forward stamp from it; upstream timestamps take precedence over it.
	clock   telem.MonoClock
	closers closers
	// err is the first node error of the running Next call.
	err error
	// failed is true from a failed step until the next clean step with output.
	failed bool
	// budget limits the loop iterations and function calls of each step.
	budget runtime.Budget
	join   *joinState
	// stale holds the inputs of the last "Input stale" status that Group saved, until a
	// clean step with output.
	stale []join.Stale
}

// joinState is what the join node of a calculator reads and reports during a step.
type joinState struct {
	// arrival is the arrival of the frame of the running step.
	arrival telem.TimeStamp
	// stale holds each input that the join found stale during the running step, once.
	stale []join.Stale
}

func (s *joinState) addStale(stale []join.Stale) {
	for _, st := range stale {
		if !slices.ContainsFunc(s.stale, func(held join.Stale) bool {
			return held.Input == st.Input
		}) {
			s.stale = append(s.stale, st)
		}
	}
}

// TimeKeys gives each calculator of a graph a key of its own for the time of its output
// in the frames that the calculators of the graph share. No channel has such a key, as
// the key of a channel holds its node, which is never 0, above the low 20 bits. So a
// calculator that reads the clock takes no such time for new samples of it. The zero
// value is ready to use. It is not safe for concurrent use.
type TimeKeys struct {
	last uint32
	// used holds the key of each open calculator.
	used set.Set[uint32]
}

// maxTimeKey is the largest key below the keys of the first node.
const maxTimeKey = 1<<20 - 1

// next returns a key that no open calculator has.
func (k *TimeKeys) next() uint32 {
	if k.used == nil {
		k.used = make(set.Set[uint32])
	}
	k.last = k.last%maxTimeKey + 1
	for k.used.Contains(k.last) {
		k.last = k.last%maxTimeKey + 1
	}
	k.used.Add(k.last)
	return k.last
}

type Config struct {
	Module compiler.Module
	// TimeKeys gives the key of the time of the output in the frame that Next returns.
	// The calculators of one graph share it, and each gives its key back when it
	// closes.
	// AppendWritten puts the clock back.
	//
	// [OPTIONAL] - Defaults to nil, for the clock of the calculated channel itself.
	TimeKeys *TimeKeys
	// Now returns the wall clock the calculator stamps its cycles from.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
	// Failed opens the calculator with a failure still open, so Group reports a success
	// on its first clean step with output.
	//
	// [OPTIONAL] - Defaults to false.
	Failed bool
	// Load returns the stored samples of a channel of Module.JoinInputs from before the
	// calculator's first stamp, with their stamps: before its open when live, or before
	// From for a history read. The first step that runs the join calls it once for each
	// input other than the primary that has an index.
	//
	// [OPTIONAL]
	Load func(ctx context.Context, ch channel.Channel) (data, time telem.Series, err error)
	// From is the first stamp of a history read that gets an output.
	//
	// [OPTIONAL] - Only for a history read. Defaults to 0.
	From telem.TimeStamp
	// Until returns the stamp up to which a history read has stepped each input that it
	// still steps, or telem.TimeStampMax once it has read all of them. It makes the
	// calculator one of a history read.
	//
	// [OPTIONAL] - Defaults to nil, for a live calculator.
	Until func() telem.TimeStamp
}

var _ config.Config[Config] = Config{}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Module = override.Zero(c.Module, other.Module)
	c.TimeKeys = override.Nil(c.TimeKeys, other.TimeKeys)
	c.Now = override.Nil(c.Now, other.Now)
	c.Failed = override.If(c.Failed, other.Failed, other.Failed)
	c.Load = override.Nil(c.Load, other.Load)
	c.From = override.Zero(c.From, other.From)
	c.Until = override.Nil(c.Until, other.Until)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NonZeroable("module", c.Module)
	return v.Error()
}

// Open opens a new calculator that runs the compiled expression in cfg.Module.
//
// The calculator must be closed by calling Close() after use, or memory leaks will
// occur.
func Open(ctx context.Context, cfgs ...Config) (_ *Calculator, err error) {
	cfg, err := config.New(Config{Now: telem.Now}, cfgs...)
	if err != nil {
		return nil, err
	}
	var (
		cs      calcState
		timeKey = uint32(cfg.Module.Clock)
		groups  = cfg.Module.Dependencies.Groups
		closers closers
		budget  runtime.Budget
	)
	defer func() {
		if err != nil {
			err = errors.Join(err, closers.close(ctx))
		}
	}()
	if cfg.TimeKeys != nil && timeKey != 0 {
		timeKey = cfg.TimeKeys.next()
		closers = append(closers, func(context.Context) error {
			cfg.TimeKeys.used.Remove(timeKey)
			return nil
		})
		groups = slices.Clone(groups)
		for i, g := range groups {
			if g.Clock == uint32(cfg.Module.Clock) {
				groups[i].Clock = timeKey
			}
		}
	}
	cs.channel = stlchannels.NewProgramState(
		cfg.Module.Dependencies.ChannelDigests,
		groups,
	)
	cs.series = series.NewProgramState()
	cs.strings = stlstrings.NewProgramState()
	f, err := newHostFactory(ctx, cs)
	if err != nil {
		return nil, err
	}
	js := &joinState{}
	if len(cfg.Module.JoinInputs) > 0 {
		var h *stljoin.Host
		if h, err = newJoinHost(cfg, js); err != nil {
			return nil, err
		}
		f = append(f, h)
	}
	if len(cfg.Module.WASM) > 0 {
		var mod *wasm.Module
		if mod, budget, err = openGuest(
			ctx,
			cfg.Module,
			cs,
			&closers,
		); err != nil {
			return nil, err
		}
		f = append(f, mod)
	}
	if cs.nodes, err = node.New(cfg.Module.IR); err != nil {
		return nil, err
	}
	nodes, err := createNodes(f, cfg.Module, cs.nodes)
	if err != nil {
		return nil, err
	}
	sched, err := scheduler.New(cfg.Module.IR, nodes)
	if err != nil {
		return nil, err
	}
	c := newCalculator(cfg, sched, cs, closers, budget)
	c.timeKey = timeKey
	c.join = js
	closers = nil
	return c, nil
}

// newJoinHost returns the host of the join node of cfg.Module, which reads the arrival
// of each step from js and adds the inputs it finds stale to js.
func newJoinHost(cfg Config, js *joinState) (*stljoin.Host, error) {
	jc := stljoin.Config{
		Live:  cfg.Until == nil,
		From:  cfg.From,
		Until: cfg.Until,
		Stale: js.addStale,
	}
	if jc.Live {
		jc.Now = func() telem.TimeStamp { return js.arrival }
	}
	if cfg.Load != nil {
		inputs := cfg.Module.JoinInputs
		jc.Load = func(ctx context.Context, i int) (telem.Series, telem.Series, error) {
			return cfg.Load(ctx, inputs[i])
		}
	}
	return stljoin.NewHost(jc)
}

// newCalculator returns a calculator that runs sched and keeps the first error of a
// step.
func newCalculator(
	cfg Config,
	sched *scheduler.Scheduler,
	cs calcState,
	closers closers,
	budget runtime.Budget,
) *Calculator {
	c := &Calculator{
		cfg:       cfg,
		scheduler: sched,
		state:     cs,
		deps:      cfg.Module.Dependencies,
		closers:   closers,
		start:     telem.Now(),
		clock:     telem.MonoClock{Source: cfg.Now},
		failed:    cfg.Failed,
		budget:    budget,
	}
	sched.SetErrorHandler(scheduler.ErrorHandlerFunc(
		func(_ context.Context, _ string, err error) {
			if c.err == nil {
				c.err = c.nameInput(err)
			}
		},
	))
	return c
}

// nameInput returns err, or for a join.BacklogError, the same error with the channel of
// the input in place of its index.
func (c *Calculator) nameInput(err error) error {
	b, ok := errors.AsType[join.BacklogError](err)
	if !ok {
		return err
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"channel %s would hold more than %d samples that the calculation has not used",
		c.cfg.Module.JoinInputs[b.Input].Name,
		b.Limit,
	)
}

// newHostFactory returns a factory of the nodes that the host modules of the calculator
// provide.
func newHostFactory(ctx context.Context, cs calcState) (node.CompoundFactory, error) {
	channelMod, err := stlchannels.NewHost(ctx, nil, cs.channel, cs.strings)
	if err != nil {
		return nil, err
	}
	mathMod, err := stlmath.NewHost(ctx, nil, stlmath.WithSampleTime())
	if err != nil {
		return nil, err
	}
	return node.CompoundFactory{
		channelMod,
		selector.NewHost(),
		constant.NewHost(),
		variable.NewHost(),
		stlop.NewHost(),
		stable.NewHost(),
		mathMod,
	}, nil
}

// createNodes creates each node of mod with f, keyed by node key.
func createNodes(
	f node.CompoundFactory,
	mod compiler.Module,
	state *node.ProgramState,
) (map[string]node.Node, error) {
	nodes := make(map[string]node.Node)
	for _, irNode := range mod.Nodes {
		n, err := f.Create(node.Config{
			Node:    irNode,
			Program: mod.Program,
			State:   state.Node(irNode.Key),
		})
		if err != nil {
			return nil, err
		}
		nodes[irNode.Key] = n
	}
	return nodes, nil
}

// openGuest instantiates the WASM module of mod in a new runtime with the host modules
// it imports. It appends the closers of the runtime and the guest to closers, and
// returns the guest as a node module with its loop budget.
func openGuest(
	ctx context.Context,
	mod compiler.Module,
	cs calcState,
	closers *closers,
) (*wasm.Module, runtime.Budget, error) {
	wasmRT := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigCompiler())
	*closers = append(*closers, wasmRT.Close)
	statefulMod, err := stateful.NewHost(ctx, wasmRT, cs.series, cs.strings)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	if _, err = series.NewHost(ctx, wasmRT, cs.series); err != nil {
		return nil, runtime.Budget{}, err
	}
	stringsMod, err := stlstrings.NewHost(ctx, wasmRT, cs.strings, nil)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	if _, err = stlmath.NewHost(ctx, wasmRT); err != nil {
		return nil, runtime.Budget{}, err
	}
	errorsMod, err := stlerrors.NewHost(ctx, wasmRT, nil)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	guest, err := wasmRT.Instantiate(ctx, mod.WASM)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	stringsMod.SetMemory(guest.Memory())
	errorsMod.SetMemory(guest.Memory())
	*closers = append(*closers, guest.Close)
	budget, err := runtime.NewBudget(guest, runtime.DefaultLoopBudget)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	return &wasm.Module{
		Module:        guest,
		Memory:        guest.Memory(),
		Strings:       cs.strings,
		Channels:      cs.channel,
		NodeKeySetter: statefulMod,
		BatchCapacity: wasm.DefaultBatchCapacity,
		InputsJoined:  len(mod.JoinInputs) > 0,
	}, budget, nil
}

func (c *Calculator) WriteTo() channel.Keys { return c.deps.Writes.Slice() }

func (c *Calculator) ReadFrom() channel.Keys { return c.deps.Reads.Slice() }

func (c *Calculator) Channel() channel.Channel { return c.cfg.Module.Channel }

func (c *Calculator) expression() string { return c.cfg.Module.Calculation.Expression }

// Module returns the compiled calculation that the calculator runs.
func (c *Calculator) Module() compiler.Module { return c.cfg.Module }

// String returns a human-readable representation of the calculator including channel
// properties like name, key, index, data type, and dependency count.
func (c *Calculator) String() string {
	ch := c.cfg.Module.Channel
	indexStr := ""
	if idx := ch.Index(); idx != 0 {
		indexStr = fmt.Sprintf(" index=%d", idx)
	}
	return fmt.Sprintf("%s (key=%d%s type=%s deps=%d)",
		ch.Name,
		ch.Key(),
		indexStr,
		ch.DataType,
		len(c.ReadFrom()),
	)
}

// Next executes the next calculation step. It takes in the given frame and determines
// if enough data is available to perform the next set of calculations. It returns
// output with the series of the new calculations appended, and true, or output and
// false when the step completed no new calculations.
//
// The first error a node reports during the step is returned, with no new calculations.
// A step that uses its whole loop budget returns an error marked with
// runtime.ErrLoopBudget.
func (c *Calculator) Next(
	ctx context.Context,
	input,
	output framer.Frame,
) (framer.Frame, bool, error) {
	c.state.channel.Ingest(input.ToStorage())
	c.budget.Reset()
	c.join.stale = c.join.stale[:0]
	if now := c.cfg.Now(); now > c.join.arrival {
		c.join.arrival = now
	}
	var (
		ofr         = output.ToStorage()
		currChanged bool
		changed     bool
	)
	for {
		cycle := node.Cycle{
			Now:     c.clock.Now(),
			Elapsed: telem.Since(c.start),
			Reason:  node.ReasonChannelInput,
		}
		c.clock.Advance(c.scheduler.Next(ctx, cycle))
		var highest telem.TimeStamp
		flushedFrom := len(ofr.RawKeys())
		ofr, highest, currChanged = c.state.channel.Flush(ofr, cycle.Now)
		c.stampClocks(ofr, flushedFrom)
		c.clock.Advance(highest)
		// Clear series and strings after every flush: each iteration can create new
		// WASM handles, and stale handles would accumulate.
		c.state.series.Clear()
		c.state.strings.Clear()
		changed = changed || currChanged
		if !currChanged && c.scheduler.NextDeadline() > cycle.Elapsed {
			break
		}
	}
	// ClearReads runs even when nothing changed, or consumed series accumulate in
	// channel.reads while a required input channel sends no data.
	c.state.channel.ClearReads()
	err := c.err
	c.err = nil
	if budgetErr := c.budget.Err(); budgetErr != nil {
		return framer.Frame{}, false, budgetErr
	}
	if err != nil {
		return framer.Frame{}, false, err
	}
	if !changed {
		return output, false, nil
	}
	return frame.NewFromStorage(ofr), true, nil
}

// stampClocks gives the series of fr from index from on, which the calculation wrote,
// the key of their time as their clock.
func (c *Calculator) stampClocks(fr telem.Frame[uint32], from int) {
	for i := from; i < len(fr.RawKeys()); i++ {
		s := fr.RawSeriesAt(i)
		s.Clock = c.timeKey
		fr.SetRawSeriesAt(i, s)
	}
}

// Close releases the resources of the calculator on ctx.
func (c *Calculator) Close(ctx context.Context) error {
	return c.closers.close(ctx)
}

// closers holds the close functions of the resources of a calculator, in the order the
// calculator opened them.
type closers []func(ctx context.Context) error

// close calls each function of cs on ctx, in reverse order.
func (cs closers) close(ctx context.Context) error {
	var err error
	for _, c := range slices.Backward(cs) {
		err = errors.Join(err, c(ctx))
	}
	return err
}
