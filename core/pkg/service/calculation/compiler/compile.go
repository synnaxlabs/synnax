// Copyright 2026 Synnax Labs, Inc.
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
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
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
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// PickedClock stands in Config.Clocks for the clocks that storage picks for the
// segments of a stored channel with no index. It names no channel.
const PickedClock channel.Key = math.MaxUint32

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
	// its stamps. A calculation that a stored channel with no index times has
	// PickedClock. A read with no entry has the clock of its index.
	//
	// [OPTIONAL]
	Clocks map[channel.Key]channel.Key
}

var _ config.Config[Config] = Config{}

func (c Config) Override(other Config) Config {
	c.Channel = other.Channel
	c.Calculation = other.Calculation
	c.ChannelService = override.Nil(c.ChannelService, other.ChannelService)
	c.Clocks = override.Nil(c.Clocks, other.Clocks)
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
	writeKey       = "write"
	joinKey        = "join"
)

// PreProcess compiles the expression of the calculation to discover channel references
// and infer output types without building the full execution graph. It looks up
// channels in snap.
func PreProcess(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg Config,
) (arc.Program, error) {
	return preProcess(
		ctx,
		snap,
		cfg,
		resolver.NewConsistent(resolver.New(cfg.ChannelService, snap)),
	)
}

func preProcess(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg Config,
	symbols arc.SymbolResolver,
) (arc.Program, error) {
	parserCfg := parser.Config{
		AllowDashedNames: resolver.AllowDashedNames(cfg.ChannelService),
	}
	ana := NewAnalyzer(symbols, snap, parserCfg).WithChannels(cfg.ChannelService, nil)
	result, err := ana.AnalyzeExpression(
		ctx,
		cfg.Channel,
		cfg.Calculation.Expression,
		HasDerivative(cfg.Calculation.Operations),
		cfg.Calculation.Reads...,
	)
	if err != nil {
		return arc.Program{}, err
	}
	fn := ir.Function{
		Key: calculationKey,
		Outputs: types.Params{
			{Name: ir.DefaultOutputParam, Type: outputType(cfg, result)},
		},
		Body: ir.Body{Raw: parser.WrapBlock(cfg.Calculation.Expression)},
	}
	g := arc.Graph{Functions: ir.Functions{fn}}
	return arc.CompileGraph(ctx, g, newRoot(symbols, parserCfg),
		arc.WithAllowDashedNames(parserCfg.AllowDashedNames))
}

