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
	"math"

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
	"github.com/synnaxlabs/x/telem/op"
	"github.com/synnaxlabs/x/validate"
)

const (
	movingAvgSymbolName = "moving_avg"
	windowError         = "moving_avg needs exactly one positive count or duration"
)

var movingAvgDoc = doc.New(
	doc.Paragraph(
		"Computes a sliding average over the last count samples or the samples in "+
			"the last duration. Set exactly one of the two. Output is always f64 in "+
			"the unit of the input, one value for each input sample.",
	),
	doc.Divider(),
	doc.Code(
		"arc",
		"sensor -> math.moving_avg(count=10) -> output\n"+
			"sensor -> math.moving_avg(duration=5s) -> output",
	),
	doc.Divider(),
	doc.Paragraph(
		"Until count samples arrive, the output averages the samples so far. A "+
			"duration window holds the samples stamped after the current stamp minus "+
			"the duration. A NaN in the window makes the output NaN until the NaN "+
			"leaves the window.",
	),
)

func newMovingAvgSymbol() *symbol.Symbol {
	input := types.Variable("T", &f64Constraint)
	return &symbol.Symbol{
		Name: movingAvgSymbolName,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecFlow,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Name: ir.DefaultInputParam, Type: input},
				{
					Name:  durationInputParam,
					Type:  types.TimeSpan(),
					Value: telem.TimeSpanZero,
				},
				{Name: countInputParam, Type: types.I64(), Value: 0},
			},
			Outputs: types.Params{{
				Name: ir.DefaultOutputParam,
				Type: types.WithUnitOf(types.F64(), input),
			}},
		}),
		Trigger:          symbol.TriggerInput(ir.DefaultInputParam),
		Doc:              movingAvgDoc,
		AnalyzeArguments: analyzeWindowArguments,
	}
}

// windowParams lists the window params in their positional order.
var windowParams = []string{durationInputParam, countInputParam}

// analyzeWindowArguments reports a call that sets both window params or neither, and
// a literal window value that is not positive.
func analyzeWindowArguments(
	diags *diagnostics.Diagnostics,
	site antlr.ParserRuleContext,
	args []symbol.Argument,
) {
	var set []symbol.Argument
	for _, arg := range args {
		param := arg.Name
		if param == "" && arg.Index < len(windowParams) {
			param = windowParams[arg.Index]
		}
		if param != durationInputParam && param != countInputParam {
			continue
		}
		arg.Name = param
		set = append(set, arg)
		if value, ok := literalWindowValue(arg); ok && value <= 0 {
			diags.Add(acodes.FuncArgValue.Atf(
				arg.AST, "%s must be positive", param,
			))
		}
	}
	switch len(set) {
	case 0:
		diags.Add(acodes.FuncArgMissing.Atf(
			site, "%s needs a count or a duration", movingAvgSymbolName,
		))
	case 1:
	default:
		diags.Add(acodes.FuncArgValue.Atf(
			set[1].AST,
			"%s takes a count or a duration, not both",
			movingAvgSymbolName,
		))
	}
}

// literalWindowValue returns the value of a literal window argument. ok is false for
// an argument that is not a numeric literal of the param's type.
func literalWindowValue(arg symbol.Argument) (value int64, ok bool) {
	if arg.Expr == nil || !parser.IsLiteral(arg.Expr) {
		return 0, false
	}
	lit := parser.GetLiteral(arg.Expr)
	if lit == nil || lit.NumericLiteral() == nil {
		return 0, false
	}
	t := types.I64()
	if arg.Name == durationInputParam {
		t = types.TimeSpan()
	}
	parsed, err := literal.Parse(lit, t)
	if err != nil {
		return 0, false
	}
	value = telem.CastNumeric[int64](parsed.Value)
	if parser.IsNegatedLiteral(arg.Expr) {
		value = -value
	}
	return value, true
}

// validateWindow returns a validation error when count and duration do not set exactly
// one window. A var-bound param passes; Next checks its live values.
func validateWindow(inputs types.Params) error {
	var w windowInputs
	for _, p := range inputs {
		if p.Type.Kind == types.KindVarRef &&
			(p.Name == countInputParam || p.Name == durationInputParam) {
			return nil
		}
	}
	if err := windowInputsSchema.Parse(inputs.ValueMap(), &w); err != nil {
		return err
	}
	return w.check()
}

func (w windowInputs) check() error {
	if (w.Count > 0) == (w.Duration > 0) {
		return errors.Wrapf(validate.ErrValidation, windowError)
	}
	return nil
}

func createMovingAvg(cfg node.Config) (node.Node, error) {
	inputIdx, err := cfg.State.ResolveInput(ir.DefaultInputParam)
	if err != nil {
		return nil, err
	}
	dataType := cfg.State.Input(inputIdx).DataType
	at, ok := sampleOps.For(dataType)
	if !ok || dataType == telem.TimestampT {
		return nil, errors.Newf(
			"the function %s does not support data type %s",
			movingAvgSymbolName,
			dataType,
		)
	}
	if err = validateWindow(cfg.Node.Inputs); err != nil {
		return nil, err
	}
	return &movingAvgNode{State: cfg.State, inputIdx: inputIdx, sampleAt: at}, nil
}

