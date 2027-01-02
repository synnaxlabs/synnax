// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package compiler compiles the expression of a calculated channel into an Arc module
// that the calculation runtime runs.
package compiler

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	arcunits "github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	arcjoin "github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/arc/parser"
	stlchannels "github.com/synnaxlabs/arc/stl/channels"
	stljoin "github.com/synnaxlabs/arc/stl/join"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	calculation "github.com/synnaxlabs/synnax/pkg/service/calculation/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/config"
	xmsgpack "github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// PickedClock stands in Config.Clocks for the clocks that storage picks for the
// segments of a stored channel. It names no channel.
const PickedClock channel.Key = math.MaxUint32

// OwnClock returns the clock that a calculation with the given output has for itself:
// one that reads several channels, at least one of them with a clock, and names none of
// them as its primary input. It is no key of a channel, since it holds no node.
func OwnClock(output channel.Key) channel.Key { return channel.Key(output.LocalKey()) }

// IsOwnClock returns true when clock is one that OwnClock returns.
func IsOwnClock(clock channel.Key) bool { return clock != 0 && clock.Lease() == 0 }

// Config configures a calculation compilation.
type Config struct {
	// ChannelService builds the symbol resolver used to analyze the expression and
	// looks up channel metadata for the compiled state config.
	//
	// [REQUIRED]
	ChannelService *channel.Service
	// Channel is the output channel of Calculation.
	//
	// [REQUIRED]
	Channel channel.Channel
	// Calculation is the calculation to compile.
	//
	// [REQUIRED]
	Calculation calculation.Calculation
	// Clocks holds the clock of reads of Calculation, as calculation.Service.Clocks
	// returns them. A read with a clock of zero pairs by arrival, since nothing stores
	// its stamps. A calculation that a stored channel times has PickedClock. A read
	// with no entry has no clock.
	//
	// [OPTIONAL]
	Clocks map[channel.Key]channel.Key
	// Changes are changes of channels that the store does not have. The calculation
	// compiles as if it had them, so its output has the type of the expression, as the
	// Core then gives it.
	//
	// [OPTIONAL]
	Changes channel.Changes
}

var _ config.Config[Config] = Config{}

func (c Config) Override(other Config) Config {
	c.Channel = other.Channel
	c.Calculation = other.Calculation
	c.ChannelService = override.Nil(c.ChannelService, other.ChannelService)
	c.Clocks = override.Nil(c.Clocks, other.Clocks)
	c.Changes = override.Slice(c.Changes, other.Changes)
	return c
}

func (c Config) Validate() error {
	v := validate.New()
	v.NonZero("channel.key", c.Channel.Key())
	v.Ternaryf(
		"calculation.output",
		c.Calculation.Output != c.Channel.Key(),
		"must be the key of the channel",
	)
	v.NotNil("channel_service", c.ChannelService)
	return v.Error()
}

const (
	calculationKey = "calculation"
	convertKey     = "convert"
	writeKey       = "write"
	joinKey        = "join"
)

// outputType returns the type of the output of the calculation of cfg, which result
// analyzes: the expression's type, or the output channel's when they differ. An
// expression with a unit gives the unit of the output channel when that has one, so a
// result in psi converts to a channel in bar. With a derivative, the rate converts.
func outputType(cfg Config, result AnalysisResult) types.Type {
	if cfg.Channel.DataType != result.ChanDataType {
		return types.FromTelem(cfg.Channel.DataType)
	}
	t := result.ExpressionReturnType
	if t.Unit == nil || HasDerivative(cfg.Calculation.Operations) {
		return t
	}
	_, unit := channel.UnitOf(cfg.Channel, cfg.Calculation.Units)
	if in := arcunits.In(t, unit); in.Unit != nil {
		return in
	}
	return t
}

// rateOf returns the type that the derivatives of ops give for a value of the type t,
// or t when ops holds none.
func rateOf(t types.Type, ops []calculation.Operation) types.Type {
	for _, op := range ops {
		if _, ok := op.Variant.(calculation.DerivativeOperation); ok {
			t = types.WithUnit(types.F64(), types.UnitPer(t.Unit, types.ReadUnit("s")))
		}
	}
	return t
}

