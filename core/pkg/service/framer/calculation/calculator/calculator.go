// Copyright 2027 Synnax Labs, Inc.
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
	"sync"
	"time"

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
	stltime "github.com/synnaxlabs/arc/stl/time"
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
	// timeKey is the key of the time of the output in the frame that Next returns.
	timeKey uint32
	// pastKeys holds the earlier values of timeKey that TimeKeys still resolves.
	pastKeys []uint32
	// clock stamps every cycle. Producers without an upstream timestamp to carry
	// forward stamp from it; upstream timestamps take precedence over it.
	clock telem.MonoClock
	// timeClock is the clock that the time of the output goes under: the clock of the
	// newest series of the primary input that has one, or with no primary the clock of
	// the calculation itself.
	timeClock uint32
	closers   closers
	// err is the first node error of the running Next call.
	err error
	// budget limits the loop iterations and function calls of each step.
	budget runtime.Budget
	join   *joinState
}

// joinState is what a calculator and its join node tell each other during a step.
type joinState struct {
	// more is true while a later cycle of the running step brings more series.
	more bool
	// missing holds each input that the join found missing during the running step,
	// once.
	missing []int
}

func (s *joinState) addMissing(missing []int) {
	for _, i := range missing {
		if !slices.Contains(s.missing, i) {
			s.missing = append(s.missing, i)
		}
	}
}

// TimeKeys gives each calculator of a graph a key of its own for the time of its output
// in the frames that the calculators of the graph share. No channel has such a key, as
// the key of a channel holds its node, which is never 0, above the low 20 bits. So a
// calculator that reads the clock takes no such time for new samples of it. The key of
// a calculation with a clock of its own is that clock, and the other keys come from the
// top of the 20 bits down. The zero value is ready to use. It is safe for concurrent
// use.
type TimeKeys struct {
	mu struct {
		sync.Mutex
		// last is the key that next returned last, or 0 before its first call.
		last uint32
		// clocks holds the clock that each key in use stands for.
		clocks map[uint32]uint32
		// own counts the calculators that use each clock of a calculation itself: more
		// than one while a changed calculation replaces the running one.
		own map[uint32]int
	}
}

// maxTimeKey is the largest key below the keys of the first node.
const maxTimeKey = 1<<20 - 1

// next returns a key that is not in use, and makes it stand for clock.
func (k *TimeKeys) next(clock uint32) uint32 {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.mu.clocks == nil {
		k.mu.clocks = make(map[uint32]uint32)
	}
	for used := true; used; _, used = k.mu.clocks[k.mu.last] {
		if k.mu.last <= 1 {
			k.mu.last = maxTimeKey + 1
		}
		k.mu.last--
	}
	k.mu.clocks[k.mu.last] = clock
	return k.mu.last
}

// take makes own, the clock of a calculation itself, stand for itself until as many
// calls of free. It returns an error when own stands for another clock.
func (k *TimeKeys) take(own uint32) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if clock, used := k.mu.clocks[own]; used && clock != own {
		return errors.Newf("time key %d is in use for clock %d", own, clock)
	}
	if k.mu.clocks == nil {
		k.mu.clocks = make(map[uint32]uint32)
	}
	if k.mu.own == nil {
		k.mu.own = make(map[uint32]int)
	}
	k.mu.clocks[own] = own
	k.mu.own[own]++
	return nil
}

// clockOf returns the clock that key stands for, or key itself when it is a clock.
func (k *TimeKeys) clockOf(key uint32) uint32 {
	if k == nil {
		return key
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if clock, ok := k.mu.clocks[key]; ok {
		return clock
	}
	return key
}

// free ends the use of each of keys that is in use.
func (k *TimeKeys) free(keys ...uint32) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, key := range keys {
		if k.mu.own[key] > 1 {
			k.mu.own[key]--
			continue
		}
		delete(k.mu.own, key)
		delete(k.mu.clocks, key)
	}
}

