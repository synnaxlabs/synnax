// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package math defines the Arc math module.
package math

import (
	"context"
	"math"
	"sort"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lsp/doc"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/telem/op"
	"github.com/synnaxlabs/x/zyn"
	"github.com/tetratelabs/wazero"
)

const (
	absSymbolName        = "abs"
	avgSymbolName        = "avg"
	countInputParam      = "count"
	derivativeSymbolName = "derivative"
	durationInputParam   = "duration"
	infSymbolName        = "inf"
	isFiniteSymbolName   = "is_finite"
	isInfiniteSymbolName = "is_infinite"
	isNaNSymbolName      = "is_nan"
	maxSymbolName        = "max"
	minSymbolName        = "min"
	nanSymbolName        = "nan"
	powSymbolName        = "pow"
	resetInputParam      = "reset"
)

var (
	numConstraint   = types.NumericConstraint()
	floatConstraint = types.FloatConstraint()
	f64Constraint   = types.NumericToF64Constraint()
)

type (
	reductionFn  = func(telem.Series, int64, *telem.Series) int64
	avgFn        = func(telem.Series, int64, *op.Mean, *telem.Series) int64
	derivativeFn = func(
		telem.Series,
		telem.Series,
		*telem.TimeStamp,
		*bool,
		*telem.Series,
		*telem.Series,
	)
)

func createBaseSymbol(name string, doc doc.Doc) *symbol.Symbol {
	return &symbol.Symbol{
		Name: name,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecFlow,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Name: ir.DefaultInputParam, Type: types.Variable("T", &numConstraint)},
				{
					Name:  durationInputParam,
					Type:  types.TimeSpan(),
					Value: telem.TimeSpanZero,
				},
				{Name: countInputParam, Type: types.I64(), Value: 0},
				{Name: resetInputParam, Type: types.Bool(), Value: false},
			},
			Outputs: types.Params{
				{
					Name: ir.DefaultOutputParam,
					Type: types.Variable("T", &numConstraint),
				},
			},
		}),
		Trigger: symbol.TriggerInput(ir.DefaultInputParam),
		Doc:     doc,
	}
}

var (
	avgDoc = doc.New(
		doc.Paragraph("Computes a running average of input values."),
		doc.Divider(),
		doc.Code("arc", "sensor -> math.avg() -> output"),
		doc.Divider(),
		doc.Paragraph("Reset after a fixed number of samples or a time window:"),
		doc.Divider(),
		doc.Code(
			"arc",
			"sensor -> math.avg(count=100) -> output\nsensor -> math.avg(duration=5s) -> output",
		),
		doc.Divider(),
		doc.Paragraph(
			"In a graph, wire a `bool` signal to the reset input to clear the "+
				"average. Text mode cannot wire it.",
		),
	)
	minDoc = doc.New(
		doc.Paragraph("Tracks the running minimum of input values."),
		doc.Divider(),
		doc.Code("arc", "sensor -> math.min() -> output"),
		doc.Divider(),
		doc.Paragraph("Reset after a fixed number of samples or a time window:"),
		doc.Divider(),
		doc.Code(
			"arc",
			"sensor -> math.min(count=100) -> output\nsensor -> math.min(duration=5s) -> output",
		),
	)
	maxDoc = doc.New(
		doc.Paragraph("Tracks the running maximum of input values."),
		doc.Divider(),
		doc.Code("arc", "sensor -> math.max() -> output"),
		doc.Divider(),
		doc.Paragraph("Reset after a fixed number of samples or a time window:"),
		doc.Divider(),
		doc.Code(
			"arc",
			"sensor -> math.max(count=100) -> output\nsensor -> math.max(duration=5s) -> output",
		),
	)
	derivativeDoc = doc.New(
		doc.Paragraph(
			"Computes the rate of change (derivative) of input values. Output is always f64.",
		),
		doc.Divider(),
		doc.Code("arc", "sensor -> math.derivative() -> rate_output"),
	)
	absDoc = doc.New(
		doc.Paragraph("Returns the absolute value of a number."),
		doc.Divider(),
		doc.Code(
			"arc",
			"func deviation(x chan f64, target f64) f64 {\n    return math.abs(x - target)\n}",
		),
	)
	isNaNDoc = doc.New(
		doc.Paragraph("Returns true if a float value is NaN."),
		doc.Divider(),
		doc.Code(
			"arc",
			"func clean() {x f64} f64 {\n    if math.is_nan(x) {\n        return 0.0\n    }\n    return x\n}",
		),
	)
	isInfiniteDoc = doc.New(
		doc.Paragraph(
			"Returns true if a float value is positive or negative infinity.",
		),
		doc.Divider(),
		doc.Code(
			"arc",
			"func capped() {x f64} f64 {\n    if math.is_infinite(x) {\n        return 0.0\n    }\n    return x\n}",
		),
	)
	isFiniteDoc = doc.New(
		doc.Paragraph("Returns true if a float value is not NaN and not infinite."),
		doc.Divider(),
		doc.Code(
			"arc",
			"sequence main() {\n    stage spin_down {\n        not math.is_finite(pump_speed) or pump_speed < 15 => next\n    }\n    stage stopped {\n        1 -> pump_stopped\n    }\n}",
		),
	)
	nanDoc = doc.New(
		doc.Paragraph(
			"The f32 or f64 NaN value. NaN fails every comparison except !=. Test for it with math.is_nan.",
		),
		doc.Divider(),
		doc.Code(
			"arc",
			"func invalid() {x f64} f64 {\n    if x < 0.0 {\n        return math.nan\n    }\n    return x\n}",
		),
	)
	infDoc = doc.New(
		doc.Paragraph(
			"The f32 or f64 positive infinity value. Negate it for -math.inf.",
		),
		doc.Divider(),
		doc.Code(
			"arc",
			"func lowest() {x f64} f64 {\n    low f64 $= math.inf\n    if x < low {\n        low = x\n    }\n    return low\n}",
		),
	)
	moduleDoc = doc.New(
		doc.Paragraph(
			"Numerical primitives: running and moving averages, running min/max, derivatives, filters, float checks, and arithmetic helpers.",
		),
	)
)

