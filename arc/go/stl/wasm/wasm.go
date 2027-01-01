// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package wasm runs compiled Arc functions as runtime nodes. Each node calls a
// WebAssembly function with its inputs and emits the outputs.
package wasm

import (
	"math"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	stlchannels "github.com/synnaxlabs/arc/stl/channels"
	stlseries "github.com/synnaxlabs/arc/stl/series"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"github.com/tetratelabs/wazero/api"
	"go.uber.org/zap"
)

type Module struct {
	Module  api.Module
	Memory  api.Memory
	Strings *stlstrings.ProgramState
	// Series is the series state that the host functions use.
	//
	// [REQUIRED]
	Series *stlseries.ProgramState
	// Channels is the channel state that the host functions write to.
	Channels      *stlchannels.ProgramState
	NodeKeySetter NodeKeySetter
	// BatchCapacity is the guest memory in bytes that one call of a node over a series
	// can take. A longer series runs in slices that fit. The batched nodes of the
	// module share one region that grows to at most this, rounded up to whole pages.
	// Create refuses a node when one sample does not fit.
	//
	// [REQUIRED]
	BatchCapacity uint32
	// InputsJoined marks a module whose nodes take inputs that a join pairs by sample
	// time. A node's outputs then take the alignment and time range of the input that
	// gives their stamps, not the sum of its inputs' alignments.
	//
	// [OPTIONAL] - Defaults to false.
	InputsJoined bool
	// FaultGuard checks each panic that a node recovers, and each error of a guest call
	// that wraps a panic that wazero recovered from a host function.
	//
	// [OPTIONAL]
	FaultGuard fault.Guard
	arena      *arena
}

// Create returns a node that calls the function cfg names. It returns a validation
// error when Strings, Series, or Channels is nil or one sample of the node does not fit
// BatchCapacity, and query.ErrNotFound when the module does not export the function.
func (w *Module) Create(cfg node.Config) (node.Node, error) {
	if err := w.validate(); err != nil {
		return nil, err
	}
	irFn, fn, err := w.function(cfg)
	if err != nil {
		return nil, err
	}
	def := fn.Definition()
	params, varInputs, err := w.literalParams(cfg.Node.Inputs, len(irFn.Inputs))
	if err != nil {
		return nil, err
	}
	base := cfg.Program.OutputMemoryBases[cfg.Node.Type]
	memOffsets, err := outputMemOffsets(cfg.Node.Key, irFn.Outputs, base)
	if err != nil {
		return nil, err
	}

	// The reused call stack is separate from params because CallWithStack overwrites it
	// with the results, and params holds literal values that persist across calls.
	stack := make([]uint64, max(len(def.ParamTypes()), len(def.ResultTypes())))

	selIdx := -1
	if idx, err := cfg.State.ResolveInput("$sel"); err == nil {
		selIdx = idx
	}

	n := &nodeImpl{
		State:         cfg.State,
		ir:            cfg.Node,
		fn:            fn,
		mem:           w.Memory,
		fnOutputs:     irFn.Outputs,
		memOffsets:    memOffsets,
		outputValues:  make([]result, len(irFn.Outputs)),
		memBase:       base,
		params:        params,
		stack:         stack,
		offsets:       make([]int, len(irFn.Outputs)),
		selIdx:        selIdx,
		nodeKeySetter: w.NodeKeySetter,
		handleInputs:  handleFlags(irFn.Inputs),
		elements:      elementTypes(irFn.Inputs),
		samples:       make([][][]byte, len(irFn.Inputs)),
		chanInputs:    kindFlags(irFn.Inputs, types.KindChan),
		varInputs:     varInputs,
		handleOutputs: handleFlags(irFn.Outputs),
		seriesOutputs: kindFlags(irFn.Outputs, types.KindSeries),
		scratch:       make([]telem.Series, len(irFn.Outputs)),
		scratchTime:   make([]telem.Series, len(irFn.Outputs)),
		strings:       w.Strings,
		series:        w.Series,
		channels:      w.Channels,
		inputsJoined:  w.InputsJoined,
		faultGuard:    w.FaultGuard,
	}
	for i := range n.scratchTime {
		n.scratchTime[i].DataType = telem.TimestampT
	}
	if n.batch, err = w.newBatchCall(cfg, irFn, base); err != nil {
		return nil, err
	}
	return n, nil
}

