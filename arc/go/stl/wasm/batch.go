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
	"github.com/synnaxlabs/arc/compiler"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"github.com/tetratelabs/wazero/api"
)

// DefaultBatchCapacity is the guest memory in bytes that the batch calls of a module
// share by default.
const DefaultBatchCapacity uint32 = 1 << 20

const pageSize = 65536

// arena is the one scratch region of guest linear memory that the batched nodes of a
// module share. Nodes run one at a time and no host function runs another node, so at
// most one batch call holds the region.
type arena struct {
	mem      api.Memory
	limit    uint64
	base     uint32
	capacity uint64
}

// reserve grows the region to hold at least size bytes, reporting false when guest
// memory cannot grow. The region doubles up to the limit. It extends in place while it
// ends guest memory; otherwise it moves past the end.
func (a *arena) reserve(size uint64) bool {
	if size <= a.capacity {
		return true
	}
	pages := (min(max(size, 2*a.capacity), a.limit) + pageSize - 1) / pageSize
	if a.capacity > 0 && uint64(a.base)+a.capacity == uint64(a.mem.Size()) {
		if _, ok := a.mem.Grow(uint32(pages - a.capacity/pageSize)); !ok {
			return false
		}
		a.capacity = pages * pageSize
		return true
	}
	prev, ok := a.mem.Grow(uint32(pages))
	if !ok {
		return false
	}
	// A 32-bit guest memory holds at most 65536 pages, so the base fits 32 bits.
	a.base, a.capacity = uint32(uint64(prev)*pageSize), pages*pageSize
	return true
}

// batchCall drives a node's batch wrapper, which reads its inputs from the module's
// arena and writes its output there.
type batchCall struct {
	fn         api.Function
	arena      *arena
	stack      []uint64
	densities  []int
	outDensity int
	// varies marks the inputs that hold a sample per output sample in this pass.
	varies []bool
}

// newBatchCall returns nil when the guest exports no wrapper for the node's function,
// or when the node's shape does not match one: a single returned value, fixed-width
// samples throughout, and one host param per guest param. It returns an error when one
// sample of the node does not fit the module's batch capacity.
func (w *Module) newBatchCall(
	cfg node.Config,
	irFn ir.Function,
	outputMemoryBase uint32,
) (*batchCall, error) {
	fn := w.Module.ExportedFunction(cfg.Node.Type + compiler.BatchSuffix)
	if fn == nil || outputMemoryBase != 0 {
		return nil, nil
	}
	if len(irFn.Outputs) != 1 || len(cfg.Node.Outputs) != 1 ||
		len(cfg.Node.Inputs) != len(irFn.Inputs) {
		return nil, nil
	}
	if !irFn.Outputs[0].Type.IsFixedWidth() {
		return nil, nil
	}
	densities := make([]int, len(irFn.Inputs))
	for i, inp := range irFn.Inputs {
		if !inp.Type.IsFixedWidth() {
			return nil, nil
		}
		densities[i] = inp.Type.Density()
	}
	if w.arena == nil {
		w.arena = &arena{mem: w.Memory, limit: uint64(w.BatchCapacity)}
	}
	b := &batchCall{
		fn:         fn,
		arena:      w.arena,
		stack:      make([]uint64, compiler.BatchInputParam+2*len(irFn.Inputs)),
		densities:  densities,
		outDensity: irFn.Outputs[0].Type.Density(),
		varies:     make([]bool, len(irFn.Inputs)),
	}
	if minimum := b.regionSize(1); minimum > b.arena.limit {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"node %s needs a batch capacity of at least %d bytes, but it is %d",
			cfg.Node.Key, minimum, b.arena.limit,
		)
	}
	return b, nil
}

func align8(v uint64) uint64 { return (v + 7) &^ 7 }

// regionSize returns the bytes of a scratch region that holds count samples. One sample
// takes the same size whatever varies holds.
func (b *batchCall) regionSize(count uint64) uint64 {
	size := align8(count * uint64(b.outDensity))
	for i, density := range b.densities {
		samples := uint64(1)
		if b.varies[i] {
			samples = count
		}
		size += align8(samples * uint64(density))
	}
	return size
}