func newFloatCheckSymbol(name string, doc doc.Doc) *symbol.Symbol {
	return &symbol.Symbol{
		Name: name,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecWASM,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Name: "value", Type: types.Variable("T", &floatConstraint)},
			},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.Bool()}},
		}),
		Trigger: symbol.TriggerOnly,
		Doc:     doc,
	}
}

func newFloatConstant(name string, value float64, doc doc.Doc) *symbol.Symbol {
	return &symbol.Symbol{
		Name:         name,
		Kind:         symbol.KindConstant,
		Exec:         symbol.ExecBoth,
		Type:         types.Variable("T", &floatConstraint),
		DefaultValue: value,
		Doc:          doc,
	}
}

func newPowSymbol() *symbol.Symbol {
	return &symbol.Symbol{
		Name:     powSymbolName,
		Kind:     symbol.KindFunction,
		Exec:     symbol.ExecWASM,
		Internal: true,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Name: "base", Type: types.Variable("T", &numConstraint)},
				{Name: "exp", Type: types.Variable("T", &numConstraint)},
			},
			Outputs: types.Params{
				{
					Name: ir.DefaultOutputParam,
					Type: types.Variable("T", &numConstraint),
				},
			},
		}),
		Trigger: symbol.TriggerOnly,
	}
}

func newAbsSymbol() *symbol.Symbol {
	return &symbol.Symbol{
		Name: absSymbolName,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecWASM,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Name: "value", Type: types.Variable("T", &numConstraint)},
			},
			Outputs: types.Params{
				{
					Name: ir.DefaultOutputParam,
					Type: types.Variable("T", &numConstraint),
				},
			},
		}),
		Trigger: symbol.TriggerOnly,
		Doc:     absDoc,
	}
}

func newDerivativeSymbol() *symbol.Symbol {
	return &symbol.Symbol{
		Name: derivativeSymbolName,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecFlow,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Name: ir.DefaultInputParam, Type: types.Variable("T", &numConstraint)},
			},
			Outputs: types.Params{
				{Name: ir.DefaultOutputParam, Type: types.F64()},
			},
		}),
		Trigger: symbol.TriggerInput(ir.DefaultInputParam),
		Doc:     derivativeDoc,
	}
}

const name = "math"