// Check compiles the calculation of cfg, which result analyzes, against snap, as
// Compile does without its retries, and returns the compile error.
func Check(
	ctx context.Context,
	snap gorp.Snapshot,
	result AnalysisResult,
	cfgs ...Config,
) error {
	cfg, err := config.New(Config{}, cfgs...)
	if err != nil {
		return err
	}
	_, err = compileAnalyzed(ctx, snap, cfg, consistentSymbols(snap, cfg), result)
	return err
}

// Module is the compiled output for a single calculated channel, ready for
// execution by the framer's calculator runtime.
type Module struct {
	// Dependencies describes the channels read and written by this calculation.
	Dependencies runtime.Dependencies
	// Program is the compiled Arc program containing WASM bytecode.
	arc.Program
	// Channel is the calculated channel this module was compiled for.
	Channel channel.Channel
	// Calculation is the calculation this module was compiled from.
	Calculation calculation.Calculation
	// JoinInputs holds the channel of each input of the module's join node, in input
	// order, or nothing when the module has no join node.
	JoinInputs []channel.Channel
	// JoinTimes holds the position in JoinInputs of each input that takes the stamps of
	// its channel as its samples.
	JoinTimes set.Set[int]
	// Clock is the clock that the time of Channel starts on: that of Primary, or with
	// no Primary what OwnClock returns. It is zero when the inputs pair by arrival, or
	// when Primary is on a clock that storage picks.
	Clock channel.Key
	// Primary is the one input of the calculation, or the one that it names, whose
	// stamps time Channel. Each output takes the clock of the series of Primary it came
	// from. It is zero when Channel has a clock of its own, or none.
	Primary channel.Key
}

// SameCode reports whether m and other compute the same values from the same samples.
// The names of their channels can differ.
func (m Module) SameCode(other Module) bool { return bytes.Equal(m.WASM, other.WASM) }

// CompileIn compiles the calculation of cfg against snap, as Compile does without its
// retries.
func CompileIn(
	ctx context.Context,
	snap gorp.Snapshot,
	cfgs ...Config,
) (Module, error) {
	cfg, err := config.New(Config{}, cfgs...)
	if err != nil {
		return Module{}, err
	}
	return compile(ctx, snap, cfg, consistentSymbols(snap, cfg), nil)
}

// consistentSymbols returns the resolver of the channels that the calculation of cfg
// reads through snap.
func consistentSymbols(snap gorp.Snapshot, cfg Config) arc.SymbolResolver {
	return resolver.NewConsistent(
		resolver.WithChanges(
			resolver.New(
				cfg.ChannelService,
				snap,
				cfg.Channel.Project,
				cfg.Calculation.Units...,
			),
			cfg.Changes,
			cfg.Calculation.Units...,
		),
	)
}

// Compile builds a full execution Module for the given calculated channel. The module
// includes WASM bytecode, an execution graph with operation nodes, and the channel
// dependencies the calculation reads from and writes to. It reads db as
// resolver.CompileConsistent describes.
func Compile(ctx context.Context, db *gorp.DB, cfgs ...Config) (Module, error) {
	cfg, err := config.New(Config{}, cfgs...)
	if err != nil {
		return Module{}, err
	}
	return resolver.CompileConsistent(ctx, db, func(
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
	) (Module, error) {
		return compile(
			ctx,
			snap,
			cfg,
			resolver.WithChanges(
				resolver.NewChecked(
					cfg.ChannelService,
					snap,
					cfg.Channel.Project,
					lookups,
					cfg.Calculation.Units...,
				),
				cfg.Changes,
				cfg.Calculation.Units...,
			),
			lookups,
		)
	})
}

func addNode(g *arc.Graph, key, typ string, inputs xmsgpack.EncodedJSON) {
	g.Nodes = append(g.Nodes, graph.Node{Key: key})
	if inputs == nil {
		inputs = xmsgpack.EncodedJSON{}
	}
	inputs["type"] = typ
	g.Inputs[key] = inputs
}

func addEdge(g *arc.Graph, source, target ir.Handle) {
	g.Edges = append(g.Edges, graph.Edge{Source: source, Target: target})
}

// HasDerivative reports whether ops holds a derivative.
func HasDerivative(ops []calculation.Operation) bool {
	return slices.ContainsFunc(ops, func(op calculation.Operation) bool {
		_, ok := op.Variant.(calculation.DerivativeOperation)
		return ok
	})
}

