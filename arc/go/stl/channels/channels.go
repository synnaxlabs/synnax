// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package channels gives Arc programs access to Synnax channels. It defines the on and
// write flow nodes and the host functions that read and write channel values.
package channels

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/zyn"
	"github.com/tetratelabs/wazero"
)

// Name is the module name.
const Name = "channels"

// NewSymbols returns a fresh slice of ambient prelude symbols this package
// contributes: the channels module plus `on` and `write` as bare globals so
// flow-mode programs can reference them without an import.
func NewSymbols() []*symbol.Symbol {
	numConstraint := new(types.NumericConstraint())
	mod := &symbol.Symbol{Name: Name, Kind: symbol.KindModule, Internal: true}
	mod.AddChild(
		symbol.InternalHostFunc(
			"read",
			types.Params{{Name: "ch", Type: types.I32()}},
			types.Params{{Name: "value", Type: types.Variable("T", numConstraint)}},
		),
		symbol.InternalHostFunc(
			"write",
			types.Params{
				{Name: "ch", Type: types.I32()},
				{Name: "value", Type: types.Variable("T", numConstraint)},
			},
			nil,
		),
	)
	return []*symbol.Symbol{
		mod,
		{
			Name: "on",
			Kind: symbol.KindFunction,
			Exec: symbol.ExecFlow,
			Type: types.Function(types.FunctionProperties{
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.Variable("T", nil)},
				},
				Inputs: types.Params{
					{Name: "channel", Type: types.ReadChan(types.Variable("T", nil))},
				},
			}),
			Trigger: symbol.TriggerOnly,
		},
		{
			Name: "write",
			Kind: symbol.KindFunction,
			Exec: symbol.ExecFlow,
			Type: types.Function(types.FunctionProperties{
				Inputs: types.Params{
					{Name: ir.DefaultInputParam, Type: types.Variable("T", nil)},
					{Name: "channel", Type: types.WriteChan(types.Variable("T", nil))},
				},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.U8()}},
			}),
			Trigger: symbol.TriggerInput(ir.DefaultInputParam),
		},
	}
}

// Host is the runtime host-side support for the channels module: it
// registers WASM host bindings (read/write per type) and acts as the node
// factory for `on` (source) and `write` (sink) flow nodes.
type Host struct {
	state *ProgramState
}

// NewHost registers the channels module's WASM host bindings with rt. ps is the
// channels ProgramState. seriesState and stringState hold the series and str values
// that the guest reads and writes by handle, and rt needs both.
func NewHost(
	ctx context.Context,
	rt wazero.Runtime,
	ps *ProgramState,
	seriesState *series.ProgramState,
	stringState *strings.ProgramState,
) (*Host, error) {
	h := &Host{state: ps}
	if rt == nil {
		return h, nil
	}
	builder := rt.NewHostModuleBuilder(Name)
	builder = bindNumber[uint8, uint32](builder, ps, "u8")
	builder = bindNumber[uint16, uint32](builder, ps, "u16")
	builder = bindNumber[uint32, uint32](builder, ps, "u32")
	builder = bindNumber[int8, uint32](builder, ps, "i8")
	builder = bindNumber[int16, uint32](builder, ps, "i16")
	builder = bindNumber[int32, uint32](builder, ps, "i32")
	builder = bindNumber[uint64, uint64](builder, ps, "u64")
	builder = bindNumber[int64, uint64](builder, ps, "i64")
	builder = bindBool(builder, ps)
	builder = bindNumber[float32, float32](builder, ps, "f32")
	builder = bindNumber[float64, float64](builder, ps, "f64")
	builder = bindStr(builder, ps, stringState)
	for suffix, dt := range seriesTypes {
		builder = bindSeries(builder, ps, seriesState, suffix, dt)
	}
	if _, err := builder.Instantiate(ctx); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *Host) Create(cfg node.Config) (node.Node, error) {
	switch cfg.Node.Type {
	case "on":
		return newSource(cfg, h.state, false)
	case "write":
		return newSink(cfg, h.state)
	default:
		return nil, query.ErrNotFound
	}
}

