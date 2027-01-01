// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package math

import (
	"fmt"
	"math"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	acodes "github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lsp/doc"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"github.com/synnaxlabs/x/zyn"
)

const (
	lowPassSymbolName  = "low_pass"
	highPassSymbolName = "high_pass"
	bandPassSymbolName = "band_pass"
	cutoffInputParam   = "cutoff"
	lowInputParam      = "low"
	highInputParam     = "high"
	// nyquistRatio is the product of a cutoff and a sample period at and above which
	// the cutoff is near the Nyquist frequency.
	nyquistRatio = 0.49
	// nyquistRun is the number of time steps in a row with the cutoff near the Nyquist
	// frequency at which the filter warns, so one long gap in the data does not warn.
	nyquistRun = 3
	// nyquistMessage and nyquistDescription are the text of the warning for a cutoff
	// near the Nyquist frequency.
	nyquistMessage     = "Cutoff is near the Nyquist limit"
	nyquistDescription = "The %s cutoff of %.6g Hz is 0.49 or more times the %.6g Hz " +
		"sample rate, so the filter does not work as designed. Lower the cutoff or " +
		"sample faster."
)

// hertz is the type of a cutoff: an f64 in Hz.
func hertz() types.Type {
	return types.Type{
		Kind: types.KindF64,
		Unit: &types.Unit{Dimensions: types.DimFrequency, Scale: 1, Name: "Hz"},
	}
}

var (
	lowPassDoc = doc.New(
		doc.Paragraph(
			"Applies a first-order low-pass filter with a cutoff in Hz. It passes "+
				"changes slower than the cutoff and smooths faster ones. Output is "+
				"always f64 in the unit of the input, one value for each input sample.",
		),
		doc.Divider(),
		doc.Code("arc", "sensor -> math.low_pass(cutoff=5hz) -> output"),
		doc.Divider(),
		doc.Paragraph(filterBehavior),
	)
	highPassDoc = doc.New(
		doc.Paragraph(
			"Applies a first-order high-pass filter with a cutoff in Hz. It passes "+
				"changes faster than the cutoff and removes slower ones, such as a "+
				"steady offset. Output is always f64 in the unit of the input, one "+
				"value for each input sample.",
		),
		doc.Divider(),
		doc.Code("arc", "sensor -> math.high_pass(cutoff=0.1hz) -> output"),
		doc.Divider(),
		doc.Paragraph(filterBehavior),
	)
	bandPassDoc = doc.New(
		doc.Paragraph(
			"Applies a first-order high-pass filter at the low cutoff, then a "+
				"first-order low-pass filter at the high cutoff. It passes the changes "+
				"between the two cutoffs. Output is always f64, one value for each "+
				"input sample.",
		),
		doc.Divider(),
		doc.Code("arc", "sensor -> math.band_pass(low=1hz, high=20hz) -> output"),
		doc.Divider(),
		doc.Paragraph(filterBehavior),
	)
)

const filterBehavior = "The filter uses the time between each pair of samples, so " +
	"uneven sample rates stay correct. A NaN or infinite sample goes to the output " +
	"as it is and does not change the filter."

type filterKind uint8

const (
	lowPassKind filterKind = iota
	highPassKind
	bandPassKind
)

// filterKinds maps each filter name to its kind.
var filterKinds = map[string]filterKind{
	lowPassSymbolName:  lowPassKind,
	highPassSymbolName: highPassKind,
	bandPassSymbolName: bandPassKind,
}

// String returns the name of the filter.
func (k filterKind) String() string {
	return [...]string{lowPassSymbolName, highPassSymbolName, bandPassSymbolName}[k]
}

// cutoffParams returns the cutoff params of a filter kind in their positional order.
func (k filterKind) cutoffParams() []string {
	if k == bandPassKind {
		return []string{lowInputParam, highInputParam}
	}
	return []string{cutoffInputParam}
}

func newFilterSymbol(name string, d doc.Doc) *symbol.Symbol {
	kind := filterKinds[name]
	params := kind.cutoffParams()
	inputs := make(types.Params, 1, 1+len(params))
	inputs[0] = types.Param{
		Name: ir.DefaultInputParam,
		Type: types.Variable("T", &f64Constraint),
	}
	for _, p := range params {
		inputs = append(inputs, types.Param{Name: p, Type: hertz()})
	}
	return &symbol.Symbol{
		Name: name,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecFlow,
		Type: types.Function(types.FunctionProperties{
			Inputs: inputs,
			Outputs: types.Params{{
				Name: ir.DefaultOutputParam,
				Type: types.WithUnitOf(types.F64(), inputs[0].Type),
			}},
		}),
		Trigger:          symbol.TriggerInput(ir.DefaultInputParam),
		Doc:              d,
		AnalyzeArguments: analyzeCutoffArguments(kind),
	}
}

