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
	"bytes"
	"encoding/binary"
	"math"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/types"
	xmath "github.com/synnaxlabs/x/math"
)

// Writer handles low-level WASM instruction encoding.
type Writer struct {
	buf bytes.Buffer
	// constant is the value of the last integer constant, which ends at constantEnd.
	constant    int64
	constantEnd int
}

// NewWriter creates a new WASM encoder.
func NewWriter() *Writer {
	return &Writer{}
}

// WriteOpcode writes a single WASM opcode.
func (e *Writer) WriteOpcode(op Opcode) { e.buf.WriteByte(byte(op)) }

// WriteI32Const writes an i32.const instruction.
func (e *Writer) WriteI32Const(val int32) {
	e.WriteOpcode(OpI32Const)
	e.writeConstant(int64(val))
}

// WriteI64Const writes an i64.const instruction.
func (e *Writer) WriteI64Const(val int64) {
	e.WriteOpcode(OpI64Const)
	e.writeConstant(val)
}

func (e *Writer) writeConstant(val int64) {
	e.WriteLEB128Signed(val)
	e.constant, e.constantEnd = val, e.buf.Len()
}

// TopConstant returns the integer constant on top of the stack. ok is false when the
// last instruction is not an i32.const or an i64.const.
func (e *Writer) TopConstant() (val int64, ok bool) {
	return e.constant, e.constantEnd > 0 && e.constantEnd == e.buf.Len()
}

// WriteF32Const writes a f32.const instruction.
func (e *Writer) WriteF32Const(val float32) {
	e.WriteOpcode(OpF32Const)
	lo.Must0(binary.Write(&e.buf, binary.LittleEndian, math.Float32bits(val)))
}

// WriteF64Const writes an f64.const instruction.
func (e *Writer) WriteF64Const(val float64) {
	e.WriteOpcode(OpF64Const)
	lo.Must0(binary.Write(&e.buf, binary.LittleEndian, math.Float64bits(val)))
}

// WriteLocalGet writes a local.get instruction.
func (e *Writer) WriteLocalGet(idx int) {
	e.WriteOpcode(OpLocalGet)
	e.WriteLEB128Unsigned(xmath.MustNarrow[uint64](idx))
}

// WriteLocalSet writes a local.set instruction.
func (e *Writer) WriteLocalSet(idx int) {
	e.WriteOpcode(OpLocalSet)
	e.WriteLEB128Unsigned(xmath.MustNarrow[uint64](idx))
}

// WriteLocalTee writes a local.tee instruction (set but keep on stack).
func (e *Writer) WriteLocalTee(idx int) {
	e.WriteOpcode(OpLocalTee)
	e.WriteLEB128Unsigned(xmath.MustNarrow[uint64](idx))
}

// WriteReturn writes a return instruction.
func (e *Writer) WriteReturn() {
	e.WriteOpcode(OpReturn)
}

// WriteUnreachable writes an unreachable instruction.
func (e *Writer) WriteUnreachable() {
	e.WriteOpcode(OpUnreachable)
}

// WriteEnd writes an end instruction.
func (e *Writer) WriteEnd() {
	e.WriteOpcode(OpEnd)
}

// WriteIf writes an if instruction with optional result type.
func (e *Writer) WriteIf(resultType BlockType) {
	e.WriteOpcode(OpIf)
	e.writeBlockType(resultType)
}

// WriteElse writes an else instruction.
func (e *Writer) WriteElse() {
	e.WriteOpcode(OpElse)
}

// WriteBlock writes a block instruction.
func (e *Writer) WriteBlock(resultType BlockType) {
	e.WriteOpcode(OpBlock)
	e.writeBlockType(resultType)
}

// WriteLoop writes a loop instruction.
func (e *Writer) WriteLoop(resultType BlockType) {
	e.WriteOpcode(OpLoop)
	e.writeBlockType(resultType)
}

// WriteBr writes a br (branch) instruction.
func (e *Writer) WriteBr(labelIdx uint32) {
	e.WriteOpcode(OpBr)
	e.WriteLEB128Unsigned(uint64(labelIdx))
}

// WriteBrIf writes a br_if (conditional branch) instruction.
func (e *Writer) WriteBrIf(labelIdx uint32) {
	e.WriteOpcode(OpBrIf)
	e.WriteLEB128Unsigned(uint64(labelIdx))
}

func (e *Writer) WriteBinaryOpInferred(op string, resultType types.Type) error {
	opcode, err := binaryOpcode(op, resultType)
	if err != nil {
		return err
	}
	e.WriteBinaryOp(opcode)
	return nil
}

// WriteArithmetic writes the arithmetic operation op for operands of type t and wraps
// the result to the width of t.
func (e *Writer) WriteArithmetic(op string, t types.Type) error {
	if err := e.WriteBinaryOpInferred(op, t); err != nil {
		return err
	}
	e.WriteNarrow(t)
	return nil
}