// NewTimeSource returns a node that emits, for each new series of the channel that cfg
// names, the timestamps of the series as both its data and its time. It pairs each
// series with its time as the on node does.
func NewTimeSource(cfg node.Config, ps *ProgramState) (node.Node, error) {
	return newSource(cfg, ps, true)
}

// channelInput returns the index of the channel input of cfg, or -1 when it has none,
// and the configured key of the channel.
func channelInput(cfg node.Config) (int, uint32, error) {
	channelIdx := -1
	if idx, terr := cfg.State.ResolveInput("channel"); terr == nil {
		channelIdx = idx
	}
	schema := valueFedSchema
	if cfg.State.RefSourced(channelIdx) {
		schema = edgeFedSchema
	}
	var inputs nodeInputs
	if err := schema.Parse(cfg.Node.Inputs.ValueMap(), &inputs); err != nil {
		return 0, 0, err
	}
	return channelIdx, inputs.Channel, nil
}

// newSource returns a source of the channel that cfg names. A source of times emits
// the timestamps of each series in place of its samples.
func newSource(cfg node.Config, ps *ProgramState, times bool) (node.Node, error) {
	channelIdx, key, err := channelInput(cfg)
	if err != nil {
		return nil, err
	}
	if len(cfg.Node.Outputs) != 1 {
		return nil, errors.Newf(
			"%s node %s has %d outputs, not 1",
			cfg.Node.Type,
			cfg.Node.Key,
			len(cfg.Node.Outputs),
		)
	}
	out := cfg.Node.Outputs[0].Type
	dataType, ok := out.ToTelem()
	if !ok {
		panic("arc: " + cfg.Node.Type + " node output type " + out.String() +
			" has no data type")
	}
	return &source{
		State:      cfg.State,
		key:        key,
		currKey:    key,
		channelIdx: channelIdx,
		state:      ps,
		dataType:   dataType,
		times:      times,
	}, nil
}

func newSink(cfg node.Config, ps *ProgramState) (node.Node, error) {
	channelIdx, key, err := channelInput(cfg)
	if err != nil {
		return nil, err
	}
	inputIdx, err := cfg.State.ResolveInput(ir.DefaultInputParam)
	if err != nil {
		return nil, err
	}
	s := &sink{
		State:      cfg.State,
		state:      ps,
		key:        key,
		inputIdx:   inputIdx,
		channelIdx: channelIdx,
	}
	in, ok := cfg.Node.Inputs.Get(ir.DefaultInputParam)
	if ok && in.Type.Kind == types.KindSeries {
		s.element, _ = in.Type.Unwrap().ToTelem()
	}
	return s, nil
}

// An unbound source or sink requires its channel key as an input value.
var valueFedSchema = zyn.Object(map[string]zyn.Schema{
	"channel": zyn.Uint32().Coerce(),
})

// An alias-bound source or sink takes its key from the binding edge at runtime.
var edgeFedSchema = zyn.Object(map[string]zyn.Schema{
	"channel": zyn.Uint32().Coerce().Optional(),
})

type nodeInputs struct {
	Channel uint32 `json:"channel"`
}

// boundKey returns the channel a node currently targets: the binding edge's
// latest key when present, otherwise the configured key.
func boundKey(s *node.State, channelIdx int, configured uint32) uint32 {
	if t := s.RefInput(channelIdx); t.Len() > 0 {
		return t.ValueAt[uint32](-1)
	}
	return configured
}

// maxStretches bounds the stretches of a bound clock that a source holds. Each break in
// the stamps of an index starts a stretch.
const maxStretches = 64