type sampleFn = func(telem.Series, int) float64

func sampleAt[T telem.NumericSample](s telem.Series, i int) float64 {
	return float64(s.ValueAt[T](i))
}

var sampleOps = op.Numeric[sampleFn]{
	F64: sampleAt[float64],
	F32: sampleAt[float32],
	I64: sampleAt[int64],
	I32: sampleAt[int32],
	I16: sampleAt[int16],
	I8:  sampleAt[int8],
	U64: sampleAt[uint64],
	U32: sampleAt[uint32],
	U16: sampleAt[uint16],
	U8:  sampleAt[uint8],
}

type windowSample struct {
	value float64
	stamp telem.TimeStamp
}

type movingAvgNode struct {
	*node.State
	sampleAt sampleFn
	inputIdx int
	// window holds the samples of the average, oldest first.
	window []windowSample
	sum    movingSum
	// reported is true once Next reported an invalid live window, so it reports once.
	reported bool
}

var _ node.Node = (*movingAvgNode)(nil)

func (m *movingAvgNode) Reset(ctx node.Context) {
	m.State.Reset(ctx)
	m.window = m.window[:0]
	m.sum = movingSum{}
	m.reported = false
}

func (m *movingAvgNode) Next(ctx node.Context) {
	if !m.RefreshInputs() || m.InputStale(m.inputIdx) {
		return
	}
	w := windowInputs{
		Count:    m.NumericInput[int64](countInputParam),
		Duration: telem.TimeSpan(m.NumericInput[int64](durationInputParam)),
	}
	if err := w.check(); err != nil {
		if !m.reported {
			ctx.ReportError(err)
			m.reported = true
		}
		return
	}
	m.reported = false
	data, stamps := m.Input(m.inputIdx), m.InputTime(m.inputIdx)
	n := int(data.Len())
	if n == 0 {
		return
	}
	timed := m.HasTime(m.inputIdx)
	out, outTime := m.Output(0), m.OutputTime(0)
	*out, *outTime = out.Resized(int64(n)), outTime.Resized(int64(n))
	for i := range n {
		stamp := ctx.Now
		if timed {
			stamp = stamps.ValueAt[telem.TimeStamp](i)
		}
		m.evict(w, stamp)
		value := m.sampleAt(data, i)
		m.window = append(m.window, windowSample{value: value, stamp: stamp})
		m.sum.add(value)
		out.SetValueAt(i, m.sum.mean(len(m.window)))
		outTime.SetValueAt(i, stamp)
	}
	out.Alignment, out.TimeRange = data.Alignment, data.TimeRange
	outTime.Alignment, outTime.TimeRange = data.Alignment, data.TimeRange
	m.Emit(ctx, 0)
}

// evict drops the samples that leave the window when a sample stamped stamp joins it.
func (m *movingAvgNode) evict(w windowInputs, stamp telem.TimeStamp) {
	drop := 0
	if w.Count > 0 {
		drop = max(len(m.window)-int(w.Count)+1, 0)
	} else {
		for drop < len(m.window) &&
			telem.TimeSpan(stamp-m.window[drop].stamp) >= w.Duration {
			drop++
		}
	}
	for _, s := range m.window[:drop] {
		m.sum.remove(s.value)
	}
	m.window = m.window[drop:]
	if len(m.window) == 0 {
		m.sum = movingSum{}
	}
}

// movingSum is a running sum that samples join and leave. It keeps a Neumaier
// compensation term, so the sum does not drift as samples leave. It counts NaN and
// infinite samples apart from the sum, so the mean recovers once they leave.
type movingSum struct {
	sum, compensation   float64
	nan, posInf, negInf int
}

func (s *movingSum) add(v float64) { s.update(v, 1) }

func (s *movingSum) remove(v float64) { s.update(v, -1) }

func (s *movingSum) update(v float64, sign int) {
	switch {
	case math.IsNaN(v):
		s.nan += sign
	case math.IsInf(v, 1):
		s.posInf += sign
	case math.IsInf(v, -1):
		s.negInf += sign
	default:
		if sign < 0 {
			v = -v
		}
		t := s.sum + v
		if math.Abs(s.sum) >= math.Abs(v) {
			s.compensation += (s.sum - t) + v
		} else {
			s.compensation += (v - t) + s.sum
		}
		s.sum = t
	}
}

func (s *movingSum) mean(n int) float64 {
	switch {
	case s.nan > 0 || (s.posInf > 0 && s.negInf > 0):
		return math.NaN()
	case s.posInf > 0:
		return math.Inf(1)
	case s.negInf > 0:
		return math.Inf(-1)
	}
	return (s.sum + s.compensation) / float64(n)
}