// NewSymbols returns a fresh slice of ambient prelude symbols this package
// contributes: the math module and the deprecated bare aliases (avg, min,
// max, derivative) whose Deprecated field points at the canonical module
// member. Every call allocates new Symbol values so analyses can mutate
// them (e.g. apply type substitutions) without corrupting other analyses.
func NewSymbols() []*symbol.Symbol {
	avg := createBaseSymbol(avgSymbolName, avgDoc)
	minSym := createBaseSymbol(minSymbolName, minDoc)
	maxSym := createBaseSymbol(maxSymbolName, maxDoc)
	derivative := newDerivativeSymbol()
	mod := &symbol.Symbol{Name: name, Kind: symbol.KindModule, Doc: moduleDoc}
	mod.AddChild(
		newPowSymbol(),
		avg,
		minSym,
		maxSym,
		derivative,
		newMovingAvgSymbol(),
		newFilterSymbol(lowPassSymbolName, lowPassDoc),
		newFilterSymbol(highPassSymbolName, highPassDoc),
		newFilterSymbol(bandPassSymbolName, bandPassDoc),
		newAbsSymbol(),
		newFloatCheckSymbol(isNaNSymbolName, isNaNDoc),
		newFloatCheckSymbol(isInfiniteSymbolName, isInfiniteDoc),
		newFloatCheckSymbol(isFiniteSymbolName, isFiniteDoc),
		newFloatConstant(nanSymbolName, math.NaN(), nanDoc),
		newFloatConstant(infSymbolName, math.Inf(1), infDoc),
	)
	avgBare := *avg
	avgBare.Deprecated = avg
	minBare := *minSym
	minBare.Deprecated = minSym
	maxBare := *maxSym
	maxBare.Deprecated = maxSym
	derivativeBare := *derivative
	derivativeBare.Deprecated = derivative
	return []*symbol.Symbol{mod, &avgBare, &minBare, &maxBare, &derivativeBare}
}

// Host is the runtime host-side support for math: it registers the WASM
// host-function bindings (pow_*, neg_*) and acts as the node factory for
// avg / min / max / derivative / moving_avg and the filters.
type Host struct{ sampleTime bool }

// Option configures a Host.
type Option func(*Host)

// WithSampleTime makes avg, min, and max reduce by sample time, as a calculation does.
// Each duration window starts at a multiple of the duration, so it holds the same
// samples however its input splits into series. A series that reaches more than one
// window gives the value of each, one per pass, with the stamp and bounds of its last
// sample in that window. A true reset sample applies at the first input sample at or
// after its own stamp. A reset that arrives after such a sample applies at the next
// input sample, since the samples before it are already folded, unless the reduction
// started at or after its stamp. Without the option, a reset applies when it arrives,
// as an Arc flow needs.
func WithSampleTime() Option { return func(h *Host) { h.sampleTime = true } }

// NewHost registers math's WASM host bindings with rt and returns a Host
// handle that satisfies node.Factory for math's runtime nodes.
func NewHost(ctx context.Context, rt wazero.Runtime, opts ...Option) (*Host, error) {
	h := &Host{}
	for _, opt := range opts {
		opt(h)
	}
	if rt == nil {
		return h, nil
	}
	builder := rt.NewHostModuleBuilder(name)
	// i32-compatible types: WASM uses uint32, convert internally
	builder = bindI32Pow[uint8](builder, "u8")
	builder = bindI32Pow[uint16](builder, "u16")
	builder = bindI32Pow[uint32](builder, "u32")
	builder = bindI32Pow[int8](builder, "i8")
	builder = bindI32Pow[int16](builder, "i16")
	builder = bindI32Pow[int32](builder, "i32")
	// i64-compatible types
	builder = bindI64Pow[uint64](builder, "u64")
	builder = bindI64Pow[int64](builder, "i64")
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, base, exp float32) float32 {
			return float32(math.Pow(float64(base), float64(exp)))
		}).Export("pow_f32")
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, base, exp float64) float64 {
			return math.Pow(base, exp)
		}).Export("pow_f64")
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, a, b float32) float32 {
			return float32(math.Mod(float64(a), float64(b)))
		}).Export("mod_f32")
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, a, b float64) float64 {
			return math.Mod(a, b)
		}).Export("mod_f64")

	builder = bindI32Unary(builder, "neg", "i8", func(a int8) int8 { return -a })
	builder = bindI32Unary(builder, "neg", "i16", func(a int16) int16 { return -a })
	builder = bindI32Unary(builder, "neg", "i32", func(a int32) int32 { return -a })
	builder = bindI64Unary(builder, "neg", "i64", func(a int64) int64 { return -a })
	builder = bindF32Unary(builder, "neg", func(a float32) float32 { return -a })
	builder = bindF64Unary(builder, "neg", func(a float64) float64 { return -a })

	if _, err := builder.Instantiate(ctx); err != nil {
		return nil, err
	}
	return h, nil
}

// ModuleName implements the node module lookup.
func (*Host) ModuleName() string { return name }