type source struct {
	*node.State
	state   *ProgramState
	key     uint32
	currKey uint32
	// channelIdx is the channel ref input's index; -1 when not alias-bound.
	channelIdx int
	// dataType is the type of the output, which each series converts to.
	dataType telem.DataType
	// times is true when the source emits the timestamps of each series as its data.
	times bool
	// cursor is the ingest number after the last series of the bound channel that the
	// source took or dropped. Only a series at or after it can fire.
	cursor uint64
	// mark is the highest end alignment that the source took or dropped in its current
	// stretch, the high 32 bits of mark, on markClock. A series of that clock in that
	// stretch can fire only from mark on.
	mark telem.Alignment
	// markClock is the clock of the series that set mark. A series of another clock
	// starts the mark again.
	markClock uint32
	// stretches holds the highest end alignment that the source took or dropped in each
	// of up to maxStretches stretches of a bound clock: the current one and the highest
	// of the others. A calculation can write the stamps of an earlier stretch under its
	// clock again, and the mark holds only the current stretch.
	stretches map[uint32]telem.Alignment
	// entryStamp is the cycle stamp of the last Reset. Samples stamped earlier were
	// taken before the stage was entered and are dropped.
	entryStamp telem.TimeStamp
}

// tail returns the samples of s from index from to the end.
func tail(s telem.Series, from int) telem.Series {
	offset := int64(from) * int64(s.DataType.Density())
	if s.DataType.IsVariable() {
		offset = 0
		for range from {
			_, n := telem.UnmarshalVariableSample(s.Data[offset:])
			offset += int64(n)
		}
	}
	return telem.Series{
		TimeRange:         s.TimeRange,
		DataType:          s.DataType,
		Data:              s.Data[offset:],
		Alignment:         s.Alignment + telem.Alignment(uint32(from)*s.Multiple()),
		AlignmentMultiple: s.AlignmentMultiple,
		Clock:             s.Clock,
		Unit:              s.Unit,
	}
}

// firstAtOrAfter returns the index of the first stamp in time at or after stamp, or
// time.Len() when every stamp is earlier.
func firstAtOrAfter(time telem.Series, stamp telem.TimeStamp) int {
	return sort.Search(int(time.Len()), func(i int) bool {
		return time.ValueAt[telem.TimeStamp](i) >= stamp
	})
}

// rebindTo re-points the source at key. A rebind is not a value:
// only values arriving afterward fire.
func (s *source) rebindTo(key uint32) {
	s.currKey = key
	s.mark, s.markClock, s.stretches = 0, 0, nil
	s.skipBuffered()
}

// skipBuffered moves the cursor and the mark past every buffered series of the bound
// channel.
func (s *source) skipBuffered() {
	b := s.state.reads[s.currKey]
	if b == nil {
		s.cursor = 0
		return
	}
	s.cursor = b.ingested
	if n := len(b.Series); n > 0 {
		s.raise(b.Series[n-1].Clock, b.Series[n-1].AlignmentBounds().Upper)
	}
}

// marked reports whether the mark holds the start of ser, or, for a series of a bound
// clock, whether its own stretch does.
func (s *source) marked(ser telem.Series) bool {
	lower := ser.Alignment
	if ser.Clock == s.currKey {
		return lower < s.stretches[lower.DomainIndex()]
	}
	return ser.Clock == s.markClock &&
		lower.DomainIndex() == s.mark.DomainIndex() &&
		lower < s.mark
}

// afterMark returns the samples of ser, a marked series, that can still fire. A writer
// of other data can repeat stamps of a bound clock together with stamps that the clock
// has not brought yet. A marked series on another clock has none.
func (s *source) afterMark(ser telem.Series) telem.Series {
	n := int(ser.Len())
	if ser.Clock != s.currKey {
		return tail(ser, n)
	}
	var (
		held = uint64(s.stretches[ser.Alignment.DomainIndex()] - ser.Alignment)
		step = uint64(ser.Multiple())
	)
	return tail(ser, int(min((held+step-1)/step, uint64(n))))
}

