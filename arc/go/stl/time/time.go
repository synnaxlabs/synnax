// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package time defines the Arc time module: the interval, wait, and now nodes and the
// format function.
package time

import (
	"context"
	"strings"
	stdtime "time"

	"github.com/antlr4-go/antlr/v4"
	acodes "github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/channels"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lsp/doc"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/tz"
	"github.com/synnaxlabs/x/validate"
	"github.com/tetratelabs/wazero"
)

const (
	intervalSymbolName = "interval"
	waitSymbolName     = "wait"
	nowSymbolName      = "now"
	ofSymbolName       = "of"
	channelInputParam  = "channel"
	formatSymbolName   = "format"
	formatInputParam   = "format"
	tzInputParam       = "tz"
	formatFailed       = "Failed to format timestamp"
	invalidHandle      = "The Arc runtime passed an invalid string handle."
	periodInputParam   = "period"
	durationInputParam = "duration"
	name               = "time"
)

// iso8601Layout is time.RFC3339Nano. Trailing fraction zeros are trimmed, so the
// output matches the C++ runtime's Timestamp::iso8601 byte for byte.
const iso8601Layout = "2006-01-02T15:04:05.999999999Z07:00"

var (
	intervalDoc = doc.New(
		doc.Paragraph("Fires repeatedly at a specified period."),
		doc.Divider(),
		doc.Code("arc", "time.interval(period=1s) -> tick"),
	)
	waitDoc = doc.New(
		doc.Paragraph("Fires once after a specified duration."),
		doc.Divider(),
		doc.Code("arc", "time.wait(duration=500ms) -> done"),
	)
	nowDoc = doc.New(
		doc.Paragraph("Returns the current timestamp."),
		doc.Divider(),
		doc.Code("arc", "t := time.now()"),
	)
	ofDoc = doc.New(
		doc.Paragraph(
			"Returns the timestamp of the sample that a read of a channel gives. "+
				"As a flow source, emits the timestamps of each new series of the "+
				"channel.",
		),
		doc.Divider(),
		doc.Code(
			"arc",
			"alarm_at = time.of(pressure)\ntime.of(pressure) -> pressure_stamps",
		),
	)
	formatDoc = doc.New(
		doc.Paragraph(
			"Formats a timestamp with strftime codes, in UTC or IANA time zone. "+
				"Without a format, prints ISO 8601.",
		),
		doc.Divider(),
		doc.Code("arc", "t_str := time.format(time.now())\n"+
			"day := time.format(time.now(), \"%Y-%m-%d\")\n"+
			"clock := time.format(time.now(), \"%H:%M %Z\", \"America/Denver\")"),
	)
	moduleDoc = doc.New(
		doc.Paragraph(
			"Time-related primitives: reading the current timestamp and the " +
				"timestamp of a channel's sample, string formatting, firing periodic " +
				"intervals, and waiting fixed durations.",
		),
	)
)

// NewSymbols returns a fresh slice of ambient prelude symbols this package
// contributes: the time module plus the deprecated bare aliases (interval,
// wait, now) whose Deprecated fields point at the canonical members.
func NewSymbols() []*symbol.Symbol {
	interval := triggerSymbol(intervalSymbolName, periodInputParam, intervalDoc)
	interval.ReciprocalInput = periodInputParam
	wait := triggerSymbol(waitSymbolName, durationInputParam, waitDoc)
	now := &symbol.Symbol{
		Name: nowSymbolName,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecBoth,
		Type: types.Function(types.FunctionProperties{
			Outputs: types.Params{
				{Name: ir.DefaultOutputParam, Type: types.TimeStamp()},
			},
		}),
		Trigger: symbol.TriggerOnly,
		Doc:     nowDoc,
	}
	format := &symbol.Symbol{
		Name: formatSymbolName,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecWASM,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Name: ir.DefaultInputParam, Type: types.TimeStamp()},
				{Name: formatInputParam, Type: types.String(), Value: ""},
				{Name: tzInputParam, Type: types.String(), Value: ""},
			},
			Outputs: types.Params{
				{Name: ir.DefaultOutputParam, Type: types.String()},
			},
		}),
		Trigger: symbol.TriggerOnly,
		Doc:     formatDoc,
	}
	mod := &symbol.Symbol{Name: name, Kind: symbol.KindModule, Doc: moduleDoc}
	mod.AddChild(interval, wait, now, format, OfSymbol())
	intervalBare := *interval
	intervalBare.Deprecated = interval
	waitBare := *wait
	waitBare.Deprecated = wait
	nowBare := *now
	nowBare.Deprecated = now
	return []*symbol.Symbol{mod, &intervalBare, &waitBare, &nowBare}
}