// BareNames returns the deprecated bare names that the Host still creates nodes for.
func (*Host) BareNames() []string {
	return []string{avgSymbolName, minSymbolName, maxSymbolName, derivativeSymbolName}
}

func (h *Host) Create(nodeCfg node.Config) (node.Node, error) {
	switch nodeCfg.Node.Type {
	case derivativeSymbolName:
		return createDerivative(nodeCfg)
	case movingAvgSymbolName:
		return createMovingAvg(nodeCfg)
	case lowPassSymbolName, highPassSymbolName, bandPassSymbolName:
		return createFilter(nodeCfg, filterKinds[nodeCfg.Node.Type])
	}
	nodeType := nodeCfg.Node.Type
	if _, ok := ops[nodeType]; !ok && nodeType != avgSymbolName {
		return nil, query.ErrNotFound
	}
	inputIdx, err := nodeCfg.State.ResolveInput(ir.DefaultInputParam)
	if err != nil {
		return nil, err
	}
	dataType := nodeCfg.State.Input(inputIdx).DataType
	var (
		reductionFn reductionFn
		ok          bool
	)
	if nodeType == avgSymbolName {
		var avg avgFn
		if avg, ok = avgOps.For(dataType); ok {
			reductionFn = withMean(avg)
		}
	} else {
		reductionFn, ok = ops[nodeType].For(dataType)
	}
	if !ok {
		return nil, errors.Newf(
			"the function %s does not support data type %s", nodeType, dataType,
		)
	}
	resetIdx := -1
	if _, found := nodeCfg.Program.Edges.FindByTarget(ir.Handle{
		Node:  nodeCfg.Node.Key,
		Param: resetInputParam,
	}); found {
		if resetIdx, err = nodeCfg.State.ResolveInput(resetInputParam); err != nil {
			return nil, err
		}
		nodeCfg.State.InitInput(
			resetIdx,
			telem.NewSeriesV(false),
			telem.NewSeriesV[telem.TimeStamp](1),
		)
	}
	// The schema rejects a non-numeric window value; Next reads the live values.
	var inputs windowInputs
	if err := windowInputsSchema.Parse(
		nodeCfg.Node.Inputs.ValueMap(),
		&inputs,
	); err != nil {
		return nil, err
	}
	return &avgNode{
		State:       nodeCfg.State,
		inputIdx:    inputIdx,
		resetIdx:    resetIdx,
		process:     reductionFn,
		sampleCount: 0,
		sampleTime:  h.sampleTime,
	}, nil
}

type windowInputs struct {
	Duration telem.TimeSpan `json:"duration"`
	Count    int64          `json:"count"`
}

var windowInputsSchema = zyn.Object(map[string]zyn.Schema{
	durationInputParam: zyn.Int64().Optional().Coerce(),
	countInputParam:    zyn.Int64().Optional().Coerce(),
})

type avgNode struct {
	*node.State
	process       reductionFn
	inputIdx      int
	resetIdx      int
	sampleCount   int64
	startTime     telem.TimeStamp
	lastResetTime telem.TimeStamp
	// resets holds the stamps of the true reset samples that no input sample has
	// reached yet, oldest first.
	resets []telem.TimeStamp
	// firstStamp is the stamp of the first sample of the reduction by sample time.
	firstStamp telem.TimeStamp
	// sampleTime reduces by sample time: see WithSampleTime.
	sampleTime bool
	// acc holds the reduction of the current absolute window.
	acc telem.Series
	// windows holds the values of absolute windows that no pass has emitted yet, one
	// sample each, and ends holds where each value ends. emitted counts the ones
	// emitted.
	windows telem.Series
	ends    []windowEnd
	emitted int
}

// windowBoundary returns start + duration, or telem.TimeStampMax when the sum
// overflows.
func windowBoundary(start telem.TimeStamp, duration telem.TimeSpan) telem.TimeStamp {
	if start > 0 && telem.TimeStamp(duration) > telem.TimeStampMax-start {
		return telem.TimeStampMax
	}
	return start + telem.TimeStamp(duration)
}

// windowEnd is the last sample of the input that an absolute window value reduces.
type windowEnd struct {
	stamp     telem.TimeStamp
	alignment telem.Alignment
	timeRange telem.TimeRange
}

var _ node.Node = (*avgNode)(nil)