// WriteNarrow wraps the i32 on the stack to the width of t. It writes nothing unless t
// is an 8-bit or 16-bit integer.
func (e *Writer) WriteNarrow(t types.Type) {
	switch t.Kind {
	case types.KindU8:
		e.WriteI32Const(math.MaxUint8)
		e.WriteOpcode(OpI32And)
	case types.KindU16:
		e.WriteI32Const(math.MaxUint16)
		e.WriteOpcode(OpI32And)
	case types.KindI8:
		e.writeSignExtend(24)
	case types.KindI16:
		e.writeSignExtend(16)
	case types.KindInvalid, types.KindU32, types.KindU64, types.KindI32, types.KindI64,
		types.KindF32, types.KindF64, types.KindString, types.KindChan,
		types.KindSeries, types.KindVariable, types.KindNumericConstant,
		types.KindIntegerConstant, types.KindFloatConstant,
		types.KindExactIntegerFloatConstant, types.KindFunction, types.KindSequence,
		types.KindStage, types.KindVarRef, types.KindBool, types.KindStruct:
	default:
		panic("unknown type kind " + t.Kind.String())
	}
}

func (e *Writer) writeSignExtend(shift int32) {
	e.WriteI32Const(shift)
	e.WriteOpcode(OpI32Shl)
	e.WriteI32Const(shift)
	e.WriteOpcode(OpI32ShrS)
}

// WriteBinaryOp writes a simple binary operation (no immediates).
func (e *Writer) WriteBinaryOp(op Opcode) {
	e.WriteOpcode(op)
}

// WriteTruncSat writes a saturating float-to-integer conversion.
func (e *Writer) WriteTruncSat(op TruncSatOpcode) {
	e.buf.WriteByte(0xfc)
	e.WriteLEB128Unsigned(uint64(op))
}

// WriteI32Eqz writes an i32.eqz instruction (returns 1 if value is 0, else 0).
func (e *Writer) WriteI32Eqz() {
	e.WriteOpcode(OpI32Eqz)
}

// WriteMemoryOp writes a memory operation with alignment and offset.
func (e *Writer) WriteMemoryOp(op Opcode, align, offset uint32) {
	e.WriteOpcode(op)
	e.WriteLEB128Unsigned(uint64(align))
	e.WriteLEB128Unsigned(uint64(offset))
}

// writeBlockType writes a block type (for if/block/loop).
func (e *Writer) writeBlockType(bt BlockType) {
	if bt.empty {
		e.buf.WriteByte(0x40)
		return
	}
	e.buf.WriteByte(byte(bt.valueType))
}

// WriteLEB128Unsigned writes an unsigned LEB128 encoded integer.
func (e *Writer) WriteLEB128Unsigned(val uint64) {
	writeUnsignedLEB128(&e.buf, val)
}

// WriteLEB128Signed writes a signed LEB128 encoded integer.
func (e *Writer) WriteLEB128Signed(val int64) {
	writeSignedLEB128(&e.buf, val)
}

// WriteCallPlaceholder writes a call instruction with a fixed-width 5-byte
// LEB128 operand that can be patched later. Returns the byte offset of the
// operand within the bytecode buffer.
func (e *Writer) WriteCallPlaceholder(handle uint32) int {
	e.WriteOpcode(OpCall)
	offset := e.buf.Len()
	e.WriteLEB128Fixed5(uint64(handle))
	return offset
}

// PatchCall overwrites a 5-byte LEB128 operand at the given offset with
// the real function index.
func (e *Writer) PatchCall(offset int, realIndex uint32) {
	data := e.buf.Bytes()
	writeLEB128Fixed5Into(data[offset:offset+5], uint64(realIndex))
}

// WriteLEB128Fixed5 writes a uint64 as exactly 5 bytes of unsigned LEB128.
func (e *Writer) WriteLEB128Fixed5(val uint64) {
	var buf [5]byte
	writeLEB128Fixed5Into(buf[:], val)
	e.buf.Write(buf[:])
}

func writeLEB128Fixed5Into(dst []byte, val uint64) {
	for i := range 4 {
		dst[i] = byte(val&0x7f) | 0x80
		val >>= 7
	}
	dst[4] = byte(val & 0x7f)
}

// Bytes returns the accumulated bytecode.
func (e *Writer) Bytes() []byte {
	return e.buf.Bytes()
}

// Len returns the current bytecode length.
func (e *Writer) Len() int {
	return e.buf.Len()
}

// BlockType represents the type signature of a block.
type BlockType struct {
	empty     bool
	valueType ValueType
}

var (
	BlockTypeEmpty = BlockType{empty: true}
	BlockTypeI32   = BlockType{valueType: I32}
	BlockTypeI64   = BlockType{valueType: I64}
	BlockTypeF32   = BlockType{valueType: F32}
	BlockTypeF64   = BlockType{valueType: F64}
)

// WriteLoopBudget writes instructions that take one unit from the loop budget global
// at index budget and trap when the budget is zero or less afterward.
func (e *Writer) WriteLoopBudget(budget uint32) {
	e.writeGlobalGet(budget)
	e.WriteI64Const(1)
	e.WriteOpcode(OpI64Sub)
	e.writeGlobalSet(budget)
	e.writeGlobalGet(budget)
	e.WriteI64Const(0)
	e.WriteOpcode(OpI64LeS)
	e.WriteIf(BlockTypeEmpty)
	e.WriteUnreachable()
	e.WriteEnd()
}

func (e *Writer) writeGlobalGet(idx uint32) {
	e.WriteOpcode(OpGlobalGet)
	e.WriteLEB128Unsigned(xmath.MustNarrow[uint64](idx))
}

func (e *Writer) writeGlobalSet(idx uint32) {
	e.WriteOpcode(OpGlobalSet)
	e.WriteLEB128Unsigned(xmath.MustNarrow[uint64](idx))
}