// sliceLen returns the most samples whose region fits the batch capacity. newBatchCall
// checked that one sample fits, so the result is at least one.
func (b *batchCall) sliceLen() uint64 {
	fixed := b.regionSize(0)
	// Each varying block of n samples is at most n aligned samples, so a slice of this
	// length fits.
	return (b.arena.limit - fixed) / (b.regionSize(1) - fixed)
}

func putValue(dst []byte, density int, v uint64) {
	switch density {
	case 1:
		dst[0] = byte(v)
	case 2:
		telem.ByteOrder.PutUint16(dst, uint16(v))
	case 4:
		telem.ByteOrder.PutUint32(dst, uint32(v))
	case 8:
		telem.ByteOrder.PutUint64(dst, v)
	}
}

// runBatch computes the output series in as few guest calls as the batch capacity
// allows, reporting false when the node's series do not fit the wrapper's fixed-width
// layout.
func (n *nodeImpl) runBatch(ctx node.Context, count int64, stamps sampleStamps) bool {
	b := n.batch
	if int(n.scratch[0].DataType.Density()) != b.outDensity || !n.markVarying() {
		return false
	}
	total := uint64(count)
	slice := min(total, b.sliceLen())
	if !b.arena.reserve(b.regionSize(slice)) {
		return false
	}
	for start := uint64(0); start < total; start += slice {
		if err := n.callSlice(ctx, start, min(slice, total-start)); err != nil {
			ctx.ReportError(errors.Wrapf(
				err,
				"WASM execution failed in node %s over %d samples",
				n.ir.Key,
				count,
			))
			n.clearOutputs()
			return true
		}
	}
	outTime := n.scratchTime[0]
	if stamps.clock {
		for i := range count {
			setValueAt(outTime, int(i), stamps.at(i))
		}
	} else {
		copy(outTime.Data, stamps.input.Data)
	}
	n.offsets[0] = int(count)
	ctx.MarkDone()
	return true
}

// markVarying records which inputs hold a sample per output sample, reporting false
// when a streamed input's density does not match the wrapper's.
func (n *nodeImpl) markVarying() bool {
	b := n.batch
	for i := range n.ir.Inputs {
		b.varies[i] = false
		if !n.streamed(i) {
			continue
		}
		in := n.Input(i)
		if int(in.DataType.Density()) != b.densities[i] {
			return false
		}
		b.varies[i] = in.Len() != 1
	}
	return true
}

// region returns the arena's scratch region sized for count samples. The guest can grow
// its memory, which can move it, so callers must not keep the slice across a guest
// call.
func (n *nodeImpl) region(count uint64) []byte {
	buf, ok := n.mem.Read(n.batch.arena.base, uint32(n.batch.regionSize(count)))
	if !ok {
		panic("batch region lies outside guest memory")
	}
	return buf
}

// callSlice computes output samples [start, start+count) with one guest call. An input
// shorter than the output repeats from its start.
func (n *nodeImpl) callSlice(ctx node.Context, start, count uint64) error {
	b := n.batch
	buf := n.region(count)
	off := align8(count * uint64(b.outDensity))
	for i := range n.ir.Inputs {
		density := uint64(b.densities[i])
		samples, stride := count, density
		if !b.varies[i] {
			samples, stride = 1, 0
		}
		dst := buf[off : off+samples*density]
		switch in := n.Input(i); {
		case !b.varies[i] && n.streamed(i):
			copy(dst, in.Data)
		case !b.varies[i]:
			putValue(dst, int(density), n.params[i])
		case uint64(in.Len()) >= start+count:
			copy(dst, in.Data[start*density:])
		default:
			inLen := uint64(in.Len())
			for s := range count {
				src := ((start + s) % inLen) * density
				copy(dst[s*density:], in.Data[src:src+density])
			}
		}
		b.stack[compiler.BatchInputParam+2*i] = uint64(b.arena.base) + off
		b.stack[compiler.BatchInputParam+2*i+1] = stride
		off += align8(samples * density)
	}
	b.stack[compiler.BatchCountParam] = count
	b.stack[compiler.BatchOutParam] = uint64(b.arena.base)
	if err := b.fn.CallWithStack(ctx.Context, b.stack); err != nil {
		n.faultGuard.Check(err)
		return trapCause(err)
	}
	outBytes := count * uint64(b.outDensity)
	copy(n.scratch[0].Data[start*uint64(b.outDensity):], n.region(count)[:outBytes])
	return nil
}