func (r *avgNode) Reset(ctx node.Context) {
	r.State.Reset(ctx)
	r.sampleCount = 0
	r.startTime = 0
	r.lastResetTime = 0
	r.resets = r.resets[:0]
	r.firstStamp = 0
	r.acc = r.acc.Resized(0)
	r.windows = r.windows.Resized(0)
	r.ends, r.emitted = r.ends[:0], 0
}

func (r *avgNode) Next(ctx node.Context) {
	refreshed := r.RefreshInputs()
	duration := telem.TimeSpan(r.NumericInput[int64](durationInputParam))
	if r.sampleTime && duration > 0 && r.HasTime(r.inputIdx) {
		if refreshed {
			r.reduceWindows(ctx, duration)
		}
		r.emitWindow(ctx)
		return
	}
	if !refreshed {
		return
	}

	inputTime := r.InputTime(r.inputIdx)
	if r.startTime == 0 && inputTime.Len() > 0 {
		r.startTime = inputTime.ValueAt[telem.TimeStamp](0)
	}
	r.takeResets(ctx)
	timed := r.HasTime(r.inputIdx)
	// By sample time, a reset waits for a new sample at or after its stamp, so a pass
	// that brings only a reset folds nothing. Arc flows apply it on arrival instead. A
	// pass with no new sample and no true reset folds nothing either way.
	byStamp := r.sampleTime && timed
	if r.InputStale(r.inputIdx) && (byStamp || len(r.resets) == 0) {
		return
	}
	inputData := r.Input(r.inputIdx)
	if inputData.Len() == 0 {
		return
	}
	r.reduceRunning(inputData, inputTime, duration, byStamp)
	if timed {
		*r.OutputTime(0) = telem.NewSeriesV(inputTime.ValueAt[telem.TimeStamp](-1))
	} else {
		r.StampCycle(ctx, 0)
	}
	bounds := inputData
	if byStamp {
		bounds = sampleBounds(inputData, inputTime, int(inputData.Len())-1)
	}
	alignment, timeRange := r.outputBounds(bounds)
	r.Output(0).Alignment = alignment
	r.Output(0).TimeRange = timeRange
	r.OutputTime(0).Alignment = alignment
	r.OutputTime(0).TimeRange = timeRange
	r.Emit(ctx, 0)
}

// reduceRunning folds data, stamped by stamps, into the running reduction. It restarts
// the reduction at each window end, count, and pending reset inside data. byStamp
// applies a reset at its stamp, not before the first sample of data.
func (r *avgNode) reduceRunning(
	data, stamps telem.Series,
	duration telem.TimeSpan,
	byStamp bool,
) {
	out := r.Output(0)
	timed := r.HasTime(r.inputIdx)
	count := r.NumericInput[int64](countInputParam)
	density := int(data.DataType.Density())
	for first, n := 0, int(data.Len()); first < n; {
		stamp := telem.TimeStampMax
		if timed {
			stamp = stamps.ValueAt[telem.TimeStamp](first)
		}
		// A window that starts at the first stamp ends at the first sample a duration
		// or more after its start, and the next window starts there.
		if duration > 0 && timed && telem.TimeSpan(stamp-r.startTime) >= duration {
			r.sampleCount, *out, r.startTime = 0, out.Resized(0), stamp
		}
		if !byStamp {
			stamp = telem.TimeStampMax
		}
		r.restart(stamp, count, out)
		if byStamp && r.sampleCount == 0 {
			r.firstStamp = stamp
		}
		end := r.partEnd(stamps, first, n, count)
		if duration > 0 && timed {
			boundary := windowBoundary(r.startTime, duration)
			end = first + sort.Search(end-first, func(i int) bool {
				return stamps.ValueAt[telem.TimeStamp](first+i) >= boundary
			})
		}
		part := data
		part.Data = data.Data[first*density : end*density]
		r.sampleCount = r.process(part, r.sampleCount, out)
		first = end
	}
}