// OfSymbol returns a new symbol of time.of, which takes a channel and returns the
// timestamp of its sample.
func OfSymbol() *symbol.Symbol {
	return &symbol.Symbol{
		Name: ofSymbolName,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecBoth,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{{
				Name: channelInputParam,
				Type: types.ReadChan(types.Variable("T", nil)),
			}},
			Outputs: types.Params{
				{Name: ir.DefaultOutputParam, Type: types.TimeStamp()},
			},
		}),
		Trigger:          symbol.TriggerOnly,
		Doc:              ofDoc,
		AnalyzeArguments: nameChannelMismatch,
	}
}

// nameChannelMismatch rewords the type mismatch of an argument that is not a channel,
// which names the channel type of any value as "chan unknown", to "a channel".
func nameChannelMismatch(
	diags *diagnostics.Diagnostics,
	_ antlr.ParserRuleContext,
	args []symbol.Argument,
) {
	for _, arg := range args {
		if arg.AST == nil {
			continue
		}
		for _, i := range diags.AtLocation(diagnostics.TokenStart(arg.AST.GetStart())) {
			if d := &(*diags)[i]; d.Code == acodes.TypeMismatch.Code {
				d.Message = strings.Replace(d.Message, "chan unknown", "a channel", 1)
			}
		}
	}
}

// triggerSymbol returns a flow function that takes one positive span input and
// fires a u8 output.
func triggerSymbol(symbolName, param string, d doc.Doc) *symbol.Symbol {
	return &symbol.Symbol{
		Name: symbolName,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecFlow,
		Type: types.Function(types.FunctionProperties{
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.U8()}},
			Inputs:  types.Params{{Name: param, Type: types.TimeSpan()}},
		}),
		Trigger:          symbol.TriggerOnly,
		Doc:              d,
		AnalyzeArguments: rejectNonPositiveSpan(param),
	}
}

// rejectNonPositiveSpan returns an AnalyzeArguments hook that rejects a
// literal non-positive span bound to the named param. Non-literal arguments
// pass through; the runtime guard covers their live values.
func rejectNonPositiveSpan(param string) symbol.ArgumentsHook {
	return func(
		diags *diagnostics.Diagnostics,
		_ antlr.ParserRuleContext,
		args []symbol.Argument,
	) {
		for _, arg := range args {
			if arg.Name != param && (arg.Name != "" || arg.Index != 0) {
				continue
			}
			if arg.Expr == nil || !parser.IsLiteral(arg.Expr) {
				continue
			}
			lit := parser.GetLiteral(arg.Expr)
			if lit == nil || lit.NumericLiteral() == nil {
				continue
			}
			// Type mismatches are the analyzer's to report, not the hook's.
			parsed, err := literal.Parse(lit, types.TimeSpan())
			if err != nil {
				continue
			}
			var span telem.TimeSpan
			switch v := parsed.Value.(type) {
			case telem.TimeSpan:
				span = v
			case int64:
				span = telem.TimeSpan(v)
			default:
				continue
			}
			if _, negated := parser.SoleOperand(arg.Expr); negated {
				span = -span
			}
			if span <= 0 {
				diags.Add(acodes.FuncArgValue.Atf(
					arg.AST, "%s must be positive, got %s", param, span,
				))
			}
		}
	}
}

// Host is the runtime host-side support for the time module: it registers
// the `now` and `format` WASM host functions and acts as the node factory for
// interval, wait, and now.
type Host struct {
	// now is the current cycle's stamp, set by the runtime loop before each pass.
	// The `now` WASM binding is called from guest code, which has no node Context
	// to read, so the value is pushed here instead.
	now      telem.TimeStamp
	strings  *stlstrings.ProgramState
	channels *channels.ProgramState
	report   Reporter
	// zones resolves the zone names passed to `format`.
	zones *tz.Database
}

// Reporter sends a warning to the task that runs the program.
type Reporter func(ctx context.Context, message, description string)

// SetNow binds the cycle stamp the `now` host function returns for the coming pass.
// The runtime loop calls it before every Scheduler.Next.
func (h *Host) SetNow(now telem.TimeStamp) { h.now = now }