type Config struct {
	// Module is the compiled calculation that the calculator runs.
	//
	// [REQUIRED]
	Module compiler.Module
	// TimeKeys gives the key of the time of the output in the frame that Next returns.
	// The calculators of one graph share it, and each gives its key back when it
	// closes. Output puts the clock back. Not with History, whose Numbering has its
	// own.
	//
	// [OPTIONAL] - Defaults to nil, for the clock of the output itself.
	TimeKeys *TimeKeys
	// Now returns the wall clock the calculator stamps its cycles from.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
	// Elapsed returns the time since the calculator opened, from a clock that a step of
	// the wall clock does not move. The nodes judge their deadlines by it.
	//
	// [OPTIONAL] - Defaults to the monotonic time since Open.
	Elapsed func() telem.TimeSpan
	// Load returns the stored samples of a channel of Module.JoinInputs that the read
	// or stream may not bring. See the Load of stljoin.Config.
	//
	// [OPTIONAL]
	Load func(
		ctx context.Context,
		ch channel.Channel,
		at, before telem.TimeStamp,
		count int64,
	) ([]stljoin.Part, error)
	// Units converts the samples of each input into the unit that the calculation reads
	// it in. A sample in a unit that does not convert to it is an error of the step,
	// and the calculation does not get it.
	//
	// [OPTIONAL] - Defaults to nil, for inputs that need no conversion.
	Units *framer.UnitReader
	// History makes the calculator one of a history read.
	//
	// [OPTIONAL] - Defaults to nil, for a live calculator.
	History *History
}

// History sets which stamps of a history read get an output, and numbers the outputs.
type History struct {
	// Numbering takes the alignments of the outputs. The calculators of one read share
	// it.
	//
	// [REQUIRED]
	Numbering *Numbering
	// From is the first stamp that gets an output.
	//
	// [OPTIONAL] - Defaults to 0.
	From telem.TimeStamp
	// To is the stamp from which on no sample gets an output. Only a calculation with
	// no primary uses it.
	//
	// [OPTIONAL] - Defaults to telem.TimeStampMax.
	To telem.TimeStamp
	// Until returns the stamp up to which the read has stepped each input that it still
	// steps, or telem.TimeStampMax once it has read all of them.
	//
	// [REQUIRED]
	Until func() telem.TimeStamp
}

var _ config.Config[Config] = Config{}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Module = override.Zero(c.Module, other.Module)
	c.TimeKeys = override.Nil(c.TimeKeys, other.TimeKeys)
	c.Now = override.Nil(c.Now, other.Now)
	c.Elapsed = override.Nil(c.Elapsed, other.Elapsed)
	c.Load = override.Nil(c.Load, other.Load)
	c.Units = override.Nil(c.Units, other.Units)
	c.History = override.Nil(c.History, other.History)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NonZeroable("module", c.Module)
	if c.History != nil {
		v.Ternary("time_keys", c.TimeKeys != nil, "must be nil with history")
		v.NotNil("history.numbering", c.History.Numbering)
		v.NotNil("history.until", c.History.Until)
	}
	return v.Error()
}

