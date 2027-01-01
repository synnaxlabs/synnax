// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package stateful defines the host functions that load and store stateful variables.
// They keep the value of a variable across executions of a node.
package stateful

import (
	"context"

	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/tetratelabs/wazero"
)

// Host is the runtime host-side support for the state module: it registers the WASM
// host bindings (load_*, store_*, load_series_*, store_series_*, set_series_element_*)
// and holds the per-program state maps. Stateful depends on the series and strings
// ProgramStates because some state operations allocate values through them (e.g.
// store_str stores a string handle from the strings ProgramState).
type Host struct {
	series  *series.ProgramState
	strings *strings.ProgramState

	currentNodeKey string

	stateU8     map[string]map[uint32]uint8
	stateU16    map[string]map[uint32]uint16
	stateU32    map[string]map[uint32]uint32
	stateU64    map[string]map[uint32]uint64
	stateI8     map[string]map[uint32]int8
	stateI16    map[string]map[uint32]int16
	stateI32    map[string]map[uint32]int32
	stateI64    map[string]map[uint32]int64
	stateF32    map[string]map[uint32]float32
	stateF64    map[string]map[uint32]float64
	stateBool   map[string]map[uint32]uint8
	stateString map[string]map[uint32]string
	stateSeries map[string]map[uint32]telem.Series
}

// SetNodeKey sets the active node key so subsequent state.load / state.store
// operations scope to the right node's slots. Called by the scheduler when
// entering a node.
func (h *Host) SetNodeKey(key string) { h.currentNodeKey = key }

// ClearNode discards all stateful variable slots held for the node with the
// given key, so its variables re-initialize on the next load. Called by the
// runtime when the stage containing the node is activated.
func (h *Host) ClearNode(key string) {
	delete(h.stateU8, key)
	delete(h.stateU16, key)
	delete(h.stateU32, key)
	delete(h.stateU64, key)
	delete(h.stateI8, key)
	delete(h.stateI16, key)
	delete(h.stateI32, key)
	delete(h.stateI64, key)
	delete(h.stateF32, key)
	delete(h.stateF64, key)
	delete(h.stateBool, key)
	delete(h.stateString, key)
	delete(h.stateSeries, key)
}

// NewHost registers the state module's WASM host bindings with rt. The
// stateful module's host functions allocate values through the series and
// strings ProgramStates, so both must be supplied.
func NewHost(
	ctx context.Context,
	rt wazero.Runtime,
	seriesState *series.ProgramState,
	stringsState *strings.ProgramState,
) (*Host, error) {
	h := &Host{
		series:      seriesState,
		strings:     stringsState,
		stateU8:     make(map[string]map[uint32]uint8),
		stateU16:    make(map[string]map[uint32]uint16),
		stateU32:    make(map[string]map[uint32]uint32),
		stateU64:    make(map[string]map[uint32]uint64),
		stateI8:     make(map[string]map[uint32]int8),
		stateI16:    make(map[string]map[uint32]int16),
		stateI32:    make(map[string]map[uint32]int32),
		stateI64:    make(map[string]map[uint32]int64),
		stateF32:    make(map[string]map[uint32]float32),
		stateF64:    make(map[string]map[uint32]float64),
		stateBool:   make(map[string]map[uint32]uint8),
		stateString: make(map[string]map[uint32]string),
		stateSeries: make(map[string]map[uint32]telem.Series),
	}
	if rt == nil {
		return h, nil
	}
	builder := rt.NewHostModuleBuilder(Name)
	bindScalar[uint8, uint32](builder, h, h.stateU8, "u8")
	bindScalar[uint16, uint32](builder, h, h.stateU16, "u16")
	bindScalar[uint32, uint32](builder, h, h.stateU32, "u32")
	bindScalar[int8, uint32](builder, h, h.stateI8, "i8")
	bindScalar[int16, uint32](builder, h, h.stateI16, "i16")
	bindScalar[int32, uint32](builder, h, h.stateI32, "i32")
	bindScalar[uint64, uint64](builder, h, h.stateU64, "u64")
	bindScalar[int64, uint64](builder, h, h.stateI64, "i64")
	bindScalar[float32, float32](builder, h, h.stateF32, "f32")
	bindScalar[float64, float64](builder, h, h.stateF64, "f64")
	bindScalarBool(builder, h)
	bindStr(builder, h)
	bindSeries(builder, h, "u8", setSample[uint8, uint32])
	bindSeries(builder, h, "u16", setSample[uint16, uint32])
	bindSeries(builder, h, "u32", setSample[uint32, uint32])
	bindSeries(builder, h, "u64", setSample[uint64, uint64])
	bindSeries(builder, h, "i8", setSample[int8, uint32])
	bindSeries(builder, h, "i16", setSample[int16, uint32])
	bindSeries(builder, h, "i32", setSample[int32, uint32])
	bindSeries(builder, h, "i64", setSample[int64, uint64])
	bindSeries(builder, h, "f32", setSample[float32, float32])
	bindSeries(builder, h, "f64", setSample[float64, float64])
	bindSeries(builder, h, "bool", setBool)
	bindStrSeries(builder, h)
	if _, err := builder.Instantiate(ctx); err != nil {
		return nil, err
	}
	return h, nil
}