// NewHost registers the time module's `now`, `of`, and `format` WASM host bindings
// with rt and returns a Host handle that acts as the node factory for interval, wait,
// now, and of. channelState gives the timestamps of channel samples, and is required.
// stringState backs the `format` return value, and report receives the warnings
// `format` raises. Both are required when rt is set.
func NewHost(
	ctx context.Context,
	rt wazero.Runtime,
	stringState *stlstrings.ProgramState,
	channelState *channels.ProgramState,
	report Reporter,
) (*Host, error) {
	v := validate.New()
	v.NotNil("channels", channelState)
	if rt != nil {
		v.NotNil("strings", stringState)
		v.NotNil("report", report)
	}
	if err := v.Error(); err != nil {
		return nil, err
	}
	h := &Host{strings: stringState, channels: channelState, report: report}
	if rt == nil {
		return h, nil
	}
	h.zones = tz.Open()
	builder := rt.NewHostModuleBuilder(name)
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context) uint64 {
			return uint64(h.now)
		}).Export(nowSymbolName)
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, key uint32) uint64 {
			return uint64(h.channels.ReadStamp(key))
		}).Export(ofSymbolName)
	builder = builder.NewFunctionBuilder().
		WithFunc(func(ctx context.Context, v int64, format, zone uint32) uint32 {
			f, fOK := h.strings.Get(format)
			z, zOK := h.strings.Get(zone)
			if !fOK || !zOK {
				h.report(ctx, formatFailed, invalidHandle)
				return 0
			}
			loc := stdtime.UTC
			if z != "" {
				var err error
				if loc, err = h.zones.Load(z); err != nil {
					h.report(ctx, formatFailed, `The time zone "`+z+`" is invalid.`)
					return 0
				}
			}
			return h.strings.Create(formatTimeStamp(telem.TimeStamp(v), f, loc))
		}).Export(formatSymbolName)
	if _, err := builder.Instantiate(ctx); err != nil {
		return nil, err
	}
	return h, nil
}

// formatTimeStamp renders ts in loc. An empty format selects ISO 8601.
func formatTimeStamp(ts telem.TimeStamp, format string, loc *stdtime.Location) string {
	if format == "" {
		return ts.Time().In(loc).Format(iso8601Layout)
	}
	return strftime(ts, format, loc)
}

// ModuleName implements the node module lookup.
func (*Host) ModuleName() string { return name }

// BareNames returns the deprecated bare names that the Host still creates nodes for.
func (*Host) BareNames() []string {
	return []string{intervalSymbolName, waitSymbolName, nowSymbolName}
}

func (h *Host) Create(cfg node.Config) (node.Node, error) {
	switch cfg.Node.Type {
	case intervalSymbolName:
		if err := validateSpan(cfg.Node.Inputs, periodInputParam); err != nil {
			return nil, err
		}
		return &interval{State: cfg.State}, nil

	case waitSymbolName:
		if err := validateSpan(cfg.Node.Inputs, durationInputParam); err != nil {
			return nil, err
		}
		return &wait{State: cfg.State, startTime: -1}, nil

	case nowSymbolName:
		return &now{State: cfg.State}, nil

	case ofSymbolName:
		return channels.NewTimeSource(cfg, h.channels)

	default:
		return nil, query.ErrNotFound
	}
}

// validateSpan returns query.ErrNotFound when the named span input is missing, and a
// validation error when a compile-time value is not a positive telem.TimeSpan. A
// var-bound input passes; the runtime guard covers its live values.
func validateSpan(inputs types.Params, name string) error {
	p, ok := inputs.Get(name)
	if !ok {
		return query.ErrNotFound
	}
	if p.Type.Kind == types.KindVarRef {
		return nil
	}
	span, ok := p.Value.(telem.TimeSpan)
	if !ok {
		return validate.PathedError(
			errors.Wrapf(
				validate.ErrInvalidType,
				"expected type telem.TimeSpan, received %T",
				p.Value,
			),
			p.Name,
		)
	}
	if span > 0 {
		return nil
	}
	return validate.PathedError(
		errors.Wrapf(validate.ErrValidation, "must be positive, not %s", span),
		p.Name,
	)
}

// liveSpan returns the named input's current span: the referenced variable's
// latest value when var-bound, else the value stamped at compile time.
func liveSpan(s *node.State, name string) telem.TimeSpan {
	return telem.TimeSpan(s.NumericInput[int64](name))
}

// spanGuard guards a live timer span against non-positive values. It reports
// the first offense only, so a parked node does not re-report on every pass.
type spanGuard struct{ reported bool }