// Open opens a new calculator that runs the compiled expression in cfg.Module.
//
// The calculator must be closed by calling Close() after use, or memory leaks will
// occur.
func Open(ctx context.Context, cfgs ...Config) (_ *Calculator, err error) {
	opened := time.Now()
	cfg, err := config.New(Config{
		Now:     telem.Now,
		Elapsed: func() telem.TimeSpan { return telem.TimeSpan(time.Since(opened)) },
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	if cfg.History != nil {
		cfg.TimeKeys = &cfg.History.Numbering.keys
	}
	var (
		timeKey uint32
		groups  []stlchannels.Group
		closers closers
		// A panic leaves err nil, so done tells the defer what to close.
		done bool
	)
	defer func() {
		if !done {
			cfg.TimeKeys.free(timeKey)
			err = errors.Join(err, closers.close(ctx))
		}
	}()
	if timeKey, groups, err = takeTimeKey(cfg); err != nil {
		return nil, err
	}
	cs := newCalcState(cfg.Module, groups)
	js := &joinState{}
	f, budget, err := openFactory(ctx, cfg, cs, js, &closers)
	if err != nil {
		return nil, err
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
	c := &Calculator{
		cfg:       cfg,
		scheduler: sched,
		state:     cs,
		closers:   closers,
		clock:     telem.MonoClock{Source: cfg.Now},
		timeKey:   timeKey,
		timeClock: uint32(cfg.Module.Clock),
		budget:    budget,
		join:      js,
	}
	sched.SetErrorHandler(scheduler.ErrorHandlerFunc(c.keepError))
	done = true
	return c, nil
}

// keepError keeps err as the error of the calculator when it has none.
func (c *Calculator) keepError(_ context.Context, _ string, err error) {
	if c.err == nil {
		c.err = err
	}
}

// newCalcState returns the state of the programs of mod, whose channels are in groups,
// with no node state.
func newCalcState(mod compiler.Module, groups []stlchannels.Group) calcState {
	return calcState{
		channel: stlchannels.NewProgramState(mod.Dependencies.ChannelDigests, groups),
		series:  series.NewProgramState(),
		strings: stlstrings.NewProgramState(),
	}
}

// takeTimeKey returns the key under which the calculator of cfg keeps the time of its
// clock, and its channel groups with that key in place of the clock. It takes the key
// from the TimeKeys of cfg, if there are any.
func takeTimeKey(cfg Config) (uint32, []stlchannels.Group, error) {
	clock, groups := uint32(cfg.Module.Clock), cfg.Module.Dependencies.Groups
	if cfg.TimeKeys == nil || clock == 0 {
		return clock, groups, nil
	}
	if cfg.Module.Primary == 0 {
		if err := cfg.TimeKeys.take(clock); err != nil {
			return 0, nil, err
		}
		return clock, groups, nil
	}
	timeKey := cfg.TimeKeys.next(clock)
	groups = slices.Clone(groups)
	for i, g := range groups {
		if g.Clock == clock {
			groups[i].Clock = timeKey
		}
	}
	return timeKey, groups, nil
}

// openFactory opens the factory of the nodes of the module of cfg, which run on cs, and
// adds what the caller must close to closers. js holds the state of the join.
func openFactory(
	ctx context.Context,
	cfg Config,
	cs calcState,
	js *joinState,
	closers *closers,
) (node.CompoundFactory, runtime.Budget, error) {
	var budget runtime.Budget
	f, err := newHostFactory(ctx, cs)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	if len(cfg.Module.JoinInputs) > 0 {
		var h *stljoin.Host
		if h, err = newJoinHost(cfg, js); err != nil {
			return nil, runtime.Budget{}, err
		}
		f = append(f, h)
	}
	if len(cfg.Module.WASM) > 0 {
		var mod *wasm.Module
		if mod, budget, err = openGuest(
			ctx,
			cfg.Module,
			cs,
			closers,
		); err != nil {
			return nil, runtime.Budget{}, err
		}
		f = append(f, mod)
	}
	return f, budget, nil
}

// newJoinHost returns the host of the join node of cfg.Module, which adds the inputs it
// finds missing to js.
func newJoinHost(cfg Config, js *joinState) (*stljoin.Host, error) {
	jc := stljoin.Config{
		Live:    cfg.History == nil,
		Clock:   uint32(cfg.Module.Clock),
		ClockOf: cfg.TimeKeys.clockOf,
		Missing: js.addMissing,
		More:    func() bool { return js.more },
	}
	if h := cfg.History; h != nil {
		jc.From, jc.To, jc.Until = h.From, h.To, h.Until
		jc.Give = func(
			outputs telem.Alignments,
			domains []join.Domain,
		) telem.Alignment {
			return h.Numbering.give(jc.Clock, outputs, domains)
		}
		jc.Given = h.Numbering.given
	}
	if cfg.Load != nil {
		jc.Load = loadOnce(cfg)
	}
	return stljoin.NewHost(jc)
}

// loadOnce returns the load of the join of cfg.Module, which reads each channel once.
// An expression can read a channel both as a value and in time.of, as two inputs. With
// a read for each, a sample that is stored between the two would put its time beside an
// older value.
func loadOnce(cfg Config) func(
	context.Context,
	int,
	telem.TimeStamp,
	telem.TimeStamp,
	int64,
) ([]stljoin.Part, error) {
	inputs, times := cfg.Module.JoinInputs, cfg.Module.JoinTimes
	// read holds what the first input of a channel read, until the second one takes it.
	read := make(map[channel.Key][]stljoin.Part)
	return func(
		ctx context.Context,
		i int,
		at, before telem.TimeStamp,
		count int64,
	) ([]stljoin.Part, error) {
		key := inputs[i].Key()
		parts, ok := read[key]
		delete(read, key)
		if !ok {
			var err error
			if parts, err = cfg.Load(ctx, inputs[i], at, before, count); err == nil {
				parts, err = ConvertParts(ctx, cfg.Module, cfg.Units, inputs[i], parts)
			}
			if err != nil {
				parts = nil
			}
			// The join loads the inputs in order, and never its primary.
			if key != cfg.Module.Primary && slices.ContainsFunc(
				inputs[i+1:],
				func(ch channel.Channel) bool { return ch.Key() == key },
			) {
				read[key] = parts
			}
			if err != nil {
				return nil, err
			}
		}
		if !times.Contains(i) {
			return parts, nil
		}
		stamps := make([]stljoin.Part, len(parts))
		for k, p := range parts {
			stamps[k] = stljoin.Part{Data: p.Time, Time: p.Time}
		}
		return stamps, nil
	}
}

// ConvertParts returns parts, stored samples of ch whose stamps rise, as a calculator
// of mod takes them: in the unit of r, or as stored when r is nil, and then in the data
// type that mod reads. It returns only those after the last one that does not convert.
// Of a part that holds a sample that the data type does not, it keeps the last one at
// most.
func ConvertParts(
	ctx context.Context,
	mod compiler.Module,
	r *framer.UnitReader,
	ch channel.Channel,
	parts []stljoin.Part,
) ([]stljoin.Part, error) {
	dt := channel.TypeOf(ch, mod.Calculation.Units)
	kept := make([]stljoin.Part, 0, len(parts))
	for _, p := range parts {
		if r != nil {
			fr, mixed, err := r.ConvertStrict(ctx, frame.NewUnary(ch.Key(), p.Data))
			if err != nil {
				return nil, err
			}
			if len(mixed) > 0 {
				kept = kept[:0]
				continue
			}
			p.Data = fr.RawSeriesAt(0)
		}
		data, err := telem.Convert(p.Data, dt)
		if err != nil {
			kept = kept[:0]
			p = stljoin.Part{Data: p.Data.Last(), Time: p.Time.Last()}
			if data, err = telem.Convert(p.Data, dt); err != nil {
				continue
			}
		}
		kept = append(kept, stljoin.Part{Data: data, Time: p.Time})
	}
	return kept, nil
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
	timeMod, err := stltime.NewHost(ctx, nil, nil, cs.channel, nil)
	if err != nil {
		return nil, err
	}
	return node.CompoundFactory{
		channelMod,
		timeMod,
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
	compiled, err := wasmRT.CompileModule(ctx, mod.WASM)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	hostRT := wasm.ImportedOnly(wasmRT, compiled)
	statefulMod, err := stateful.NewHost(ctx, hostRT, cs.series, cs.strings)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	if _, err = series.NewHost(ctx, hostRT, cs.series, cs.strings); err != nil {
		return nil, runtime.Budget{}, err
	}
	stringsMod, err := stlstrings.NewHost(ctx, hostRT, cs.strings, nil)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	if _, err = stlmath.NewHost(ctx, hostRT); err != nil {
		return nil, runtime.Budget{}, err
	}
	errorsMod, err := stlerrors.NewHost(ctx, hostRT, nil)
	if err != nil {
		return nil, runtime.Budget{}, err
	}
	guest, err := wasmRT.InstantiateModule(ctx, compiled, wazero.NewModuleConfig())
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
		Series:        cs.series,
		Channels:      cs.channel,
		NodeKeySetter: statefulMod,
		BatchCapacity: wasm.DefaultBatchCapacity,
		InputsJoined:  len(mod.JoinInputs) > 0,
	}, budget, nil
}

func (c *Calculator) WriteTo() channel.Keys {
	return c.cfg.Module.Dependencies.Writes.Slice()
}

func (c *Calculator) ReadFrom() channel.Keys {
	return c.cfg.Module.Dependencies.Reads.Slice()
}

func (c *Calculator) Channel() channel.Channel { return c.cfg.Module.Channel }

// Module returns the compiled calculation that the calculator runs.
func (c *Calculator) Module() compiler.Module { return c.cfg.Module }

// String returns a human-readable representation of the calculator including channel
// properties like name, key, index, data type, and dependency count.
func (c *Calculator) String() string {
	ch := c.cfg.Module.Channel
	return fmt.Sprintf("%s (key=%d type=%s deps=%d)",
		ch.Handle,
		ch.Key(),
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
	input, err := c.convertUnits(ctx, input)
	if err != nil {
		return framer.Frame{}, false, err
	}
	c.state.channel.Ingest(input.ToStorage())
	c.followPrimary(input, output)
	c.budget.Reset()
	c.join.missing = c.join.missing[:0]
	var (
		ofr         = output.ToStorage()
		currChanged bool
		changed     bool
		// The join finds the usual gap between the frames of an input by the elapsed
		// time, so each series of a frame has the same one.
		elapsed = c.cfg.Elapsed()
	)
	for cycles := uint64(1); ; cycles++ {
		cycle := node.Cycle{
			Now:     c.clock.Now(),
			Elapsed: elapsed,
			Reason:  node.ReasonChannelInput,
		}
		// A cycle takes one series of each input, and one with no output can still have
		// taken samples that wait for another input.
		c.join.more = cycles < c.state.channel.MostAdded()
		c.clock.Advance(c.scheduler.Next(ctx, cycle))
		var highest telem.TimeStamp
		flushedFrom := len(ofr.RawKeys())
		ofr, highest, currChanged = c.state.channel.Flush(ofr, cycle.Now)
		c.stampOutput(ofr, flushedFrom)
		c.clock.Advance(highest)
		// Clear series and strings after every flush: each iteration can create new
		// WASM handles, and stale handles would accumulate.
		c.state.series.Clear()
		c.state.strings.Clear()
		changed = changed || currChanged
		if !currChanged && !c.join.more && c.scheduler.NextDeadline() > elapsed {
			break
		}
	}
	// ClearReads runs even when nothing changed, or consumed series accumulate in
	// channel.reads while a required input channel sends no data.
	c.state.channel.ClearReads()
	err = c.err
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

// convertUnits returns fr with each input of the calculation in the unit that it reads
// it in. It leaves out the samples that do not convert, and keeps their error.
func (c *Calculator) convertUnits(
	ctx context.Context,
	fr framer.Frame,
) (framer.Frame, error) {
	if c.cfg.Units == nil {
		return fr, nil
	}
	fr, mixed, err := c.cfg.Units.ConvertStrict(ctx, fr)
	if len(mixed) > 0 {
		c.keepError(ctx, "", mixed[0])
	}
	return fr, err
}

// wait returns the time until c has a step to do with no new input, and false when it
// has none: a join with no primary passes the samples that wait for an input once that
// input has stopped.
func (c *Calculator) wait() (telem.TimeSpan, bool) {
	at := c.scheduler.NextDeadline()
	if at == telem.TimeSpanMax {
		return 0, false
	}
	return max(at-c.cfg.Elapsed(), 0), true
}

// followPrimary moves the time of the output to the clock of the newest series of the
// primary input in fr that has one. A channel can change clocks between series, as when
// another writer takes it over. graph is the frame that the calculators of the graph
// share.
func (c *Calculator) followPrimary(fr, graph framer.Frame) {
	if c.cfg.Module.Primary == 0 {
		return
	}
	for i, key := range slices.Backward(fr.RawKeys()) {
		if key != c.cfg.Module.Primary || fr.ShouldExcludeRaw(i) {
			continue
		}
		on := fr.RawSeriesAt(i).Clock
		if on == 0 {
			continue
		}
		if clock := c.cfg.TimeKeys.clockOf(on); clock != c.timeClock {
			c.timeClock = clock
			c.moveTimeKey(graph)
			c.state.channel.SetClock(uint32(c.cfg.Module.Channel.Key()), c.timeKey)
		}
		return
	}
}

// moveTimeKey gives the time of the output a key that stands for timeClock. It frees
// each earlier key that no series of graph has as its clock.
func (c *Calculator) moveTimeKey(graph framer.Frame) {
	keys := c.cfg.TimeKeys
	if keys == nil {
		c.timeKey = c.timeClock
		return
	}
	if c.timeKey != 0 {
		c.pastKeys = append(c.pastKeys, c.timeKey)
	}
	inUse := make(set.Set[uint32])
	for _, s := range graph.Entries() {
		inUse.Add(s.Clock)
	}
	c.pastKeys = slices.DeleteFunc(c.pastKeys, func(key uint32) bool {
		if inUse.Contains(key) {
			return false
		}
		keys.free(key)
		return true
	})
	c.timeKey = keys.next(c.timeClock)
}

// stampOutput gives the series of fr from index from on, which the calculation wrote,
// the key of their time as their clock, and the unit that the calculation writes its
// output channel in.
func (c *Calculator) stampOutput(fr telem.Frame[uint32], from int) {
	output := c.cfg.Module.Channel.Key()
	for i := from; i < len(fr.RawKeys()); i++ {
		s := fr.RawSeriesAt(i)
		s.Clock = c.timeKey
		if fr.RawKeyAt(i) == uint32(output) {
			s.Unit = c.cfg.Module.Dependencies.Units[output]
		}
		fr.SetRawSeriesAt(i, s)
	}
}

// Close releases the resources of the calculator on ctx.
func (c *Calculator) Close(ctx context.Context) error {
	c.cfg.TimeKeys.free(append(c.pastKeys, c.timeKey)...)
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