var numConstraint = types.NumericConstraint()

// Name is the module name.
const Name = "stateful"

// NewSymbols returns a fresh slice of ambient prelude symbols this package
// contributes: the stateful module only (no bare globals).
func NewSymbols() []*symbol.Symbol {
	mod := &symbol.Symbol{Name: Name, Kind: symbol.KindModule, Internal: true}
	mod.AddChild(
		symbol.InternalHostFunc(
			"load",
			types.Params{
				{Name: "id", Type: types.I32()},
				{Name: "init", Type: types.Variable("T", &numConstraint)},
			},
			types.Params{{Name: "value", Type: types.Variable("T", &numConstraint)}},
		),
		symbol.InternalHostFunc(
			"store",
			types.Params{
				{Name: "id", Type: types.I32()},
				{Name: "value", Type: types.Variable("T", &numConstraint)},
			},
			nil,
		),
		symbol.InternalHostFunc(
			"load_series",
			types.Params{
				{Name: "id", Type: types.I32()},
				{Name: "init", Type: types.I32()},
			},
			types.Params{{Name: "handle", Type: types.I32()}},
		),
		symbol.InternalHostFunc(
			"store_series",
			types.Params{
				{Name: "id", Type: types.I32()},
				{Name: "handle", Type: types.I32()},
			},
			nil,
		),
		symbol.InternalHostFunc(
			"set_series_element",
			types.Params{
				{Name: "id", Type: types.I32()},
				{Name: "handle", Type: types.I32()},
				{Name: "idx", Type: types.I32()},
				{Name: "value", Type: types.Variable("T", &numConstraint)},
			},
			types.Params{{Name: "handle", Type: types.I32()}},
		),
	)
	return []*symbol.Symbol{mod}
}

func (*Host) Create(node.Config) (node.Node, error) { return nil, query.ErrNotFound }

// nodeState returns the state in store of the node that runs now, and makes it when the
// node has none.
func nodeState[T any](h *Host, store map[string]map[uint32]T) map[uint32]T {
	inner, ok := store[h.currentNodeKey]
	if !ok {
		inner = make(map[uint32]T)
		store[h.currentNodeKey] = inner
	}
	return inner
}

func bindScalar[T sample, W wasmValue](
	builder wazero.HostModuleBuilder,
	h *Host,
	store map[string]map[uint32]T,
	suffix string,
) {
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID uint32, initValue W) W {
			inner := nodeState(h, store)
			if value, ok := inner[varID]; ok {
				return W(value)
			}
			inner[varID] = T(initValue)
			return initValue
		}).Export("load_" + suffix)
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID uint32, value W) {
			nodeState(h, store)[varID] = T(value)
		}).Export("store_" + suffix)
}

