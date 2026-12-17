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
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	// BlockSize is the number of stream bytes in a block.
	BlockSize = 65_536
	// fixedTrailer is the size of the trailer of a block of a fixed-density type.
	fixedTrailer = 4
	// variableTrailer is the size of the trailer of a block of a variable-density type:
	// first_pos, first_off, crc, and tcrc.
	variableTrailer = 16
	// noStart is the first_off of a block in which no sample starts.
	noStart uint32 = 0xFFFFFFFF
	// version is the segment format version that this package writes.
	version uint16 = 1
	// lengthSize is the size of the length that starts each variable-density sample.
	lengthSize = 4
	// stampSize is the size of a stamp of a clock segment.
	stampSize = 8
	// maxLength is the default and the largest Config.MaxLength. A log record and the
	// state hold a stream length in 32 bits.
	maxLength = math.MaxUint32
)

// Config is the identity of a segment, which every checksum of its blocks binds, and
// the layout of its blocks.
type Config struct {
	// DB is the identity of the database.
	//
	// [OPTIONAL]
	DB uint64
	// ID is the identity of the segment.
	//
	// [REQUIRED]
	ID uint64
	// DataType is the data type code of the samples.
	//
	// [REQUIRED]
	DataType uint8
	// Clock is the key of the clock that times the samples.
	//
	// [REQUIRED]
	Clock uint32
	// Variable is true for a variable-density type. Each of its samples is a uint32
	// length and then that many bytes, and a sample can cross blocks.
	//
	// [OPTIONAL]
	Variable bool
	// MaxLength is the longest stream of the segment, in bytes. A write past it fails.
	//
	// [OPTIONAL] Default: 4 GiB less one byte, the largest.
	MaxLength int64
}

func (c Config) place(offset int64) place.Place {
	return place.Segment(c.DB, c.ID, uint64(offset), version, c.DataType, c.Clock)
}

func (c Config) trailer() int64 {
	if c.Variable {
		return variableTrailer
	}
	return fixedTrailer
}

// FileOffset returns the file offset of stream offset x of the segment.
func (c Config) FileOffset(x int64) int64 { return x + c.trailer()*(x/BlockSize) }

// BlockOffset returns the file offset of the n stream bytes at stream offset off, and
// true, when they lie in one block, so that one read of the file holds them. It
// inlines, so that read skips the call and the block loop of Committed.ReadStored.
func (c Config) BlockOffset(off int64, n int) (int64, bool) {
	if off%BlockSize+int64(n) > BlockSize {
		return 0, false
	}
	return c.FileOffset(off), true
}

// cursor is the position of a writer in its stream.
type cursor struct {
	// length is the stream length, and crc the running checksum of the unfinished
	// block.
	length int64
	crc    uint32
	// The fields below count only variable-density samples. samples is the number of
	// samples that start before length, blockPos the number that start before the
	// unfinished block, and blockOff where the first sample in it starts, or noStart.
	samples  uint32
	blockPos uint32
	blockOff uint32
}

// Writer appends samples to one open segment. It is not safe for concurrent use.
type Writer struct {
	cfg       Config
	handle    *Handle
	at        cursor
	committed cursor
	// buf is scratch space that each call can overwrite, so no call returns it.
	buf []byte
}

// scratch returns buf at length n, with undefined contents.
func (w *Writer) scratch(n int64) []byte {
	w.buf = slices.Grow(w.buf[:0], int(n))[:n]
	return w.buf
}

// NewWriter returns the writer of the empty segment of cfg in h. It returns an error
// that wraps validate.ErrValidation when cfg.MaxLength is negative or past 4 GiB less
// one byte.
func NewWriter(h *Handle, cfg Config) (*Writer, error) {
	cfg, err := cfg.limited()
	if err != nil {
		return nil, err
	}
	w := &Writer{cfg: cfg, handle: h}
	w.at = cursor{crc: cfg.place(0).Start(), blockOff: noStart}
	w.committed = w.at
	return w, nil
}

// limited returns c with the default MaxLength when it has none, or an error that wraps
// validate.ErrValidation when its MaxLength is negative or past 4 GiB less one byte.
func (c Config) limited() (Config, error) {
	c.MaxLength = override.Numeric(int64(maxLength), c.MaxLength)
	v := validate.New()
	v.Positive("max_length", c.MaxLength)
	v.LessThanEq("max_length", c.MaxLength, maxLength)
	return c, v.Error()
}