// validate returns a validation error when w lacks a value that each node needs.
func (w *Module) validate() error {
	v := validate.New()
	v.NotNil("strings", w.Strings)
	v.NotNil("series", w.Series)
	v.NotNil("channels", w.Channels)
	v.Positive("batch_capacity", w.BatchCapacity)
	return v.Error()
}

// function returns the function that cfg names, in the program and in the module. It
// returns query.ErrNotFound when one of them does not have it, and an error when their
// inputs differ.
func (w *Module) function(cfg node.Config) (ir.Function, api.Function, error) {
	irFn, ok := cfg.Program.Functions.Find(cfg.Node.Type)
	if !ok {
		return ir.Function{}, nil, query.ErrNotFound
	}
	fn := w.Module.ExportedFunction(cfg.Node.Type)
	if fn == nil {
		return ir.Function{}, nil, query.ErrNotFound
	}
	if params := fn.Definition().ParamTypes(); len(irFn.Inputs) != len(params) {
		return ir.Function{}, nil, errors.Newf(
			"node %s declares %d inputs, but %q takes %d params",
			cfg.Node.Key, len(irFn.Inputs), cfg.Node.Type, len(params),
		)
	}
	return irFn, fn, nil
}

// literalParams fills the WASM param slot of each literal input with its constant
// value. Edge-fed inputs (nil Value) are streamed per sample in Next, and variable
// reference inputs are flagged in the returned varInputs.
func (w *Module) literalParams(
	inputs types.Params,
	count int,
) (params []uint64, varInputs []bool, err error) {
	params = make([]uint64, count)
	varInputs = make([]bool, len(inputs))
	for i, param := range inputs {
		if param.Type.Kind == types.KindVarRef {
			varInputs[i] = true
			continue
		}
		if param.Value == nil {
			continue
		}
		value := types.DecodeValue(param.Value, param.Type)
		if s, ok := value.(string); ok {
			// A literal string gets a stable handle that persists across Flush calls.
			params[i] = uint64(w.Strings.CreateLiteral(s))
			continue
		}
		if params[i], err = ConvertLiteralValue(value); err != nil {
			return nil, nil, err
		}
	}
	return params, varInputs, nil
}

// outputMemOffsets returns where in guest memory each output's value lands, after the
// 8-byte dirty flags at base.
func outputMemOffsets(
	nodeKey string,
	outputs types.Params,
	base uint32,
) ([]uint32, error) {
	memOffsets := make([]uint32, len(outputs))
	offset := base + 8
	for i, t := range outputs {
		if !t.Type.IsValid() {
			return nil, errors.Newf(
				"node %s has output %q with unresolved type",
				nodeKey, t.Name,
			)
		}
		memOffsets[i] = offset
		if t.Type.IsHandle() {
			offset += 4
		} else {
			offset += uint32(t.Type.Density())
		}
	}
	return memOffsets, nil
}

func kindFlags(params types.Params, kind types.Kind) []bool {
	flags := make([]bool, len(params))
	for i, p := range params {
		flags[i] = p.Type.Kind == kind
	}
	return flags
}

func handleFlags(params types.Params) []bool {
	flags := make([]bool, len(params))
	for i, p := range params {
		flags[i] = p.Type.IsHandle()
	}
	return flags
}

// elementTypes returns the data type of the elements of each param that is a series,
// and an empty data type for each other param.
func elementTypes(params types.Params) []telem.DataType {
	elements := make([]telem.DataType, len(params))
	for i, p := range params {
		if p.Type.Kind == types.KindSeries && p.Type.Elem != nil {
			elements[i], _ = p.Type.Elem.ToTelem()
		}
	}
	return elements
}

// ConvertLiteralValue converts a literal value to uint64 for WASM function calls.
func ConvertLiteralValue(v any) (uint64, error) {
	switch val := v.(type) {
	case bool:
		if val {
			return 1, nil
		}
		return 0, nil
	case int8:
		return uint64(val), nil
	case int16:
		return uint64(val), nil
	case int32:
		return uint64(val), nil
	case int64:
		return uint64(val), nil
	case uint8:
		return uint64(val), nil
	case uint16:
		return uint64(val), nil
	case uint32:
		return uint64(val), nil
	case uint64:
		return val, nil
	case float32:
		return uint64(math.Float32bits(val)), nil
	case float64:
		return math.Float64bits(val), nil
	case telem.TimeStamp:
		return uint64(val), nil
	case telem.TimeSpan:
		return uint64(val), nil
	default:
		err := errors.Newf("unsupported literal value type: %T", v)
		zap.S().DPanic(err.Error())
		return 0, err
	}
}
