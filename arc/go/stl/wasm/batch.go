// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wasm

import (
	"math"

	"github.com/synnaxlabs/arc/compiler"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/telem"
	"github.com/tetratelabs/wazero/api"
)

const pageSize = 65536

// arena carves scratch regions out of guest linear memory by growing it past everything
// the compiler reserved. A region is never returned; a node that outgrows one takes a
// larger one.
type arena struct{ api.Memory }

func (a *arena) alloc(size uint32) (base, capacity uint32, ok bool) {
	pages := (size + pageSize - 1) / pageSize
	prev, ok := a.Grow(pages)
	if !ok {
		return 0, 0, false
	}
	return prev * pageSize, pages * pageSize, true
}

// batchCall drives a node's batch wrapper and owns the scratch region of guest linear
// memory the wrapper reads its inputs from and writes its output to.
type batchCall struct {
	fn    api.Function
	arena *arena
	stack []uint64
	// offsets and samples are recomputed each pass: where in the scratch region each
	// input lands, and how many samples are staged there.
	offsets    []uint32
	samples    []uint32
	densities  []int
	outDensity int
	ptr        uint32
	capacity   uint32
}

// newBatchCall returns nil when the guest exports no wrapper for the node's function,
// or when the node's shape does not match one: a single returned value, fixed-width
// samples throughout, and one host param per guest param.
func (w *Module) newBatchCall(
	cfg node.Config,
	irFn ir.Function,
	outputMemoryBase uint32,
) *batchCall {
	fn := w.Module.ExportedFunction(cfg.Node.Type + compiler.BatchSuffix)
	if fn == nil || outputMemoryBase != 0 {
		return nil
	}
	if len(irFn.Outputs) != 1 || len(cfg.Node.Outputs) != 1 ||
		len(cfg.Node.Inputs) != len(irFn.Inputs) {
		return nil
	}
	if !irFn.Outputs[0].Type.IsFixedWidth() {
		return nil
	}
	outDensity := irFn.Outputs[0].Type.Density()
	densities := make([]int, len(irFn.Inputs))
	for i, inp := range irFn.Inputs {
		if !inp.Type.IsFixedWidth() {
			return nil
		}
		densities[i] = inp.Type.Density()
	}
	if w.arena == nil {
		w.arena = &arena{w.Memory}
	}
	return &batchCall{
		fn:         fn,
		arena:      w.arena,
		stack:      make([]uint64, compiler.BatchInputParam+2*len(irFn.Inputs)),
		offsets:    make([]uint32, len(irFn.Inputs)),
		samples:    make([]uint32, len(irFn.Inputs)),
		densities:  densities,
		outDensity: outDensity,
	}
}

func align8(v uint32) uint32 { return (v + 7) &^ 7 }

func putValue(dst []byte, density int, v uint64) {
	switch density {
	case 1:
		dst[0] = byte(v & math.MaxUint8)
	case 2:
		telem.ByteOrder.PutUint16(dst, uint16(v&math.MaxUint16))
	case 4:
		telem.ByteOrder.PutUint32(dst, uint32(v&math.MaxUint32))
	case 8:
		telem.ByteOrder.PutUint64(dst, v)
	}
}

// runBatch computes the whole output series in one guest call, reporting false when
// the node's series do not fit the wrapper's fixed-width layout.
func (n *nodeImpl) runBatch(ctx node.Context, count int64, stamps sampleStamps) bool {
	b := n.batch
	out := n.Output(0)
	if int(out.DataType.Density()) != b.outDensity {
		return false
	}
	size, ok := n.layoutBatch(count)
	if !ok {
		return false
	}
	if size > b.capacity {
		// Doubling bounds what a node abandons as its series grow: ever-longer batches
		// cost a logarithmic number of grows, not one each.
		base, capacity, ok := b.arena.alloc(max(size, 2*b.capacity))
		if !ok {
			return false
		}
		b.ptr, b.capacity = base, capacity
	}
	buf, ok := n.mem.Read(b.ptr, size)
	if !ok {
		return false
	}
	n.stageBatchInputs(buf, count)
	b.stack[compiler.BatchCountParam] = xmath.MustNarrow[uint64](count)
	b.stack[compiler.BatchOutParam] = uint64(b.ptr)
	if err := b.fn.CallWithStack(ctx.Context, b.stack); err != nil {
		ctx.ReportError(errors.Wrapf(
			trapCause(err),
			"WASM execution failed in node %s over %d samples",
			n.ir.Key,
			count,
		))
		return true
	}
	copy(out.Data, buf[:count*int64(b.outDensity)])
	outTime := n.OutputTime(0)
	if stamps.clock {
		for i := range count {
			setValueAt(*outTime, int(i), stamps.at(i))
		}
	} else {
		copy(outTime.Data, stamps.input.Data)
	}
	n.offsets[0] = int(count)
	ctx.MarkDone()
	return true
}

// layoutBatch places each input in the scratch region and returns the region's size,
// reporting false when a streamed input's density does not match the wrapper's.
func (n *nodeImpl) layoutBatch(count int64) (uint32, bool) {
	b := n.batch
	c, err := xmath.Narrow[uint32](count)
	if err != nil {
		return 0, false
	}
	size := align8(c * xmath.MustNarrow[uint32](b.outDensity))
	for i := range n.ir.Inputs {
		samples := uint32(1)
		if n.streamed(i) {
			in := n.Input(i)
			if int(in.DataType.Density()) != b.densities[i] {
				return 0, false
			}
			if in.Len() != 1 {
				samples = c
			}
		}
		b.offsets[i], b.samples[i] = size, samples
		size += align8(samples * xmath.MustNarrow[uint32](b.densities[i]))
	}
	return size, true
}

// stageBatchInputs copies each input into its place in buf and points the wrapper's
// params at it. A single sample gets a zero stride, so the wrapper reuses it.
func (n *nodeImpl) stageBatchInputs(buf []byte, count int64) {
	b := n.batch
	for i := range n.ir.Inputs {
		var (
			density = b.densities[i]
			off     = b.offsets[i]
			dst     = buf[off : off+b.samples[i]*xmath.MustNarrow[uint32](density)]
			stride  = xmath.MustNarrow[uint64](density)
		)
		switch in := n.Input(i); {
		case b.samples[i] == 1 && n.streamed(i):
			stride = 0
			copy(dst, in.Data)
		case b.samples[i] == 1:
			stride = 0
			putValue(dst, density, n.params[i])
		case in.Len() == count:
			copy(dst, in.Data)
		default:
			for s := range int(count) {
				src := (s % int(in.Len())) * density
				copy(dst[s*density:], in.Data[src:src+density])
			}
		}
		b.stack[compiler.BatchInputParam+2*i] = uint64(b.ptr + off)
		b.stack[compiler.BatchInputParam+2*i+1] = stride
	}
}