// reduceWindows reduces the new samples of the input, splitting them where an absolute
// window of duration ends, and adds the value of each part to the windows to emit.
func (r *avgNode) reduceWindows(ctx node.Context, duration telem.TimeSpan) {
	r.takeResets(ctx)
	if r.InputStale(r.inputIdx) {
		return
	}
	data, stamps := r.Input(r.inputIdx), r.InputTime(r.inputIdx)
	count := r.NumericInput[int64](countInputParam)
	density := int(data.DataType.Density())
	r.acc.DataType, r.windows.DataType = r.Output(0).DataType, r.Output(0).DataType
	for first, n := 0, int(data.Len()); first < n; {
		stamp := stamps.ValueAt[telem.TimeStamp](first)
		if start := stamp - stamp%telem.TimeStamp(duration); r.startTime < start {
			r.startTime, r.sampleCount, r.acc = start, 0, r.acc.Resized(0)
		}
		r.restart(stamp, count, &r.acc)
		if r.sampleCount == 0 {
			r.firstStamp = stamp
		}
		boundary := windowBoundary(r.startTime, duration)
		end := first + sort.Search(n-first, func(i int) bool {
			return stamps.ValueAt[telem.TimeStamp](first+i) >= boundary
		})
		end = r.partEnd(stamps, first, end, count)
		part := data
		part.Data = data.Data[first*density : end*density]
		r.sampleCount = r.process(part, r.sampleCount, &r.acc)
		r.windows.Data = append(r.windows.Data, r.acc.Data...)
		sample := sampleBounds(data, stamps, end-1)
		r.ends = append(r.ends, windowEnd{
			stamp:     sample.TimeRange.Start,
			alignment: sample.Alignment,
			timeRange: sample.TimeRange,
		})
		first = end
	}
}

// emitWindow emits the oldest window value that no pass has emitted. While more remain,
// it wakes the node on a timer that fires at once, so the runtime starts a cycle with
// no new input.
func (r *avgNode) emitWindow(ctx node.Context) {
	if r.emitted == len(r.ends) {
		return
	}
	density := int(r.windows.DataType.Density())
	out, outTime := r.Output(0), r.OutputTime(0)
	*out = out.Resized(1)
	copy(out.Data, r.windows.Data[r.emitted*density:])
	*outTime = outTime.Resized(1)
	end := r.ends[r.emitted]
	outTime.SetValueAt(0, end.stamp)
	out.Alignment, out.TimeRange = end.alignment, end.timeRange
	outTime.Alignment, outTime.TimeRange = end.alignment, end.timeRange
	r.Emit(ctx, 0)
	if r.emitted++; r.emitted < len(r.ends) {
		ctx.MarkSelfChanged()
		ctx.SetDeadline(ctx.Elapsed)
		return
	}
	r.windows = r.windows.Resized(0)
	r.ends, r.emitted = r.ends[:0], 0
}

// mostResets is the most resets that wait for an input sample at or after their stamps.
const mostResets = 1 << 16

// takeResets adds the stamp of each true sample of the reset input that is newer than
// its last sample to the pending resets. Past mostResets, it reports an error and drops
// the oldest.
func (r *avgNode) takeResets(ctx node.Context) {
	if r.resetIdx < 0 {
		return
	}
	resetData := r.Input(r.resetIdx)
	resetTime := r.InputTime(r.resetIdx)
	for i := range int(resetData.Len()) {
		ts := resetTime.ValueAt[telem.TimeStamp](i)
		if ts > r.lastResetTime && resetData.ValueAt[bool](i) {
			r.resets = append(r.resets, ts)
		}
	}
	if resetTime.Len() > 0 {
		r.lastResetTime = resetTime.ValueAt[telem.TimeStamp](-1)
	}
	if over := len(r.resets) - mostResets; over > 0 {
		ctx.ReportError(errors.Newf(
			"more than %d resets wait for an input sample at or after their stamps, "+
				"so the oldest %d were dropped",
			mostResets,
			over,
		))
		r.resets = r.resets[over:]
	}
}

// resetAt reports whether a pending reset applies at a sample stamped stamp: a reset
// applies at the first sample at or after its own stamp. It drops each reset at or
// before stamp. One at or before firstStamp changes nothing, since the reduction
// starts at or after the sample it applies at.
func (r *avgNode) resetAt(stamp telem.TimeStamp) bool {
	n := 0
	for n < len(r.resets) && r.resets[n] <= stamp {
		n++
	}
	applies := n > 0 && r.resets[n-1] > r.firstStamp
	// Slicing past the dropped resets copies nothing, and an empty queue keeps its
	// buffer for the next append.
	if n == len(r.resets) {
		r.resets = r.resets[:0]
	} else {
		r.resets = r.resets[n:]
	}
	return applies
}

// restart clears the reduction in out before the sample stamped stamp when a pending
// reset applies there, or when count samples have filled it.
func (r *avgNode) restart(stamp telem.TimeStamp, count int64, out *telem.Series) {
	if r.resetAt(stamp) || (count > 0 && r.sampleCount >= count) {
		r.sampleCount, *out = 0, out.Resized(0)
	}
}