// operationNode returns the node type of op and its window, which is zero for an
// operation with none.
func operationNode(op calculation.Operation) (string, calculation.Window) {
	switch v := op.Variant.(type) {
	case calculation.MinOperation:
		return string(calculation.MinOperationType), v.Window
	case calculation.MaxOperation:
		return string(calculation.MaxOperationType), v.Window
	case calculation.AvgOperation:
		return string(calculation.AvgOperationType), v.Window
	case calculation.DerivativeOperation:
		return string(calculation.DerivativeOperationType), calculation.Window{}
	default:
		panic(fmt.Sprintf("operation of unknown variant %T", op.Variant))
	}
}

// addConversion adds a function to g that converts a value of the type from to the unit
// of the type to, and connects it to the write node.
func addConversion(g *arc.Graph, from, to types.Type) {
	g.Functions = append(g.Functions, ir.Function{
		Key:     convertKey,
		Inputs:  types.Params{{Name: ir.DefaultInputParam, Type: from}},
		Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: to}},
		Body:    ir.Body{Raw: parser.WrapBlock("return " + ir.DefaultInputParam)},
	})
	addNode(g, convertKey, convertKey, nil)
	addEdge(
		g,
		ir.Handle{Node: convertKey, Param: ir.DefaultOutputParam},
		ir.Handle{Node: writeKey, Param: ir.DefaultInputParam},
	)
}

// addOperations chains ops between the calculation node of g and target, or connects
// the two nodes directly when ops is empty.
func addOperations(g *arc.Graph, ops []calculation.Operation, target string) {
	if len(ops) == 0 {
		addEdge(
			g,
			ir.Handle{Node: calculationKey, Param: ir.DefaultOutputParam},
			ir.Handle{Node: target, Param: ir.DefaultInputParam},
		)
		return
	}
	for i, o := range ops {
		key := fmt.Sprintf("op_%d", i)
		typ, w := operationNode(o)
		cfg := xmsgpack.EncodedJSON{}
		if w.Duration != nil {
			cfg["duration"] = *w.Duration
		}
		addNode(g, key, typ, cfg)
		if w.Reset != nil {
			resetKey := fmt.Sprintf("on_reset_%d", *w.Reset)
			addNode(g, resetKey, "on", xmsgpack.EncodedJSON{"channel": *w.Reset})
			addEdge(
				g,
				ir.Handle{Node: resetKey, Param: ir.DefaultOutputParam},
				ir.Handle{Node: key, Param: "reset"},
			)
		}
		if i == 0 {
			addEdge(
				g,
				ir.Handle{Node: calculationKey, Param: ir.DefaultOutputParam},
				ir.Handle{Node: key, Param: ir.DefaultInputParam},
			)
		}
		nextKey := fmt.Sprintf("op_%d", i+1)
		if i == len(ops)-1 {
			nextKey = target
		}
		addEdge(
			g,
			ir.Handle{Node: key, Param: ir.DefaultOutputParam},
			ir.Handle{Node: nextKey, Param: ir.DefaultInputParam},
		)
	}
}

// input is a channel that the expression of a calculation reads, with the parameter of
// the calculation function that takes its samples.
type input struct {
	channel channel.Channel
	param   types.Param
	// times is true when the input takes the stamps of the channel, not its samples.
	times bool
}

// inputsOf returns the channels that the calculation of cfg, which result analyzes,
// reads, in the order of their first use in its expression.
func inputsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg Config,
	symbols arc.SymbolResolver,
	result AnalysisResult,
) ([]input, error) {
	if len(result.TextOrder) == 0 {
		return nil, nil
	}
	chs := make([]channel.Channel, 0, len(result.TextOrder))
	if err := cfg.ChannelService.NewRetrieve().
		Where(channel.MatchKeys(result.TextOrder...)).
		Entries(&chs).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	byKey := lo.KeyBy(chs, channel.Channel.Key)
	inputs := make([]input, len(result.TextOrder))
	for i, k := range result.TextOrder {
		sym, err := symbols.Resolve(ctx, result.Reads[uint32(k)])
		if err != nil {
			return nil, err
		}
		inputs[i] = input{
			channel: byKey[k],
			param:   types.Param{Name: sym.Name, Type: *sym.Type.Elem},
		}
	}
	return inputs, nil
}