// analyzeCutoffArguments returns a hook that reports a literal cutoff that is not
// positive, and literal band_pass cutoffs where low is not below high.
func analyzeCutoffArguments(kind filterKind) symbol.ArgumentsHook {
	params := kind.cutoffParams()
	return func(
		diags *diagnostics.Diagnostics,
		_ antlr.ParserRuleContext,
		args []symbol.Argument,
	) {
		values := make(map[string]float64, len(params))
		var highArg symbol.Argument
		for _, arg := range args {
			param := arg.Name
			if param == "" && arg.Index < len(params) {
				param = params[arg.Index]
			}
			if !slices.Contains(params, param) {
				continue
			}
			value, ok := literalCutoff(arg)
			if !ok {
				continue
			}
			if !(value > 0) {
				diags.Add(
					acodes.FuncArgValue.Atf(arg.AST, "%s must be positive", param),
				)
				continue
			}
			values[param] = value
			if param == highInputParam {
				highArg = arg
			}
		}
		low, okLow := values[lowInputParam]
		high, okHigh := values[highInputParam]
		if okLow && okHigh && low >= high {
			diags.Add(acodes.FuncArgValue.Atf(
				highArg.AST, "%s must be above %s", highInputParam, lowInputParam,
			))
		}
	}
}

// literalCutoff returns the value in Hz of a literal cutoff argument. ok is false for
// an argument that is not a numeric literal of a frequency.
func literalCutoff(arg symbol.Argument) (value float64, ok bool) {
	if arg.Expr == nil || !parser.IsLiteral(arg.Expr) {
		return 0, false
	}
	lit := parser.GetLiteral(arg.Expr)
	if lit == nil || lit.NumericLiteral() == nil {
		return 0, false
	}
	parsed, err := literal.Parse(lit, hertz())
	if err != nil {
		return 0, false
	}
	value = telem.CastNumeric[float64](parsed.Value)
	if parser.IsNegatedLiteral(arg.Expr) {
		value = -value
	}
	return value, true
}

// cutoffs holds the cutoffs of a filter in Hz.
type cutoffs struct {
	Cutoff float64 `json:"cutoff"`
	Low    float64 `json:"low"`
	High   float64 `json:"high"`
}

var cutoffsSchema = zyn.Object(map[string]zyn.Schema{
	cutoffInputParam: zyn.Number().Float64().Optional().Coerce(),
	lowInputParam:    zyn.Number().Float64().Optional().Coerce(),
	highInputParam:   zyn.Number().Float64().Optional().Coerce(),
})

// check returns a validation error when a cutoff of kind is not positive and finite, or
// when the low cutoff of band_pass is not below its high cutoff.
func (c cutoffs) check(kind filterKind) error {
	values := map[string]float64{
		cutoffInputParam: c.Cutoff,
		lowInputParam:    c.Low,
		highInputParam:   c.High,
	}
	for _, p := range kind.cutoffParams() {
		if v := values[p]; !(v > 0) || math.IsInf(v, 1) {
			return errors.Wrapf(
				validate.ErrValidation, "%s %s must be positive and finite", kind, p,
			)
		}
	}
	if kind == bandPassKind && c.Low >= c.High {
		return errors.Wrapf(
			validate.ErrValidation,
			"%s %s must be above %s",
			kind,
			highInputParam,
			lowInputParam,
		)
	}
	return nil
}

// top returns the highest cutoff of kind.
func (c cutoffs) top(kind filterKind) float64 {
	if kind == bandPassKind {
		return c.High
	}
	return c.Cutoff
}

// createCutoffs validates the fixed cutoffs of a filter node. A var-bound cutoff
// passes; Next checks its live values.
func createCutoffs(kind filterKind, inputs types.Params) error {
	for _, p := range inputs {
		if p.Type.Kind == types.KindVarRef && p.Name != ir.DefaultInputParam {
			return nil
		}
	}
	var c cutoffs
	if err := cutoffsSchema.Parse(inputs.ValueMap(), &c); err != nil {
		return err
	}
	return c.check(kind)
}

func createFilter(cfg node.Config, kind filterKind) (node.Node, error) {
	inputIdx, err := cfg.State.ResolveInput(ir.DefaultInputParam)
	if err != nil {
		return nil, err
	}
	dataType := cfg.State.Input(inputIdx).DataType
	at, ok := sampleOps.For(dataType)
	if !ok || dataType == telem.TimestampT {
		return nil, errors.Newf(
			"the function %s does not support data type %s",
			cfg.Node.Type,
			dataType,
		)
	}
	if err = createCutoffs(kind, cfg.Node.Inputs); err != nil {
		return nil, err
	}
	return &filterNode{
		State:    cfg.State,
		sampleAt: at,
		inputIdx: inputIdx,
		kind:     kind,
	}, nil
}