// raise moves the mark to end, the end of a series on clock, when the series is on
// another clock, in another stretch, or ends after the mark.
func (s *source) raise(clock uint32, end telem.Alignment) {
	if clock == s.currKey {
		if s.stretches == nil {
			s.stretches = make(map[uint32]telem.Alignment)
		}
		stretch := end.DomainIndex()
		held, ok := s.stretches[stretch]
		if !ok && len(s.stretches) == maxStretches {
			delete(s.stretches, slices.Min(slices.Collect(maps.Keys(s.stretches))))
		}
		s.stretches[stretch] = max(held, end)
		return
	}
	if clock != s.markClock || end.DomainIndex() != s.mark.DomainIndex() ||
		end > s.mark {
		s.mark, s.markClock = end, clock
	}
}

// take moves the cursor past ser, whose ingest number is number and whose alignment
// bounds are ab, and raises the mark to its end.
func (s *source) take(number uint64, ser telem.Series, ab telem.AlignmentBounds) {
	s.cursor = number + 1
	s.raise(ser.Clock, ab.Upper)
}

// Reset moves the cursor past every buffered series and the entry stamp to the current
// cycle, so a (re-)activated stage only responds to samples taken and arriving after
// activation.
func (s *source) Reset(ctx node.Context) {
	s.State.Reset(ctx)
	s.entryStamp = ctx.Now
	if key := boundKey(s.State, s.channelIdx, s.key); key != s.currKey {
		s.rebindTo(key)
		return
	}
	s.skipBuffered()
}

// gathered is what a source gives in one cycle.
type gathered struct {
	data, time telem.Series
	// series counts the series that data holds the samples of.
	series int
}

// add appends the samples of data and their time to g.
func (g *gathered) add(data, time telem.Series) {
	switch g.series {
	case 0:
		g.data, g.time = data, time
	case 1:
		// The first series can share its bytes with the read buffer.
		g.data.Data, g.time.Data = slices.Clip(g.data.Data), slices.Clip(g.time.Data)
		fallthrough
	default:
		g.data, g.time = appendSeries(g.data, data), appendSeries(g.time, time)
	}
	g.series++
}

func (s *source) Next(ctx node.Context) {
	if key := boundKey(s.State, s.channelIdx, s.key); key != s.currKey {
		s.rebindTo(key)
		return
	}
	data := s.state.reads[s.currKey]
	if data == nil {
		return
	}
	var (
		first = data.first()
		// from is the index of the first series that can have its times.
		from  int
		given gathered
	)
	if !s.state.brought {
		from = data.waits
	}
	for i := from; i < len(data.Series); i++ {
		ser, number := data.Series[i], first+uint64(i)
		if number < s.cursor {
			continue
		}
		if given.series > 0 && (!s.state.joins || ser.Clock == 0) {
			break
		}
		ab := ser.AlignmentBounds()
		if s.marked(ser) {
			rest := s.afterMark(ser)
			if rest.Len() == 0 {
				s.take(number, ser, ab)
				continue
			}
			ser, ab = rest, rest.AlignmentBounds()
		}
		var (
			out        = ser
			timeSeries telem.Series
			ok         bool
		)
		if ser.Clock == 0 {
			timeSeries = s.state.arrivalStamps(data, i, ctx.ReserveStamps)
		} else if out, timeSeries, ok = s.alignToClock(data, number, ser, ab); !ok {
			continue
		}
		var err error
		if s.times {
			// A source of samples skips such a series, and a function that reads both
			// must get each sample with its own stamp.
			out, err = timeSeries, s.state.conversionError(s.currKey, out)
		} else {
			out, err = telem.Convert(out, s.dataType)
		}
		if err != nil {
			ctx.ReportError(s.state.readError(s.currKey, err))
		} else {
			given.add(out, timeSeries)
		}
		s.take(number, ser, ab)
	}
	if given.series > 0 {
		s.emit(ctx, &given)
	}
}

// emit outputs the samples of g with their time.
func (s *source) emit(ctx node.Context, g *gathered) {
	*s.Output(0) = g.data
	*s.OutputTime(0) = g.time
	s.Emit(ctx, 0)
}