// joinOf returns the symbol of the join node that pairs inputs by sample time, or nil
// when the calculation of cfg pairs them with no join node: when it reads one channel,
// or none of its channels has a clock, so its inputs pair by arrival, live only. A
// stored channel has a clock, since the clocks of its segments time it. Another channel
// has the clock that cfg.Clocks holds for it. The join has no primary when the
// calculation names none of inputs as its primary.
func joinOf(cfg Config, inputs []input) *symbol.Symbol {
	clocked := func(in input) bool { return clockedInput(cfg, in) }
	if channelCount(inputs) < 2 || !slices.ContainsFunc(inputs, clocked) {
		return nil
	}
	var (
		dataTypes = make([]types.Type, len(inputs))
		arrival   = make([]bool, len(inputs))
	)
	for i, in := range inputs {
		dataTypes[i], arrival[i] = in.param.Type, !clocked(in)
	}
	return stljoin.Symbol(dataTypes, arrival, primaryOf(cfg, inputs))
}

// channelCount returns the number of channels that inputs read.
func channelCount(inputs []input) int {
	return len(
		lo.UniqBy(inputs, func(in input) channel.Key { return in.channel.Key() }),
	)
}

// clockedInput returns true when in has stamps that can time a calculation: it is
// stored, or cfg.Clocks holds a clock for it.
func clockedInput(cfg Config, in input) bool {
	return !in.channel.Virtual || cfg.Clocks[in.channel.Key()] != 0
}

// primaryOf returns the position of the primary input of the calculation of cfg among
// inputs, or join.Automatic when it names none of them.
func primaryOf(cfg Config, inputs []input) int {
	for i, in := range inputs {
		if p := cfg.Calculation.Primary; p != nil && in.channel.Key() == *p {
			return i
		}
	}
	return arcjoin.Automatic
}

// timingOf returns the clock and the primary input that time the output of the
// calculation of cfg, which reads inputs and pairs them with join, as Module describes
// them. It returns false when the inputs pair by arrival, or when the primary has no
// stamps of its own.
func timingOf(
	cfg Config,
	inputs []input,
	join *symbol.Symbol,
) (clock, primary channel.Key, ok bool) {
	at := 0
	if join != nil {
		at = primaryOf(cfg, inputs)
	} else if channelCount(inputs) != 1 {
		return 0, 0, false
	}
	if at == arcjoin.Automatic {
		return OwnClock(cfg.Channel.Key()), 0, true
	}
	in := inputs[at]
	if !clockedInput(cfg, in) {
		return 0, 0, false
	}
	if clock = cfg.Clocks[in.channel.Key()]; clock == PickedClock {
		clock = 0
	}
	return clock, in.channel.Key(), true
}

// addReads adds an input to the calculation function of g for each of inputs, fed by a
// node that reads its channel, or its stamps for an input of times. When join is not
// nil, a join node of that symbol sits between the read nodes and the function.
func addReads(g *arc.Graph, inputs []input, join *symbol.Symbol) {
	if join != nil {
		addNode(g, joinKey, join.Name, nil)
	}
	for i, in := range inputs {
		g.Functions[0].Inputs = append(g.Functions[0].Inputs, in.param)
		key, typ := fmt.Sprintf("read_%d", in.channel.Key()), "on"
		if in.times {
			key, typ = in.param.Name, timeOfNode
		}
		addNode(g, key, typ, xmsgpack.EncodedJSON{"channel": in.channel.Key()})
		source := ir.Handle{Node: key, Param: ir.DefaultOutputParam}
		if join != nil {
			addEdge(
				g,
				source,
				ir.Handle{Node: joinKey, Param: join.Type.Inputs[i].Name},
			)
			source = ir.Handle{Node: joinKey, Param: join.Type.Outputs[i].Name}
		}
		addEdge(g, source, ir.Handle{Node: calculationKey, Param: in.param.Name})
	}
}

func compile(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg Config,
	symbols arc.SymbolResolver,
	lookups *resolver.Lookups,
) (Module, error) {
	result, err := NewAnalyzer(
		resolver.ForEvery(symbols),
		snap,
	).WithChannels(cfg.ChannelService, lookups).
		AnalyzeExpression(
			ctx,
			cfg.Channel,
			cfg.Calculation.Expression,
			HasDerivative(cfg.Calculation.Operations),
			cfg.Calculation.Units,
			cfg.Calculation.Reads...,
		)
	if err != nil {
		return Module{}, err
	}
	return compileAnalyzed(ctx, snap, cfg, symbols, result)
}