// partEnd returns the index after the last sample from first, before end, that folds
// before the reduction restarts: the sample before a pending reset's stamp, or the one
// that fills count. restart must run at first, so the part holds at least one sample.
func (r *avgNode) partEnd(stamps telem.Series, first, end int, count int64) int {
	if len(r.resets) > 0 {
		reset := r.resets[0]
		end = first + sort.Search(end-first, func(i int) bool {
			return stamps.ValueAt[telem.TimeStamp](first+i) >= reset
		})
	}
	if rem := count - r.sampleCount; count > 0 && rem < int64(end-first) {
		end = first + int(rem)
	}
	return end
}

// sampleBounds returns an empty series with the alignment of the sample of data at i
// and a time range of its stamp alone.
func sampleBounds(data, stamps telem.Series, i int) telem.Series {
	stamp := stamps.ValueAt[telem.TimeStamp](i)
	return telem.Series{
		Alignment: data.Alignment.AddSamples(uint32(i) * data.Multiple()),
		TimeRange: stamp.SpanRange(1),
	}
}

// outputBounds returns the alignment and time range of the output for inputData. An Arc
// flow widens them to cover the reset input. By sample time, the output keeps the
// bounds of its input, as a calculation's output keeps its primary's alignment.
func (r *avgNode) outputBounds(
	inputData telem.Series,
) (telem.Alignment, telem.TimeRange) {
	alignment := inputData.Alignment
	timeRange := inputData.TimeRange
	if r.resetIdx >= 0 && !r.sampleTime {
		resetData := r.Input(r.resetIdx)
		alignment += resetData.Alignment
		if !resetData.TimeRange.Start.IsZero() &&
			(timeRange.Start.IsZero() || resetData.TimeRange.Start < timeRange.Start) {
			timeRange.Start = resetData.TimeRange.Start
		}
		if resetData.TimeRange.End > timeRange.End {
			timeRange.End = resetData.TimeRange.End
		}
	}
	return alignment, timeRange
}

// withMean gives an Avg reduction its own running state. Avg clears the state when
// the count restarts, so every reset path clears it.
func withMean(avg avgFn) reductionFn {
	var mean op.Mean
	return func(input telem.Series, prevCount int64, output *telem.Series) int64 {
		return avg(input, prevCount, &mean, output)
	}
}

var (
	avgOps = op.Numeric[avgFn]{
		F64: op.AvgF64,
		F32: op.AvgF32,
		I64: op.AvgI64,
		I32: op.AvgI32,
		I16: op.AvgI16,
		I8:  op.AvgI8,
		U64: op.AvgU64,
		U32: op.AvgU32,
		U16: op.AvgU16,
		U8:  op.AvgU8,
	}
	ops = map[string]op.Numeric[reductionFn]{
		minSymbolName: {
			F64: op.MinF64,
			F32: op.MinF32,
			I64: op.MinI64,
			I32: op.MinI32,
			I16: op.MinI16,
			I8:  op.MinI8,
			U64: op.MinU64,
			U32: op.MinU32,
			U16: op.MinU16,
			U8:  op.MinU8,
		},
		maxSymbolName: {
			F64: op.MaxF64,
			F32: op.MaxF32,
			I64: op.MaxI64,
			I32: op.MaxI32,
			I16: op.MaxI16,
			I8:  op.MaxI8,
			U64: op.MaxU64,
			U32: op.MaxU32,
			U16: op.MaxU16,
			U8:  op.MaxU8,
		},
	}
	derivOps = op.Numeric[func() derivativeFn]{
		F64: withPrev(op.DerivativeF64),
		F32: withPrev(op.DerivativeF32),
		I64: withPrev(op.DerivativeI64),
		I32: withPrev(op.DerivativeI32),
		I16: withPrev(op.DerivativeI16),
		I8:  withPrev(op.DerivativeI8),
		U64: withPrev(op.DerivativeU64),
		U32: withPrev(op.DerivativeU32),
		U16: withPrev(op.DerivativeU16),
		U8:  withPrev(op.DerivativeU8),
	}
)

// withPrev returns a constructor that gives each derivative its own previous value.
func withPrev[T telem.NumericSample](
	derivative func(
		telem.Series,
		telem.Series,
		*T,
		*telem.TimeStamp,
		*bool,
		*telem.Series,
		*telem.Series,
	),
) func() derivativeFn {
	return func() derivativeFn {
		var prev T
		return func(
			input, inputTime telem.Series,
			prevTS *telem.TimeStamp,
			hasPrev *bool,
			output, outputTime *telem.Series,
		) {
			derivative(input, inputTime, &prev, prevTS, hasPrev, output, outputTime)
		}
	}
}