// usable reports whether span can drive a deadline. A non-positive span
// reports a validation error naming label and returns false.
func (g *spanGuard) usable(ctx node.Context, span telem.TimeSpan, label string) bool {
	if span > 0 {
		g.reported = false
		return true
	}
	if !g.reported {
		ctx.ReportError(errors.Wrapf(
			validate.ErrValidation, "The %s must be positive, not %s", label, span,
		))
		g.reported = true
	}
	return false
}

func (g *spanGuard) reset() { g.reported = false }

// due returns start + span, or telem.TimeSpanMax when the sum overflows.
func due(start, span telem.TimeSpan) telem.TimeSpan {
	if start > 0 && span > telem.TimeSpanMax-start {
		return telem.TimeSpanMax
	}
	return start + span
}

// interval is a node that fires repeatedly at a specified period.
type interval struct {
	*node.State
	// lastFired is the elapsed time of the last scheduled fire. It is valid only when
	// started is true.
	lastFired telem.TimeSpan
	started   bool
	guard     spanGuard
}

func (i *interval) Next(ctx node.Context) {
	period := liveSpan(i.State, periodInputParam)
	// A non-positive period would keep the deadline permanently in the past,
	// spinning the scheduler loop. Park without a deadline until the node runs
	// again, such as when its stage is entered again.
	if !i.guard.usable(ctx, period, "interval period") {
		return
	}
	// The first usable run puts the first fire at now, so the interval fires on its
	// first timer tick.
	if !i.started {
		i.lastFired = ctx.Elapsed - period
		i.started = true
	}
	deadline := due(i.lastFired, period)
	// A timer never fires before its deadline. An early wake re-arms it.
	if ctx.Reason != node.ReasonTimerTick || ctx.Elapsed < deadline {
		ctx.MarkSelfChanged()
		ctx.SetDeadline(deadline)
		return
	}
	// Fires count from the schedule, so a late fire does not delay the fires after
	// it. A fire more than one period late skips the fires it missed.
	late := ctx.Elapsed - deadline
	i.lastFired = deadline + late - late%period
	ctx.MarkSelfChanged()
	ctx.SetDeadline(due(i.lastFired, period))
	output := i.Output(0)
	outputTime := i.OutputTime(0)
	*output = output.Resized(1)
	*outputTime = outputTime.Resized(1)
	output.SetValueAt(0, uint8(1))
	outputTime.SetValueAt(0, ctx.Now)
	i.Emit(ctx, 0)
}

// Reset resets the interval so it fires immediately on the next timer tick.
func (i *interval) Reset(ctx node.Context) {
	i.State.Reset(ctx)
	i.started = false
	i.guard.reset()
}

// wait is a one-shot timer that fires once after a specified duration.
type wait struct {
	*node.State
	startTime telem.TimeSpan
	fired     bool
	guard     spanGuard
}

func (w *wait) Next(ctx node.Context) {
	if w.fired {
		return
	}
	duration := liveSpan(w.State, durationInputParam)
	// A non-positive duration is a configuration error, not an instant fire.
	// Park without a deadline until the node runs again, such as when its stage
	// is entered again.
	if !w.guard.usable(ctx, duration, "wait duration") {
		return
	}
	if w.startTime < 0 {
		w.startTime = ctx.Elapsed
	}
	// A timer never fires before its deadline. An early wake re-arms it.
	if ctx.Reason != node.ReasonTimerTick ||
		ctx.Elapsed-w.startTime < duration {
		ctx.MarkSelfChanged()
		ctx.SetDeadline(due(w.startTime, duration))
		return
	}
	w.fired = true
	output := w.Output(0)
	outputTime := w.OutputTime(0)
	*output = output.Resized(1)
	*outputTime = outputTime.Resized(1)
	output.SetValueAt(0, uint8(1))
	outputTime.SetValueAt(0, ctx.Now)
	w.Emit(ctx, 0)
}

func (w *wait) Reset(ctx node.Context) {
	w.State.Reset(ctx)
	w.startTime = -1
	w.fired = false
	w.guard.reset()
}

// now outputs the current wall-clock timestamp when triggered.
type now struct {
	*node.State
}

func (n *now) Next(ctx node.Context) {
	ts := ctx.Now
	output := n.Output(0)
	outputTime := n.OutputTime(0)
	*output = output.Resized(1)
	*outputTime = outputTime.Resized(1)
	output.SetValueAt(0, ts)
	outputTime.SetValueAt(0, ts)
	n.Emit(ctx, 0)
}

func (n *now) Reset(ctx node.Context) { n.State.Reset(ctx) }