// joinInputs returns the channel of each of inputs, and the positions of the ones that
// time the output, or nil when none does.
func joinInputs(inputs []input) ([]channel.Channel, set.Set[int]) {
	channels := make([]channel.Channel, len(inputs))
	var times set.Set[int]
	for i, in := range inputs {
		channels[i] = in.channel
		if in.times {
			if times == nil {
				times = make(set.Set[int])
			}
			times.Add(i)
		}
	}
	return channels, times
}

// compileAnalyzed compiles the calculation of cfg, which result analyzes.
func compileAnalyzed(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg Config,
	symbols arc.SymbolResolver,
	result AnalysisResult,
) (Module, error) {
	if len(cfg.Changes) > 0 && cfg.Channel.DataType != result.ChanDataType {
		cfg.Channel.DataType = result.ChanDataType
		symbols = resolver.WithChanges(
			symbols, channel.Changes{{Next: cfg.Channel}}, cfg.Calculation.Units...,
		)
	}
	g := newGraph(cfg, outputType(cfg, result))
	inputs, err := inputsOf(ctx, snap, cfg, symbols, result)
	if err != nil {
		return Module{}, err
	}
	lowering, err := lowerTimeOf(ctx, cfg, result, inputs)
	if err != nil {
		return Module{}, err
	}
	g.Functions[0].Body.Raw = parser.WrapBlock(lowering.expression)
	inputs = lowering.inputs
	join := joinOf(cfg, inputs)
	addReads(&g, inputs, join)
	var extra []*symbol.Symbol
	if join != nil {
		extra = append(extra, join)
	}
	program, err := arc.CompileGraph(ctx, g, newRoot(symbols, extra...))
	if err != nil {
		return Module{}, err
	}
	deps, err := runtime.NewDependencies(
		ctx,
		snap,
		cfg.ChannelService,
		program,
		cfg.Calculation.Units...,
	)
	if err != nil {
		return Module{}, err
	}
	clock, primary, ok := timingOf(cfg, inputs, join)
	if ok {
		deps = timeOutput(deps, cfg.Channel.Key(), clock)
	}
	mod := Module{
		Channel:      cfg.Channel,
		Calculation:  cfg.Calculation,
		Dependencies: deps,
		Program:      program,
		Clock:        clock,
		Primary:      primary,
	}
	if join != nil {
		mod.JoinInputs, mod.JoinTimes = joinInputs(inputs)
	}
	return mod, nil
}

// newGraph returns the graph that computes the calculation of cfg, whose expression has
// the type output, and writes its channel. It does not hold the reads.
func newGraph(cfg Config, output types.Type) arc.Graph {
	g := arc.Graph{
		Functions: ir.Functions{
			ir.Function{
				Key: calculationKey,
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: output},
				},
				Body: ir.Body{Raw: parser.WrapBlock(cfg.Calculation.Expression)},
			},
		},
		Inputs: map[string]xmsgpack.EncodedJSON{},
	}
	addNode(&g, calculationKey, calculationKey, nil)
	addNode(&g, writeKey, writeKey, xmsgpack.EncodedJSON{"channel": cfg.Channel.Key()})
	target := writeKey
	if HasDerivative(cfg.Calculation.Operations) {
		_, unit := channel.UnitOf(cfg.Channel, cfg.Calculation.Units)
		rate := rateOf(output, cfg.Calculation.Operations)
		to := arcunits.In(types.F64(), unit)
		if rate.Unit != nil && to.Unit != nil {
			target = convertKey
			addConversion(&g, rate, to)
		}
	}
	addOperations(&g, cfg.Calculation.Operations, target)
	return g
}

// timeOutput returns deps with output, the one write of deps, in a group of its own on
// clock, so the program sends the time of output under clock. A group on clock zero
// sends no time until the calculator sets its clock. The writes of deps do not change,
// so no writer of the module opens clock.
func timeOutput(
	deps runtime.Dependencies,
	output, clock channel.Key,
) runtime.Dependencies {
	deps.Groups = []stlchannels.Group{
		{Channels: []uint32{uint32(output)}, Clock: uint32(clock)},
	}
	return deps
}