// alignToClock returns ser, a series of data whose ingest number is number and whose
// alignment bounds are ab, and its timestamps, trimmed to the samples at or after the
// entry stamp. It returns false while ser waits for its timestamps, and the next series
// of the channel may fire. It also returns false, and takes ser, when no sample is at
// or after the entry stamp.
func (s *source) alignToClock(
	data *buffer,
	number uint64,
	ser telem.Series,
	ab telem.AlignmentBounds,
) (telem.Series, telem.Series, bool) {
	timeSeries, ok := s.state.timesOf(data, ser, ab)
	if !ok {
		return telem.Series{}, telem.Series{}, false
	}
	first := firstAtOrAfter(timeSeries, s.entryStamp)
	if first == int(ser.Len()) {
		s.take(number, ser, ab)
		return telem.Series{}, telem.Series{}, false
	}
	out := ser
	if first > 0 {
		out = tail(ser, first)
		timeSeries = tail(timeSeries, first)
	}
	return out, timeSeries, true
}

type sink struct {
	*node.State
	state    *ProgramState
	key      uint32
	inputIdx int
	// channelIdx is the channel ref input's index; -1 when not alias-bound.
	channelIdx int
	// element is the data type of the elements when the input carries series, else
	// empty.
	element telem.DataType
	// elements holds the elements of every series of the cycle. It is reused.
	elements []byte
}

// write buffers data for the channel of key. The elements of a series have no time of
// their own, so they get stamps as the writes of a function body do.
func (s *sink) write(key uint32, data, time telem.Series) error {
	if s.element == "" {
		return s.state.writeChannel(key, data, time)
	}
	// One write converts all of the elements or none.
	s.elements = s.elements[:0]
	for sample := range data.Samples() {
		s.elements = append(s.elements, sample...)
	}
	if len(s.elements) == 0 {
		return nil
	}
	s.state.writeValue(key, telem.Series{DataType: s.element, Data: s.elements})
	return s.state.TakeWriteError()
}

func (s *sink) Next(ctx node.Context) {
	if !s.RefreshInputs() {
		return
	}
	data := s.Input(s.inputIdx)
	if data.Len() == 0 {
		return
	}
	key := boundKey(s.State, s.channelIdx, s.key)
	time := s.InputTime(s.inputIdx)
	// A length disagreement is an upstream aligner bug. Refuse the write instead
	// of persisting a corrupt index.
	if time.Len() != data.Len() {
		ctx.ReportError(errors.Newf(
			"write to channel %d: sample count %d does not match timestamp count %d",
			key,
			data.Len(),
			time.Len(),
		))
		return
	}
	if err := s.write(key, data, time); err != nil {
		ctx.ReportError(err)
		return
	}
	lastTS := time.ValueAt[telem.TimeStamp](-1)
	out := s.Output(0)
	*out = out.Resized(1)
	out.SetValueAt[uint8](0, 1)
	out.Alignment = data.Alignment
	out.TimeRange = data.TimeRange
	outTime := s.OutputTime(0)
	*outTime = outTime.Resized(1)
	outTime.SetValueAt(0, lastTS)
	outTime.Alignment = data.Alignment
	outTime.TimeRange = data.TimeRange
	s.Emit(ctx, 0)
}

// ReadError is the error of a read of a channel.
type ReadError struct {
	// Key is the key of the channel.
	Key uint32
	// Name is the name of the channel, or empty when the program does not hold it.
	Name string
	// Err is the cause.
	Err error
}

// Error implements error.
func (e ReadError) Error() string {
	if e.Name != "" {
		return fmt.Sprintf("channel %s (%d): %v", e.Name, e.Key, e.Err)
	}
	return fmt.Sprintf("channel %d: %v", e.Key, e.Err)
}

// Unwrap returns the cause.
func (e ReadError) Unwrap() error { return e.Err }

// conversionError returns the error of the conversion of ser to the data type of the
// channel with key, or nil when it converts.
func (ps *ProgramState) conversionError(key uint32, ser telem.Series) error {
	d, ok := ps.digests[key]
	if !ok {
		return nil
	}
	_, err := telem.Convert(ser, d.DataType)
	return err
}