// diskBlock is the unit that a crash during a sync can zero as a whole.
const diskBlock = 4096

// Damage checks the tail and any full block whose trailer shares the last disk block.
// It returns the start of the first failed block, true and whether that block was full.
// It retries failed reads and checksum errors once. A missing file returns an error.
func (s *Committed) Damage(
	r io.ReaderAt,
) (from int64, damaged, fullFailed bool, err error) {
	rd := NewReader(nil)
	tail := s.Length - s.Length%BlockSize
	disk := s.FileOffset(s.Length) &^ (diskBlock - 1)
	if tail > 0 && disk < s.FileOffset(tail) {
		err = rd.hold(r, *s, tail-BlockSize, tail, false)
		if err == nil && s.Variable {
			var trailer [variableTrailer]byte
			_, _, err = s.trailerAt(rd, r, trailer[:], tail/BlockSize-1)
		}
		if err != nil {
			if failedCheck(err) {
				return tail - BlockSize, true, true, nil
			}
			return 0, false, false, err
		}
	}
	if tail < s.Length {
		err = rd.hold(r, *s, tail, s.Length, false)
		if failedCheck(err) {
			return tail, true, false, nil
		}
	}
	return 0, false, false, err
}

func failedCheck(err error) bool {
	return errors.Is(err, place.ErrCorrupt) && !errors.Is(err, os.ErrNotExist)
}

// checkFull reports whether the full block of s in r at stream offset start passes its
// trailer. It reads the block into data, which holds BlockSize bytes.
func (s *Committed) checkFull(r io.ReaderAt, start int64, data []byte) (bool, error) {
	if err := s.ReadStored(r, data, start); err != nil {
		return false, err
	}
	end := s.FileOffset(start + BlockSize)
	t := make([]byte, s.trailer())
	if _, err := r.ReadAt(t, end-s.trailer()); err != nil {
		return false, s.ReadError(err, start)
	}
	crc := place.Update(s.place(s.FileOffset(start)).Start(), data)
	if !s.Variable {
		return binary.LittleEndian.Uint32(t) == crc, nil
	}
	body := variableTrailer - 4
	tcrc := s.place(end - variableTrailer).Sum(t[:body])
	return binary.LittleEndian.Uint32(t[8:]) == crc &&
		binary.LittleEndian.Uint32(t[body:]) == tcrc, nil
}

// Cut returns the count and end offset of the first k of n samples at off, stopping
// before any sample that ends past limit. It checks each block needed to read a length.
func (s *Committed) Cut(
	r io.ReaderAt,
	off int64,
	n, k uint32,
	limit int64,
) (uint32, int64, error) {
	k = min(k, n)
	limit = min(limit, s.Length)
	if limit <= off || k == 0 {
		return 0, off, nil
	}
	if !s.Variable {
		density := telem.DataTypeCode(s.DataType).DataType().Density()
		if density == telem.UnknownDensity {
			return 0, 0, errors.Wrapf(place.ErrCorrupt,
				"segment %d has unknown fixed density for type %d", s.ID, s.DataType)
		}
		count := min(int64(k), density.SampleCount(telem.Size(limit-off)))
		return uint32(count), off + int64(density.Size(count)), nil
	}
	rd := NewReader(nil)
	var length [lengthSize]byte
	for i := range k {
		if off+lengthSize > limit {
			return i, off, nil
		}
		if err := rd.Read(r, *s, length[:], off); err != nil {
			return 0, 0, err
		}
		end := off + lengthSize + int64(binary.LittleEndian.Uint32(length[:]))
		if end > limit {
			return i, off, nil
		}
		off = end
	}
	return k, off, nil
}

// Resume returns the writer of the open segment s in h, at its committed stream length.
// The caller checks the segment with Damage first. For a variable-density type, Resume
// counts the sample starts back from the last full block that has one, which it checks
// against its trailer, and returns an error that wraps place.ErrCorrupt when that check
// fails. It returns an error that wraps validate.ErrValidation when s.MaxLength is
// negative or past 4 GiB less one byte.
func Resume(h *Handle, s Committed) (*Writer, error) {
	var err error
	if s.Config, err = s.limited(); err != nil {
		return nil, err
	}
	at := cursor{length: s.Length, crc: s.TailCRC, blockOff: noStart}
	if s.Variable {
		buf := make([]byte, max(min(BlockSize, s.Length), lengthSize))
		if err := resumeStarts(h, &s, &at, buf); err != nil {
			return nil, err
		}
	}
	return &Writer{cfg: s.Config, handle: h, at: at, committed: at}, nil
}