// lowPass is one first-order low-pass stage in exponential form.
type lowPass struct {
	y      float64
	primed bool
}

// next folds x, sampled dt seconds after the last sample, into the stage at the cutoff
// fc, and returns the output. The first sample primes the stage to x.
func (l *lowPass) next(x, fc, dt float64) float64 {
	if !l.primed {
		l.y, l.primed = x, true
		return x
	}
	l.y += -math.Expm1(-2*math.Pi*fc*dt) * (x - l.y)
	return l.y
}

type filterNode struct {
	*node.State
	sampleAt sampleFn
	inputIdx int
	kind     filterKind
	// first is the low-pass stage of every kind. second is the low-pass stage at the
	// high cutoff of band_pass.
	first, second lowPass
	// last is the latest stamp of a finite sample.
	last telem.TimeStamp
	// out is the last output for a finite sample.
	out float64
	// nyquistSteps is the number of time steps in a row with the top cutoff near the
	// Nyquist frequency.
	nyquistSteps int
	// invalidReported is true once Next reported invalid live cutoffs, so it reports
	// once until they are valid again.
	invalidReported bool
	// nyquistReported is true once Next reported a cutoff near the Nyquist frequency,
	// so it reports once until a reset.
	nyquistReported bool
}

var _ node.Node = (*filterNode)(nil)

func (f *filterNode) Reset(ctx node.Context) {
	f.State.Reset(ctx)
	f.first, f.second = lowPass{}, lowPass{}
	f.last, f.out, f.nyquistSteps = 0, 0, 0
	f.invalidReported, f.nyquistReported = false, false
}

func (f *filterNode) Next(ctx node.Context) {
	if !f.RefreshInputs() || f.InputStale(f.inputIdx) {
		return
	}
	c := f.liveCutoffs()
	if err := c.check(f.kind); err != nil {
		if !f.invalidReported {
			ctx.ReportError(err)
			f.invalidReported = true
		}
		return
	}
	f.invalidReported = false
	data, stamps := f.Input(f.inputIdx), f.InputTime(f.inputIdx)
	n := int(data.Len())
	if n == 0 {
		return
	}
	timed := f.HasTime(f.inputIdx)
	out, outTime := f.Output(0), f.OutputTime(0)
	*out, *outTime = out.Resized(int64(n)), outTime.Resized(int64(n))
	for i := range n {
		stamp := ctx.Now
		if timed {
			stamp = stamps.ValueAt[telem.TimeStamp](i)
		}
		out.SetValueAt(i, f.step(ctx, f.sampleAt(data, i), stamp, c))
		outTime.SetValueAt(i, stamp)
	}
	out.Alignment, out.TimeRange = data.Alignment, data.TimeRange
	outTime.Alignment, outTime.TimeRange = data.Alignment, data.TimeRange
	f.Emit(ctx, 0)
}

func (f *filterNode) liveCutoffs() cutoffs {
	if f.kind == bandPassKind {
		return cutoffs{
			Low:  f.NumericInput[float64](lowInputParam),
			High: f.NumericInput[float64](highInputParam),
		}
	}
	return cutoffs{Cutoff: f.NumericInput[float64](cutoffInputParam)}
}

// step filters x, stamped stamp, and returns the output.
func (f *filterNode) step(
	ctx node.Context,
	x float64,
	stamp telem.TimeStamp,
	c cutoffs,
) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	dt := 0.0
	if f.first.primed {
		if stamp <= f.last {
			return f.out
		}
		dt = float64(stamp-f.last) / float64(telem.Second)
		f.warnNearNyquist(ctx, c, dt)
	}
	f.last = stamp
	switch f.kind {
	case lowPassKind:
		f.out = f.first.next(x, c.Cutoff, dt)
	case highPassKind:
		f.out = x - f.first.next(x, c.Cutoff, dt)
	case bandPassKind:
		f.out = f.second.next(x-f.first.next(x, c.Low, dt), c.High, dt)
	default:
		panic("unknown filter kind " + f.kind.String())
	}
	return f.out
}

// warnNearNyquist reports, once until a reset, a top cutoff that is at or above
// nyquistRatio of the sample rate for nyquistRun time steps in a row. dt is the
// current time step in seconds.
func (f *filterNode) warnNearNyquist(ctx node.Context, c cutoffs, dt float64) {
	fc := c.top(f.kind)
	if fc*dt < nyquistRatio {
		f.nyquistSteps = 0
		return
	}
	f.nyquistSteps++
	if f.nyquistReported || f.nyquistSteps < nyquistRun {
		return
	}
	f.nyquistReported = true
	ctx.ReportError(node.Warning{
		Message:     nyquistMessage,
		Description: fmt.Sprintf(nyquistDescription, f.kind, fc, 1/dt),
	})
}