func (ps *ProgramState) readError(key uint32, err error) ReadError {
	return ReadError{Key: key, Name: ps.digests[key].Name, Err: err}
}

// bindNumber registers the read and the write of a channel of T, which the guest holds
// as a W. A read panics with the conversion error, which the node that called it
// reports, when the last sample has no value of T.
func bindNumber[T telem.NumericSample, W uint32 | uint64 | float32 | float64](
	builder wazero.HostModuleBuilder,
	ps *ProgramState,
	suffix string,
) wazero.HostModuleBuilder {
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, chID uint32) W {
			series, ok := ps.ReadValue(chID)
			if !ok || series.Len() == 0 {
				return 0
			}
			v, err := telem.ValueAs[T](series, -1)
			if err != nil {
				panic(ps.readError(chID, err))
			}
			return W(v)
		}).Export("read_" + suffix)
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, chID uint32, val W) {
			ps.writeFixed(chID, T(val))
		}).Export("write_" + suffix)
	return builder
}

func bindBool(
	builder wazero.HostModuleBuilder,
	ps *ProgramState,
) wazero.HostModuleBuilder {
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, chID uint32) uint32 {
			series, ok := ps.ReadValue(chID)
			if !ok || series.Len() == 0 {
				return 0
			}
			v, err := telem.ValueAsBool(series, -1)
			if err != nil {
				panic(ps.readError(chID, err))
			}
			if v {
				return 1
			}
			return 0
		}).Export("read_bool")
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, chID, val uint32) {
			ps.writeFixed(chID, val != 0)
		}).Export("write_bool")
	return builder
}

func bindStr(
	builder wazero.HostModuleBuilder,
	ps *ProgramState,
	ss *strings.ProgramState,
) wazero.HostModuleBuilder {
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, chID uint32) uint32 {
			series, ok := ps.ReadValue(chID)
			if !ok || series.Len() == 0 {
				return 0
			}
			series, err := telem.Convert(series, telem.StringT)
			if err != nil {
				panic(ps.readError(chID, err))
			}
			unmarshaled := series.Unmarshal[string]()
			if len(unmarshaled) == 0 {
				return 0
			}
			return ss.Create(unmarshaled[len(unmarshaled)-1])
		}).Export("read_str")
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, chID, handle uint32) {
			str, ok := ss.Get(handle)
			if !ok {
				return
			}
			ps.writeValue(chID, telem.NewSeriesV(str))
		}).Export("write_str")
	return builder
}

// seriesTypes maps the suffix of each host function of a chan series T to the data type
// of T.
var seriesTypes = map[string]telem.DataType{
	"u8":   telem.Uint8T,
	"u16":  telem.Uint16T,
	"u32":  telem.Uint32T,
	"u64":  telem.Uint64T,
	"i8":   telem.Int8T,
	"i16":  telem.Int16T,
	"i32":  telem.Int32T,
	"i64":  telem.Int64T,
	"f32":  telem.Float32T,
	"f64":  telem.Float64T,
	"bool": telem.BooleanT,
	"str":  telem.StringT,
}

// bindSeries registers the read and the write of a chan series T, where dt is the data
// type of T. A read panics with the conversion error when a sample has no value of T,
// and with series.ErrLimit when the program made too many series. A write panics with
// series.ErrLimit when the samples would pass the same limit, so that a loop of writes
// cannot use all the memory.
func bindSeries(
	builder wazero.HostModuleBuilder,
	ps *ProgramState,
	ss *series.ProgramState,
	suffix string,
	dt telem.DataType,
) wazero.HostModuleBuilder {
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, chID uint32) uint32 {
			samples, err := ps.readNew(chID, dt)
			if err != nil {
				panic(ps.readError(chID, err))
			}
			return ss.StoreView(samples)
		}).Export("read_series_" + suffix)
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, chID, handle uint32) {
			samples, ok := ss.Get(handle)
			if !ok || samples.Len() == 0 {
				return
			}
			ss.Charge(samples)
			ps.writeValue(chID, samples)
		}).Export("write_series_" + suffix)
}