// resumeStarts sets the sample counts of at, whose length lies on a sample boundary. It
// walks the samples from the first start in the last full block that has one, or from
// the stream start when none has one. It reads into buf, which is as long as the stream
// but no shorter than lengthSize and no longer than BlockSize.
func resumeStarts(h *Handle, s *Committed, at *cursor, buf []byte) error {
	tail := at.length - at.length%BlockSize
	var base uint32
	next := int64(0)
	for k := tail/BlockSize - 1; k >= 0; k-- {
		start := k * BlockSize
		trailer := make([]byte, variableTrailer)
		end := s.FileOffset(start + BlockSize)
		if _, err := h.ReadAt(trailer, end-variableTrailer); err != nil {
			return s.ReadError(err, start)
		}
		off := binary.LittleEndian.Uint32(trailer[4:])
		if off == noStart {
			continue
		}
		ok, err := s.checkFull(h, start, buf)
		if err != nil {
			return err
		}
		if !ok {
			return errors.Wrapf(
				place.ErrCorrupt,
				"block of segment %d of key %d at stream offset %d fails its trailer",
				s.ID,
				s.Key,
				start,
			)
		}
		base, next = binary.LittleEndian.Uint32(trailer), start+int64(off)
		break
	}
	var before, total uint32
	// buf holds the stream bytes [from, to), read a block at a time, so that the length
	// prefixes of short samples cost one read per block.
	var from, to int64
	for next < at.length {
		if next >= tail && at.blockOff == noStart {
			at.blockOff = uint32(next - tail)
		}
		if next < tail {
			before++
		}
		total++
		if next+lengthSize > to {
			n := max(min(int64(len(buf)), at.length-next), lengthSize)
			if err := s.ReadStored(h, buf[:n], next); err != nil {
				return err
			}
			from, to = next, next+n
		}
		next += lengthSize + int64(binary.LittleEndian.Uint32(buf[next-from:]))
	}
	at.blockPos, at.samples = base+before, base+total
	return nil
}