func bindScalarBool(builder wazero.HostModuleBuilder, h *Host) {
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID, initValue uint32) uint32 {
			inner := nodeState(h, h.stateBool)
			if value, ok := inner[varID]; ok {
				return uint32(value)
			}
			inner[varID] = toBool(initValue)
			return initValue
		}).Export("load_bool")
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID, value uint32) {
			nodeState(h, h.stateBool)[varID] = toBool(value)
		}).Export("store_bool")
}

func toBool(v uint32) uint8 {
	if v != 0 {
		return 1
	}
	return 0
}

func bindStr(builder wazero.HostModuleBuilder, h *Host) {
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID, initHandle uint32) uint32 {
			inner := nodeState(h, h.stateString)
			if str, ok := inner[varID]; ok {
				return h.strings.CreateView(str)
			}
			if initStr, ok := h.strings.Get(initHandle); ok {
				inner[varID] = initStr
			}
			return initHandle
		}).Export("load_str")
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID, handle uint32) {
			str, ok := h.strings.Get(handle)
			if !ok {
				return
			}
			nodeState(h, h.stateString)[varID] = str
		}).Export("store_str")
}

type sample interface {
	uint8 | uint16 | uint32 | uint64 | int8 | int16 | int32 | int64 | float32 | float64
}

type wasmValue interface {
	uint32 | uint64 | float32 | float64
}

// setSample writes v to sample i of s as a T.
func setSample[T sample, W wasmValue](s telem.Series, i int, v W) {
	s.SetValueAt(i, T(v))
}

// setBool writes v to sample i of the bool series s.
func setBool(s telem.Series, i int, v uint32) { s.SetValueAt(i, v != 0) }

// sharesData returns true when a and b start at the same sample in memory, as a view of
// a stateful series does.
func sharesData(a, b telem.Series) bool {
	return len(a.Data) > 0 && len(b.Data) > 0 && &a.Data[0] == &b.Data[0]
}

// bindSeriesStorage registers the load and the store of a series variable whose element
// type has suffix.
func bindSeriesStorage(builder wazero.HostModuleBuilder, h *Host, suffix string) {
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID, initHandle uint32) uint32 {
			inner := nodeState(h, h.stateSeries)
			if s, ok := inner[varID]; ok {
				return h.series.StoreView(s)
			}
			if initS, ok := h.series.Get(initHandle); ok {
				inner[varID] = initS.DeepCopy()
			}
			return initHandle
		}).Export("load_series_" + suffix)
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID, handle uint32) {
			inner := nodeState(h, h.stateSeries)
			if s, ok := h.series.Get(handle); ok {
				inner[varID] = s.DeepCopy()
			}
		}).Export("store_series_" + suffix)
}

// bindStrSeries registers the host functions of a str series variable. A str sample can
// change its length, so a write replaces the series of the state.
func bindStrSeries(builder wazero.HostModuleBuilder, h *Host) {
	bindSeriesStorage(builder, h, "str")
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID, handle, index, value uint32) uint32 {
			str, ok := h.strings.Get(value)
			if !ok {
				return handle
			}
			h.series.SetString(handle, index, str)
			inner := h.stateSeries[h.currentNodeKey]
			if state, ok := inner[varID]; ok {
				inner[varID] = series.ReplaceString(
					state, series.MustIndex(state, index), str,
				)
			}
			return handle
		}).Export("set_series_element_str")
}

func bindSeries[W wasmValue](
	builder wazero.HostModuleBuilder,
	h *Host,
	suffix string,
	set func(telem.Series, int, W),
) {
	bindSeriesStorage(builder, h, suffix)
	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, varID, handle, index uint32, value W) uint32 {
			state, hasState := h.stateSeries[h.currentNodeKey][varID]
			s, ok := h.series.Get(handle)
			if ok && (!hasState || !sharesData(s, state)) {
				s, _ = h.series.Mutable(handle)
				set(s, series.MustIndex(s, index), value)
			}
			if hasState {
				set(state, series.MustIndex(state, index), value)
			}
			return handle
		}).Export("set_series_element_" + suffix)
}
