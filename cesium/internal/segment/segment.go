// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package segment writes and reads Cesium segment files. A version 1 segment is a
// stream of sample bytes cut into blocks, each full block followed by a trailer that
// holds its checksum. Lengths and offsets count stream bytes, with no trailers.
package segment

import (
	"encoding/binary"
	"io"
	"math"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

const (
	// BlockSize is the number of stream bytes in a block.
	BlockSize = 65_536
	// FixedTrailer is the size of the trailer of a block of a fixed-density type.
	FixedTrailer = 4
	// VariableTrailer is the size of the trailer of a block of a variable-density type:
	// first_pos, first_off, crc, and tcrc.
	VariableTrailer = 16
	// NoStart is the first_off of a block in which no sample starts.
	NoStart uint32 = 0xFFFFFFFF
	// Version is the format version of the segments that writers write: raw samples.
	Version uint16 = 1
	// ProgressionVersion is the format version of a sealed clock segment that holds its
	// stamps as progressions.
	ProgressionVersion uint16 = 2
	// lengthSize is the size of the length that starts each variable-density sample.
	lengthSize = 4
)

// Config is the identity of a segment, which every checksum of its blocks binds, and
// the layout of its blocks.
type Config struct {
	// Key is the key whose samples the segment holds. Errors name it.
	Key uint32
	// DB is the identity of the database.
	DB uint64
	// ID is the identity of the segment.
	ID uint64
	// DataType is the data type code of the samples.
	DataType uint8
	// Clock is the key of the clock that times the samples.
	Clock uint32
	// Version is the format version of the segment.
	Version uint16
	// Variable is true for a variable-density type. Each of its samples is a uint32
	// length and then that many bytes, and a sample can cross blocks.
	Variable bool
}

func (c Config) place(offset int64) place.Place {
	return place.Segment(c.DB, c.ID, uint64(offset), c.Version, c.DataType, c.Clock)
}

func (c Config) trailer() int64 {
	if c.Variable {
		return VariableTrailer
	}
	return FixedTrailer
}

// FileOffset returns the file offset of stream offset x of the segment.
func (c Config) FileOffset(x int64) int64 { return x + c.trailer()*(x/BlockSize) }

// ReadChecked reads the blocks from block b of the segment in r, of committed length
// and tail checksum tailCRC, as many whole blocks as buf holds with their trailers. It
// checks the checksums of each block, then moves its stream bytes to the start of buf,
// and returns their number. It returns an error that wraps place.ErrCorrupt for a
// checksum that fails.
func (c Config) ReadChecked(
	r io.ReaderAt,
	buf []byte,
	b, length int64,
	tailCRC uint32,
) (int, error) {
	slot := BlockSize + int(c.trailer())
	end, size := b, 0
	for ; end*BlockSize < length; end++ {
		n := slot
		if (end+1)*BlockSize > length {
			n = int(length - end*BlockSize)
		}
		if size+n > len(buf) {
			break
		}
		size += n
	}
	if _, err := r.ReadAt(buf[:size], c.FileOffset(b*BlockSize)); err != nil {
		return 0, errors.Wrapf(err, "read of segment blocks %d to %d", b, end)
	}
	out := 0
	for k := b; k < end; k++ {
		block := buf[(k-b)*int64(slot):]
		n := min(BlockSize, int(length-k*BlockSize))
		sum := place.Update(c.place(c.FileOffset(k*BlockSize)).Start(), block[:n])
		want := tailCRC
		if n == BlockSize {
			trailer := block[BlockSize:slot]
			if c.Variable {
				at := c.FileOffset((k+1)*BlockSize) - VariableTrailer
				tcrc := binary.LittleEndian.Uint32(trailer[12:])
				if c.place(at).Sum(trailer[:12]) != tcrc {
					return 0, errors.Wrapf(place.ErrCorrupt, "trailer of segment "+
						"block %d fails its checksum", k)
				}
				trailer = trailer[8:]
			}
			want = binary.LittleEndian.Uint32(trailer)
		}
		if sum != want {
			return 0, errors.Wrapf(place.ErrCorrupt, "segment block %d fails its "+
				"checksum", k)
		}
		out += copy(buf[out:], block[:n])
	}
	return out, nil
}

// cursor is the position of a writer in its stream.
type cursor struct {
	// length is the stream length, and crc the running checksum of the unfinished
	// block.
	length int64
	crc    uint32
	// The fields below count only variable-density samples. samples is the number of
	// samples that start before length, blockPos the number that start before the
	// unfinished block, and blockOff where the first sample in it starts, or NoStart.
	samples  uint32
	blockPos uint32
	blockOff uint32
	// rest is the number of bytes from length to the next sample start, past a sample
	// that a Copy left unfinished. head holds the split first bytes of its length when
	// split is above zero, and rest is not known until a Copy brings the others.
	rest  uint32
	head  [lengthSize]byte
	split uint8
}

// Writer appends samples to one open segment. It is not safe for concurrent use.
type Writer struct {
	cfg       Config
	handle    *Handle
	at        cursor
	committed cursor
	buf       []byte
}

// NewWriter returns the writer of the empty segment of cfg in h.
func NewWriter(h *Handle, cfg Config) *Writer {
	w := &Writer{cfg: cfg, handle: h}
	w.at = cursor{crc: cfg.place(0).Start(), blockOff: NoStart}
	w.committed = w.at
	return w
}

// diskBlock is the unit that a crash during a sync can zero as a whole.
const diskBlock = 4096

// Damage checks every committed byte of the open segment of c in r that shares a disk
// block with its end at length, since a crash during the next sync can zero that disk
// block. It checks the tail against tailCRC, and the last full block against its
// trailer when the disk block starts in it. When a check fails, it returns the stream
// offset of the disk block's first data byte and true, and whether the disk block holds
// the trailer of the last full block, which is then lost.
func (c Config) Damage(
	r io.ReaderAt,
	length int64,
	tailCRC uint32,
) (from int64, damaged, lostTrailer bool, err error) {
	tail := length - length%BlockSize
	buf := make([]byte, length-tail)
	if err = c.ReadStored(r, buf, tail); err != nil {
		return 0, false, false, err
	}
	ok := place.Update(c.place(c.FileOffset(tail)).Start(), buf) == tailCRC
	disk := c.FileOffset(length) &^ (diskBlock - 1)
	if tail > 0 && disk < c.FileOffset(tail) {
		full, err := c.checkFull(r, tail-BlockSize)
		if err != nil {
			return 0, false, false, err
		}
		ok = ok && full
	}
	if ok {
		return 0, false, false, nil
	}
	return c.streamOffset(disk), true, tail > 0 && disk < c.FileOffset(tail), nil
}

// checkFull reports whether the full block of c in r at stream offset start passes its
// trailer.
func (c Config) checkFull(r io.ReaderAt, start int64) (bool, error) {
	data := make([]byte, BlockSize)
	if err := c.ReadStored(r, data, start); err != nil {
		return false, err
	}
	end := c.FileOffset(start + BlockSize)
	t := make([]byte, c.trailer())
	if _, err := r.ReadAt(t, end-c.trailer()); err != nil {
		return false, err
	}
	crc := place.Update(c.place(c.FileOffset(start)).Start(), data)
	if !c.Variable {
		return binary.LittleEndian.Uint32(t) == crc, nil
	}
	body := VariableTrailer - 4
	tcrc := c.place(end - VariableTrailer).Sum(t[:body])
	return binary.LittleEndian.Uint32(t[8:]) == crc &&
		binary.LittleEndian.Uint32(t[body:]) == tcrc, nil
}

// streamOffset returns the stream offset of the first data byte of c at or after file
// offset x.
func (c Config) streamOffset(x int64) int64 {
	stride := BlockSize + c.trailer()
	if in := x % stride; in < BlockSize {
		return x/stride*BlockSize + in
	}
	return (x/stride + 1) * BlockSize
}

// Cut returns the position and stream offset of the first sample of the pointer at
// stream offset off, with n samples, that is sample k or that has a byte at or after
// stream offset from, whichever comes first. It reads only bytes before both.
func (c Config) Cut(
	r io.ReaderAt,
	off int64,
	n, k uint32,
	from int64,
) (uint32, int64, error) {
	k = min(k, n)
	if !c.Variable {
		size := int64(telem.DataTypeCode(c.DataType).DataType().Density().Size(1))
		if from > off {
			k = min(k, uint32((from-off)/size))
		} else {
			k = 0
		}
		return k, off + int64(k)*size, nil
	}
	buf := make([]byte, BlockSize)
	var lo, hi int64
	x := off
	for j := range k {
		if x < lo || x+lengthSize > hi {
			lo, hi = x, min(x+BlockSize, from)
			if err := c.ReadStored(r, buf[:hi-lo], lo); err != nil {
				return 0, 0, err
			}
		}
		end := x + lengthSize + int64(binary.LittleEndian.Uint32(buf[x-lo:]))
		if end > from {
			return j, x, nil
		}
		x = end
	}
	return k, x, nil
}

// Resume returns the writer of the open segment of cfg in h, at its committed stream
// length, whose unfinished last block has the running checksum tailCRC. The caller
// checks the segment with Damage first. For a variable-density type, Resume counts the
// sample starts back from the last full block that has one, which it checks against its
// trailer, and returns an error that wraps place.ErrCorrupt when that check fails.
func Resume(h *Handle, cfg Config, length int64, tailCRC uint32) (*Writer, error) {
	at := cursor{length: length, crc: tailCRC, blockOff: NoStart}
	if cfg.Variable {
		if err := resumeStarts(h, cfg, &at); err != nil {
			return nil, err
		}
	}
	return &Writer{cfg: cfg, handle: h, at: at, committed: at}, nil
}

// resumeStarts sets the sample counts of at, whose length lies on a sample boundary. It
// walks the samples from the first start in the last full block that has one, or from
// the stream start when none has one.
func resumeStarts(h *Handle, cfg Config, at *cursor) error {
	tail := at.length - at.length%BlockSize
	var base uint32
	next := int64(0)
	for k := tail/BlockSize - 1; k >= 0; k-- {
		start := k * BlockSize
		trailer := make([]byte, VariableTrailer)
		end := cfg.FileOffset(start + BlockSize)
		if _, err := h.ReadAt(trailer, end-VariableTrailer); err != nil {
			return err
		}
		off := binary.LittleEndian.Uint32(trailer[4:])
		if off == NoStart {
			continue
		}
		ok, err := cfg.checkFull(h, start)
		if err != nil {
			return err
		}
		if !ok {
			return errors.Wrapf(
				place.ErrCorrupt,
				"block of segment %d at stream offset %d fails its trailer",
				cfg.ID,
				start,
			)
		}
		base, next = binary.LittleEndian.Uint32(trailer), start+int64(off)
		break
	}
	var before, total uint32
	size := make([]byte, lengthSize)
	for next < at.length {
		if next >= tail && at.blockOff == NoStart {
			at.blockOff = uint32(next - tail)
		}
		if next < tail {
			before++
		}
		total++
		if err := cfg.ReadStored(h, size, next); err != nil {
			return err
		}
		next += lengthSize + int64(binary.LittleEndian.Uint32(size))
	}
	at.blockPos, at.samples = base+before, base+total
	return nil
}

// Write appends p to the stream, with the trailer of each block that p fills, and no
// sync. p holds whole samples. Write stages at most one block and its trailer, so a
// large write takes one write call per block. A failed write puts the writer back to
// its last commit. A write that ends inside a variable-density sample, or that would
// grow the stream past 4 GiB, fails and changes nothing.
func (w *Writer) Write(p []byte) error {
	if w.cfg.Variable {
		if err := wholeSamples(p); err != nil {
			return err
		}
	}
	return w.write(p, true)
}

// Copy is Write for p that may start or end inside a variable-density sample, whose
// other bytes the Copy before or after it holds. The bytes up to a commit must hold
// whole samples.
func (w *Writer) Copy(p []byte) error { return w.write(p, true) }

// zeroBlock is the source of the zeros that Pad writes. Nothing writes to it.
var zeroBlock [BlockSize]byte

// Pad appends zeros to the end of the unfinished last block, with its trailer, and
// counts no sample in them. The written bytes must end with a whole sample.
func (w *Writer) Pad() error {
	if w.cfg.Variable && (w.at.rest != 0 || w.at.split != 0) {
		return errors.Newf("pad of a segment at %d stream bytes, inside a sample",
			w.at.length)
	}
	return w.write(zeroBlock[:(BlockSize-w.at.length%BlockSize)%BlockSize], false)
}

// write appends p, and counts the variable-density samples that start in it when count
// is true.
func (w *Writer) write(p []byte, count bool) error {
	if w.at.length+int64(len(p)) > math.MaxUint32 {
		return errors.Newf(
			"segment of %d stream bytes cannot grow by %d past 4 GiB",
			w.at.length,
			len(p),
		)
	}
	at := w.cfg.FileOffset(w.at.length)
	w.buf = w.buf[:0]
	flush := func() error {
		if len(w.buf) == 0 {
			return nil
		}
		if _, err := w.handle.WriteAt(w.buf, at); err != nil {
			w.PutBack()
			return err
		}
		at += int64(len(w.buf))
		w.buf = w.buf[:0]
		return nil
	}
	count = count && w.cfg.Variable
	// next is the offset in p of the next variable-density sample.
	next := 0
	if count {
		next = w.start(p)
	}
	for i := 0; i < len(p); {
		inBlock := int(w.at.length % BlockSize)
		n := min(BlockSize-inBlock, len(p)-i)
		if len(w.buf)+n+int(w.cfg.trailer()) > BlockSize+VariableTrailer {
			if err := flush(); err != nil {
				return err
			}
		}
		if count {
			next = w.countStarts(p, next, i, n)
		}
		w.at.crc = place.Update(w.at.crc, p[i:i+n])
		w.at.length += int64(n)
		if inBlock+n < BlockSize && len(w.buf) == 0 {
			// The last piece, with nothing staged before it, needs no copy.
			if _, err := w.handle.WriteAt(p[i:i+n], at); err != nil {
				w.PutBack()
				return err
			}
			return nil
		}
		w.buf = append(w.buf, p[i:i+n]...)
		i += n
		if inBlock+n == BlockSize {
			w.buf = w.appendTrailer(w.buf)
		}
	}
	return flush()
}

// start returns the offset in p of the first variable-density sample that starts in p
// or after it, past the sample that the last Copy left unfinished.
func (w *Writer) start(p []byte) int {
	if w.at.split == 0 {
		return int(w.at.rest)
	}
	n := copy(w.at.head[w.at.split:], p)
	if int(w.at.split)+n < lengthSize {
		w.at.split += uint8(n)
		return len(p)
	}
	w.at.split = 0
	return n + int(binary.LittleEndian.Uint32(w.at.head[:]))
}

// countStarts counts the variable-density samples that start in the piece p[i:i+n] of
// one block, from the sample at next, and returns the offset of the sample after them.
func (w *Writer) countStarts(p []byte, next, i, n int) int {
	inBlock := int(w.at.length % BlockSize)
	for next < i+n {
		w.at.samples++
		if w.at.blockOff == NoStart {
			w.at.blockOff = uint32(inBlock + next - i)
		}
		if next+lengthSize > len(p) {
			w.at.split = uint8(copy(w.at.head[:], p[next:]))
			next = len(p)
			break
		}
		next += lengthSize + int(binary.LittleEndian.Uint32(p[next:]))
	}
	w.at.rest = uint32(max(next-len(p), 0))
	return next
}

// appendTrailer appends the trailer of the block that just filled to dst, and starts
// the next block.
func (w *Writer) appendTrailer(dst []byte) []byte {
	next := w.cfg.FileOffset(w.at.length)
	if w.cfg.Variable {
		t := len(dst)
		dst = binary.LittleEndian.AppendUint32(dst, w.at.blockPos)
		dst = binary.LittleEndian.AppendUint32(dst, w.at.blockOff)
		dst = binary.LittleEndian.AppendUint32(dst, w.at.crc)
		tcrc := w.cfg.place(next - VariableTrailer).Sum(dst[t:])
		dst = binary.LittleEndian.AppendUint32(dst, tcrc)
		w.at.blockPos, w.at.blockOff = w.at.samples, NoStart
	} else {
		dst = binary.LittleEndian.AppendUint32(dst, w.at.crc)
	}
	w.at.crc = w.cfg.place(next).Start()
	return dst
}

func wholeSamples(p []byte) error {
	for i := 0; i < len(p); {
		if len(p)-i < lengthSize {
			return errors.Newf(
				"variable-density write of %d bytes ends inside the length at %d",
				len(p),
				i,
			)
		}
		i += lengthSize + int(binary.LittleEndian.Uint32(p[i:]))
		if i > len(p) {
			return errors.Newf(
				"variable-density write of %d bytes ends inside a sample",
				len(p),
			)
		}
	}
	return nil
}

// Pending returns the stream length of the written bytes and the running checksum of
// the unfinished last block there, which Commit commits. A caller logs them, and calls
// Commit once the commit is accepted, or PutBack when it is refused.
func (w *Writer) Pending() (length, tailCRC uint32) {
	return uint32(w.at.length), w.at.crc
}

// Commit marks the written bytes as committed, and returns what Pending returns.
func (w *Writer) Commit() (length, tailCRC uint32) {
	w.committed = w.at
	return w.Pending()
}

// PutBack puts the writer back to its last commit. Later writes overwrite the bytes
// past it.
func (w *Writer) PutBack() { w.at = w.committed }

// Len returns the stream length of the written bytes.
func (w *Writer) Len() int64 { return w.at.length }