// Write appends p to the stream, with the trailer of each block that p fills, and no
// sync. p holds whole samples. Write stages at most one block and its trailer, so a
// large write takes one write call per block. A failed write puts the writer back to
// its last commit. A write that ends inside a variable-density sample, or that would
// grow the stream past Config.MaxLength, fails with validate.ErrValidation and changes
// nothing.
func (w *Writer) Write(p []byte) error {
	if w.at.length+int64(len(p)) > w.cfg.MaxLength {
		return errors.Wrapf(
			validate.ErrValidation,
			"segment of %d stream bytes cannot grow by %d past its limit of %d",
			w.at.length,
			len(p),
			w.cfg.MaxLength,
		)
	}
	if w.cfg.Variable {
		if err := wholeSamples(p); err != nil {
			return err
		}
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
	// next is the offset in p of the next variable-density sample.
	next := 0
	for i := 0; i < len(p); {
		inBlock := int(w.at.length % BlockSize)
		n := min(BlockSize-inBlock, len(p)-i)
		if len(w.buf)+n+int(w.cfg.trailer()) > BlockSize+variableTrailer {
			if err := flush(); err != nil {
				return err
			}
		}
		if w.cfg.Variable {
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

// countStarts counts the variable-density samples that start in the piece p[i:i+n] of
// one block, from the sample at next, and returns the offset of the sample after them.
func (w *Writer) countStarts(p []byte, next, i, n int) int {
	inBlock := int(w.at.length % BlockSize)
	for ; next < i+n; w.at.samples++ {
		if w.at.blockOff == noStart {
			w.at.blockOff = uint32(inBlock + next - i)
		}
		next += lengthSize + int(binary.LittleEndian.Uint32(p[next:]))
	}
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
		tcrc := w.cfg.place(next - variableTrailer).Sum(dst[t:])
		dst = binary.LittleEndian.AppendUint32(dst, tcrc)
		w.at.blockPos, w.at.blockOff = w.at.samples, noStart
	} else {
		dst = binary.LittleEndian.AppendUint32(dst, w.at.crc)
	}
	w.at.crc = w.cfg.place(next).Start()
	return dst
}

func wholeSamples(p []byte) error {
	for i := 0; i < len(p); {
		if len(p)-i < lengthSize {
			return errors.Wrapf(
				validate.ErrValidation,
				"variable-density write of %d bytes ends inside the length at %d",
				len(p),
				i,
			)
		}
		i += lengthSize + int(binary.LittleEndian.Uint32(p[i:]))
		if i > len(p) {
			return errors.Wrapf(
				validate.ErrValidation,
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

// Point is a sample boundary in the written stream of a Writer, where CommitTo ends a
// commit.
type Point struct {
	// Length is the stream length at the point, and TailCRC the running checksum of the
	// unfinished last block there.
	Length, TailCRC uint32
	at              cursor
}

// PointAt returns the point at stream length length, a sample boundary from the last
// commit to the end of the written bytes. It reads the unfinished block at length back
// for its checksum, and for a variable-density segment walks its samples. It returns an
// error that wraps validate.ErrValidation when length lies outside those bytes.
func (w *Writer) PointAt(length int64) (Point, error) {
	if length < w.committed.length || length > w.at.length {
		return Point{}, errors.Wrapf(
			validate.ErrValidation,
			"stream length %d lies outside the uncommitted bytes from %d to %d",
			length,
			w.committed.length,
			w.at.length,
		)
	}
	at := w.at
	if length != at.length {
		s := Committed{Config: w.cfg, Length: length}
		tail := length - length%BlockSize
		buf := w.scratch(length - tail)
		if err := s.ReadStored(w.handle, buf, tail); err != nil {
			return Point{}, err
		}
		s.TailCRC = place.Update(w.cfg.place(w.cfg.FileOffset(tail)).Start(), buf)
		at = cursor{length: length, crc: s.TailCRC, blockOff: noStart}
		if w.cfg.Variable {
			buf = w.scratch(max(min(BlockSize, length), lengthSize))
			if err := resumeStarts(w.handle, &s, &at, buf); err != nil {
				return Point{}, err
			}
		}
	}
	return Point{Length: uint32(at.length), TailCRC: at.crc, at: at}, nil
}

// After returns the stream length after the n samples of a variable-density segment
// that start at stream length from. It reads their length prefixes back from the
// written bytes.
func (w *Writer) After(from int64, n uint32) (int64, error) {
	s := Committed{Config: w.cfg, Length: w.at.length}
	// buf holds the stream bytes [start, end), read a block at a time, so that the
	// length prefixes of short samples cost one read per block.
	buf := w.scratch(max(min(BlockSize, w.at.length-from), lengthSize))
	var start, end int64
	for range n {
		if from+lengthSize > end {
			k := max(min(int64(len(buf)), w.at.length-from), lengthSize)
			if err := s.ReadStored(w.handle, buf[:k], from); err != nil {
				return 0, err
			}
			start, end = from, from+k
		}
		from += lengthSize + int64(binary.LittleEndian.Uint32(buf[from-start:]))
	}
	return from, nil
}

// Uncommitted returns the written bytes past the last commit, read back from the file
// into buf, which it grows when it is too short. Its errors are those of
// Committed.ReadStored.
func (w *Writer) Uncommitted(buf []byte) ([]byte, error) {
	from := w.committed.length
	if n := int(w.at.length - from); cap(buf) < n {
		buf = make([]byte, n)
	} else {
		buf = buf[:n]
	}
	s := Committed{Config: w.cfg, Length: w.at.length}
	if err := s.ReadStored(w.handle, buf, from); err != nil {
		return buf[:0], err
	}
	return buf, nil
}

// CommitTo marks the written bytes up to p as committed. The bytes past p stay written
// for a later Commit or CommitTo. p must come from PointAt, with no PutBack or commit
// past it since.
func (w *Writer) CommitTo(p Point) { w.committed = p.at }

// PutBack puts the writer back to its last commit. Later writes overwrite the bytes
// past it.
func (w *Writer) PutBack() { w.at = w.committed }

// Len returns the stream length of the written bytes.
func (w *Writer) Len() int64 { return w.at.length }