func createDerivative(cfg node.Config) (node.Node, error) {
	inputIdx, err := cfg.State.ResolveInput(ir.DefaultInputParam)
	if err != nil {
		return nil, err
	}
	dataType := cfg.State.Input(inputIdx).DataType
	newDerivative, ok := derivOps.For(dataType)
	if !ok {
		return nil, query.ErrNotFound
	}
	return &derivativeNode{
		State:    cfg.State,
		inputIdx: inputIdx,
		process:  newDerivative(),
	}, nil
}

type derivativeNode struct {
	*node.State
	process       derivativeFn
	inputIdx      int
	prevTimestamp telem.TimeStamp
	hasPrev       bool
}

var _ node.Node = (*derivativeNode)(nil)

func (d *derivativeNode) Reset(ctx node.Context) {
	d.State.Reset(ctx)
	d.prevTimestamp = 0
	d.hasPrev = false
}

func (d *derivativeNode) Next(ctx node.Context) {
	if !d.RefreshInputs() {
		return
	}
	inputData := d.Input(d.inputIdx)
	inputTime := d.InputTime(d.inputIdx)
	if inputData.Len() == 0 {
		return
	}
	d.process(
		inputData, inputTime,
		&d.prevTimestamp, &d.hasPrev,
		d.Output(0), d.OutputTime(0),
	)
	if d.TimeSourceIdx() < 0 {
		d.StampCycle(ctx, 0)
	}
	d.Output(0).Alignment = inputData.Alignment
	d.Output(0).TimeRange = inputData.TimeRange
	d.OutputTime(0).Alignment = inputData.Alignment
	d.OutputTime(0).TimeRange = inputData.TimeRange
	d.Emit(ctx, 0)
}

type i32Powable interface {
	uint8 | uint16 | uint32 | int8 | int16 | int32
}

type i64Powable interface {
	uint64 | int64
}

// intPow returns x^n in O(log n) steps, and wraps on overflow. A negative n truncates
// 1/x^-n toward zero, and 0 to a negative n gives 0.
func intPow[T i32Powable | i64Powable](x, n T) T {
	if n < 0 {
		if x == 1 || (x+1 == 0 && n%2 == 0) {
			return 1
		}
		if x+1 == 0 {
			return x
		}
		return 0
	}
	result := T(1)
	for ; n > 0; n >>= 1 {
		if n&1 != 0 {
			result *= x
		}
		x *= x
	}
	return result
}

// bindI32Pow binds an integer power function for a WASM i32-compatible type. WASM
// passes the exponent as a uint32, so it is converted to T to restore its sign.
func bindI32Pow[T i32Powable](
	builder wazero.HostModuleBuilder,
	suffix string,
) wazero.HostModuleBuilder {
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, base, exp uint32) uint32 {
			return uint32(intPow(T(base), T(exp)))
		}).Export("pow_" + suffix)
}

// bindI64Pow binds an integer power function for a WASM i64-compatible type.
func bindI64Pow[T i64Powable](
	builder wazero.HostModuleBuilder,
	suffix string,
) wazero.HostModuleBuilder {
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, base, exp uint64) uint64 {
			return uint64(intPow(T(base), T(exp)))
		}).Export("pow_" + suffix)
}

func bindI32Unary[T i32Powable](
	builder wazero.HostModuleBuilder,
	name, suffix string,
	fn func(T) T,
) wazero.HostModuleBuilder {
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, a uint32) uint32 {
			return uint32(fn(T(a)))
		}).Export(name + "_" + suffix)
}

func bindI64Unary[T i64Powable](
	builder wazero.HostModuleBuilder,
	name, suffix string,
	fn func(T) T,
) wazero.HostModuleBuilder {
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, a uint64) uint64 {
			return uint64(fn(T(a)))
		}).Export(name + "_" + suffix)
}

func bindF32Unary(
	builder wazero.HostModuleBuilder,
	name string,
	fn func(float32) float32,
) wazero.HostModuleBuilder {
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, a float32) float32 {
			return fn(a)
		}).Export(name + "_f32")
}

func bindF64Unary(
	builder wazero.HostModuleBuilder,
	name string,
	fn func(float64) float64,
) wazero.HostModuleBuilder {
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, a float64) float64 {
			return fn(a)
		}).Export(name + "_f64")
}