// outputType returns the type of the output of the calculation of cfg, which result
// analyzes: the expression's type, or the output channel's when they differ.
func outputType(cfg Config, result AnalysisResult) types.Type {
	if cfg.Channel.DataType != result.ChanDataType {
		return types.FromTelem(cfg.Channel.DataType)
	}
	return result.ExpressionReturnType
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
	_, err = compileAnalyzed(
		ctx,
		snap,
		cfg,
		resolver.NewConsistent(resolver.New(cfg.ChannelService, snap)),
		result,
	)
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
	// Clock is the clock that the time of Channel starts on: the index of the stored
	// channel at the end of its chain of primary inputs, or zero when its inputs pair
	// by arrival or that channel has no index.
	Clock channel.Key
	// Primary is the input whose stamps time Channel, or zero when its inputs pair by
	// arrival. Each output takes the clock of the series of Primary it came from.
	Primary channel.Key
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
			resolver.NewChecked(cfg.ChannelService, snap, lookups),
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

// addOperations chains ops between the calculation and write nodes of g, or connects
// the two nodes directly when ops is empty.
func addOperations(g *arc.Graph, ops []calculation.Operation) {
	if len(ops) == 0 {
		addEdge(
			g,
			ir.Handle{Node: calculationKey, Param: ir.DefaultOutputParam},
			ir.Handle{Node: writeKey, Param: ir.DefaultInputParam},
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
			nextKey = writeKey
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
// stored channel has a clock, even with no index, since the clocks of its segments time
// it. Another channel has the clock that cfg.Clocks holds for it, or else the clock of
// its index. It returns an error that names the calculation when the calculation has no
// primary input among inputs.
func joinOf(cfg Config, inputs []input) (*symbol.Symbol, error) {
	clocked := func(in input) bool { return clockedInput(cfg, in) }
	if len(inputs) < 2 || !slices.ContainsFunc(inputs, clocked) {
		return nil, nil
	}
	primary := primaryOf(cfg, inputs)
	if primary < 0 {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"calculation %s reads %d channels and has no primary input among them",
			cfg.Channel.Name,
			channelCount(inputs),
		)
	}
	var (
		dataTypes = make([]types.Type, len(inputs))
		arrival   = make([]bool, len(inputs))
	)
	for i, in := range inputs {
		dataTypes[i], arrival[i] = in.param.Type, !clocked(in)
	}
	return stljoin.Symbol(dataTypes, arrival, primary), nil
}

// channelCount returns the number of channels that inputs read.
func channelCount(inputs []input) int {
	return len(
		lo.UniqBy(inputs, func(in input) channel.Key { return in.channel.Key() }),
	)
}

// joinOfChannels returns the join node of inputs as joinOf does, or nil when inputs
// read one channel: its samples and its stamps come from the same series.
func joinOfChannels(cfg Config, inputs []input) (*symbol.Symbol, error) {
	if channelCount(inputs) < 2 {
		return nil, nil
	}
	return joinOf(cfg, inputs)
}

// clockedInput returns true when in has stamps that can time a calculation: it is
// stored, or clockOf returns a clock for it.
func clockedInput(cfg Config, in input) bool {
	return !in.channel.Virtual || clockOf(cfg, in) != 0
}

// clockOf returns the clock of in: the clock that cfg.Clocks holds for it, or else its
// index.
func clockOf(cfg Config, in input) channel.Key {
	if clock, ok := cfg.Clocks[in.channel.Key()]; ok {
		return clock
	}
	return in.channel.Index()
}

// primaryOf returns the position of the primary input of the calculation of cfg among
// inputs, or -1 when inputs does not hold it.
func primaryOf(cfg Config, inputs []input) int {
	p := cfg.Calculation.Primary
	if p == nil {
		return -1
	}
	return slices.IndexFunc(inputs, func(in input) bool {
		return in.channel.Key() == *p
	})
}

// timingInput returns the input whose stamps time the output of the calculation of cfg,
// which reads inputs and pairs them with join: an input of its one channel, or its
// primary input when join is not nil. It returns false when the inputs pair by arrival,
// or when that input has no stamps of its own.
func timingInput(cfg Config, inputs []input, join *symbol.Symbol) (input, bool) {
	var in input
	switch {
	case join != nil:
		in = inputs[primaryOf(cfg, inputs)]
	case channelCount(inputs) == 1:
		in = inputs[0]
	default:
		return input{}, false
	}
	return in, clockedInput(cfg, in)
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
	result, err := NewAnalyzer(symbols, snap, parser.Config{
		AllowDashedNames: resolver.AllowDashedNames(cfg.ChannelService),
	}).WithChannels(cfg.ChannelService, lookups).AnalyzeExpression(
		ctx,
		cfg.Channel,
		cfg.Calculation.Expression,
		HasDerivative(cfg.Calculation.Operations),
		cfg.Calculation.Reads...,
	)
	if err != nil {
		return Module{}, err
	}
	return compileAnalyzed(ctx, snap, cfg, symbols, result)
}

// compileAnalyzed compiles the calculation of cfg, which result analyzes.
func compileAnalyzed(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg Config,
	symbols arc.SymbolResolver,
	result AnalysisResult,
) (Module, error) {
	g := arc.Graph{
		Functions: ir.Functions{
			ir.Function{
				Key: calculationKey,
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: outputType(cfg, result)},
				},
				Body: ir.Body{Raw: parser.WrapBlock(cfg.Calculation.Expression)},
			},
		},
		Inputs: map[string]xmsgpack.EncodedJSON{},
	}
	addNode(&g, calculationKey, calculationKey, nil)
	addNode(&g, writeKey, writeKey, xmsgpack.EncodedJSON{"channel": cfg.Channel.Key()})
	addOperations(&g, cfg.Calculation.Operations)
	inputs, err := inputsOf(ctx, snap, cfg, symbols, result)
	if err != nil {
		return Module{}, err
	}
	lowering, err := lowerTimeOf(ctx, cfg, result, inputs)
	if err != nil {
		return Module{}, err
	}
	g.Functions[0].Body.Raw = parser.WrapBlock(lowering.expression)
	inputs = slices.Concat(lowering.values, lowering.times)
	join, err := joinOfChannels(cfg, inputs)
	if err != nil {
		return Module{}, err
	}
	addReads(&g, inputs, join)
	parserCfg := parser.Config{
		AllowDashedNames: resolver.AllowDashedNames(cfg.ChannelService),
	}
	var extra []*symbol.Symbol
	if join != nil {
		extra = append(extra, join)
	}
	program, err := arc.CompileGraph(
		ctx,
		g,
		newRoot(symbols, parserCfg, extra...),
		arc.WithAllowDashedNames(parserCfg.AllowDashedNames),
	)
	if err != nil {
		return Module{}, err
	}
	deps, err := runtime.NewDependencies(ctx, snap, cfg.ChannelService, program)
	if err != nil {
		return Module{}, err
	}
	var clock, primary channel.Key
	if in, ok := timingInput(cfg, inputs, join); ok {
		primary = in.channel.Key()
		if clock = clockOf(cfg, in); clock == PickedClock {
			clock = 0
		}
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
		mod.JoinInputs = lo.Map(inputs, func(in input, _ int) channel.Channel {
			return in.channel
		})
		for i, in := range inputs {
			if in.times {
				if mod.JoinTimes == nil {
					mod.JoinTimes = make(set.Set[int])
				}
				mod.JoinTimes.Add(i)
			}
		}
	}
	return mod, nil
}

// timeOutput returns deps with output, the one write of deps, in a group of its own on
// clock, so the program sends the time of output under clock. A group on clock zero
// sends no time until the calculator sets its clock. The writes of deps do not change,
// so no writer of the module opens clock.
func timeOutput(
	deps runtime.Dependencies,
	output, clock channel.Key,
) runtime.Dependencies {
	digests := slices.Clone(deps.ChannelDigests)
	for i, d := range digests {
		if d.Key == uint32(output) {
			digests[i].Index = uint32(clock)
		}
	}
	deps.ChannelDigests = digests
	deps.Groups = []stlchannels.Group{
		{Channels: []uint32{uint32(output)}, Clock: uint32(clock)},
	}
	return deps
}
