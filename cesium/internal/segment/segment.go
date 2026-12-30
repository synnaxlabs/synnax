// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package segment writes and reads Cesium segment files. A segment is a stream of
// sample bytes cut into blocks, each full block followed by a trailer that holds its
// checksum. Lengths and offsets count stream bytes, with no trailers. The format
// version of a segment sets the layout of its stream and trailers.
package segment

import (
	"encoding/binary"
	"io"
	"math"
	"os"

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
	// keyframeTrailer is the size of the trailer of a block of KeyframeVersion:
	// first_pos, first_off, last_key, crc, and tcrc.
	keyframeTrailer = 20
	// maxTrailer is the size of the longest trailer.
	maxTrailer = keyframeTrailer
	// noStart is the first_off of a block in which no sample starts.
	noStart uint32 = 0xFFFFFFFF
	// noKeyframe is the last_key of a block with no keyframe in it or before it.
	noKeyframe uint32 = 0xFFFFFFFF
	// RawVersion is the format version of the segments that writers write for each type
	// without keyframes: raw samples.
	RawVersion uint16 = 1
	// ProgressionVersion is the format version of a sealed clock segment that holds its
	// stamps as progressions.
	ProgressionVersion uint16 = 2
	// KeyframeVersion is the format version of the segments that writers write for a
	// type with keyframes. It is the raw format with the stream offset of the last
	// keyframe in the trailer of each block. The type is of variable density.
	KeyframeVersion uint16 = 4
	// PackedVersion is the format version of a sealed segment that holds each block of
	// its samples packed. The pointers into it keep the offsets of its raw samples. A
	// sample takes 1, 2, 4, or 8 bytes.
	PackedVersion uint16 = 5
	// LengthSize is the size of the length that starts each variable-density sample.
	LengthSize = 4
	// StampSize is the size of a stamp of a clock segment.
	StampSize = 8
	// maxLength is the default and the largest Config.MaxLength. A log record and the
	// state hold a stream length in 32 bits.
	maxLength = math.MaxUint32
)

// VersionOf returns the format version of a new segment that holds samples of the data
// type code dataType.
func VersionOf(dataType uint8) uint16 {
	if telem.DataTypeCode(dataType).DataType().HasKeyframes() {
		return KeyframeVersion
	}
	return RawVersion
}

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
	// Version is the format version of the segment, which every checksum binds.
	//
	// [OPTIONAL] Default: 1, the raw format.
	Version uint16
	// Variable is true for a variable-density type. Each of its samples is a uint32
	// length and then that many bytes, and a sample can cross blocks.
	//
	// [OPTIONAL]
	Variable bool
	// MaxLength is the longest stream of the segment, in bytes. A write past it fails.
	//
	// [OPTIONAL] Default: 4 GiB less one byte, the largest.
	MaxLength int64
	// Bare is true for a version 0 segment: an old data file with no trailers. Only the
	// Checks of a Committed check its reads.
	//
	// [OPTIONAL]
	Bare bool
}

func (c Config) place(offset int64) place.Place {
	return place.Segment(
		c.DB,
		c.ID,
		uint64(offset),
		override.Numeric(RawVersion, c.Version),
		c.DataType,
		c.Clock,
	)
}

// Encoded reports whether a segment of c holds its samples encoded, so that a read of
// them needs a Reader. The pointers into it keep the offsets of its raw samples.
func (c Config) Encoded() bool {
	return c.Version == ProgressionVersion || c.Version == PackedVersion
}

func (c Config) trailer() int64 {
	switch {
	case c.Bare:
		return 0
	case c.Version == KeyframeVersion:
		return keyframeTrailer
	case c.Variable:
		return variableTrailer
	}
	return fixedTrailer
}

// crcOffset returns the offset of the checksum of the block in its trailer.
func (c Config) crcOffset() int64 {
	if !c.Variable {
		return 0
	}
	return c.trailer() - 8
}

// FileOffset returns the file offset of stream offset x of the segment.
func (c Config) FileOffset(x int64) int64 { return x + c.trailer()*(x/BlockSize) }

// StreamLength returns the stream length of a file of the segment of size bytes. A
// trailer that the file cuts short adds no byte.
func (c Config) StreamLength(size int64) int64 {
	slot := BlockSize + c.trailer()
	return size/slot*BlockSize + min(size%slot, BlockSize)
}

// TailCRC returns the running checksum of the unfinished last block of the segment in r
// at stream length length, which a commit at length holds.
func (c Config) TailCRC(r io.ReaderAt, length int64) (uint32, error) {
	start := length - length%BlockSize
	if length == start {
		return c.tailCRC(start, nil), nil
	}
	b := make([]byte, length-start)
	if _, err := r.ReadAt(b, c.FileOffset(start)); err != nil {
		return 0, errors.Wrapf(err, "read of the tail block at stream offset %d", start)
	}
	return c.tailCRC(start, b), nil
}

// tailCRC returns the running checksum of b, the stream bytes of the block that starts
// at stream offset start.
func (c Config) tailCRC(start int64, b []byte) uint32 {
	return place.Update(c.place(c.FileOffset(start)).Start(), b)
}

// BlockOffset returns the file offset of the n stream bytes at stream offset off, and
// true, when they lie in one block, so that one read of the file holds them. It
// inlines, so that read skips the call and the block loop of Reader.ReadStored.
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
	// lastKey is the stream offset of the last keyframe before length, or noKeyframe.
	// Only a segment of KeyframeVersion counts it.
	lastKey uint32
}

// Writer appends samples to one open segment. It is not safe for concurrent use.
type Writer struct {
	cfg       Config
	handle    *Handle
	at        cursor
	committed cursor
	// split is where the next Commit ends when hasSplit is true.
	split    cursor
	hasSplit bool
	buf      []byte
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
	w.at = cursor{crc: cfg.place(0).Start(), blockOff: noStart, lastKey: noKeyframe}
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
	rd *Reader,
	r io.ReaderAt,
) (from int64, damaged, fullFailed bool, err error) {
	rd.Reset()
	tail := s.Length - s.Length%BlockSize
	disk := (s.FileOffset(s.Length) - 1) &^ (diskBlock - 1)
	if tail > 0 && disk < s.FileOffset(tail) {
		err = rd.hold(r, *s, tail-BlockSize, tail, false)
		if err == nil && s.Variable {
			var trailer [maxTrailer]byte
			_, _, err = s.trailerAt(r, trailer[:], tail/BlockSize-1)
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
	var length [LengthSize]byte
	for i := range k {
		if off+LengthSize > limit {
			return i, off, nil
		}
		if err := rd.Read(r, *s, length[:], off); err != nil {
			return 0, 0, err
		}
		end := off + LengthSize + int64(binary.LittleEndian.Uint32(length[:]))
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
func Resume(rd *Reader, h *Handle, s Committed) (*Writer, error) {
	var err error
	if s.Config, err = s.limited(); err != nil {
		return nil, err
	}
	at := cursor{
		length:   s.Length,
		crc:      s.TailCRC,
		blockOff: noStart,
		lastKey:  noKeyframe,
	}
	if s.Variable {
		if err := resumeStarts(rd, h, &s, &at); err != nil {
			return nil, err
		}
	}
	return &Writer{cfg: s.Config, handle: h, at: at, committed: at}, nil
}

// resumeStarts counts samples from the last full block that holds a start. In a segment
// of KeyframeVersion, it also finds the last keyframe.
func resumeStarts(rd *Reader, h *Handle, s *Committed, at *cursor) error {
	base, next, err := lastStart(h, s, at)
	if err != nil {
		return err
	}
	tail := at.length - at.length%BlockSize
	// head is the bytes at the start of a sample that the walk reads: its length, and
	// the byte that tells a keyframe.
	head := int64(LengthSize)
	if s.Version == KeyframeVersion {
		head++
	}
	var before, total uint32
	for next < at.length {
		start := next - next%BlockSize
		end := min(start+BlockSize, at.length)
		if err := rd.hold(h, *s, start, end, false); err != nil {
			return err
		}
		if start == tail {
			at.blockOff = uint32(next - tail)
		}
		data := rd.block[:end-start]
		for next+head <= end {
			if s.keyframeAt(data[next-start:]) {
				at.lastKey = uint32(next)
			}
			next += LengthSize + int64(binary.LittleEndian.Uint32(data[next-start:]))
			total++
		}
		if next < end {
			if next+LengthSize > at.length {
				return errors.Wrapf(place.ErrCorrupt,
					"length at %d crosses the end of segment %d", next, s.ID)
			}
			// A split head belongs to this block. Read replaces the held bytes.
			var b [LengthSize + 1]byte
			split := b[:min(head, at.length-next)]
			if err := rd.Read(h, *s, split, next); err != nil {
				return err
			}
			if s.keyframeAt(split) {
				at.lastKey = uint32(next)
			}
			next += LengthSize + int64(binary.LittleEndian.Uint32(split))
			total++
		}
		if start < tail {
			before = total
		}
	}
	if next > at.length {
		return errors.Wrapf(place.ErrCorrupt,
			"sample ends at %d past the end of segment %d", next, s.ID)
	}
	at.blockPos, at.samples = base+before, base+total
	return nil
}

// lastStart returns the offset of the first start in the last full block that holds
// one, and the count of the samples before it. Both are zero when no full block holds a
// start. It sets the last keyframe of at to that of the last full block.
func lastStart(
	h *Handle,
	s *Committed,
	at *cursor,
) (base uint32, next int64, err error) {
	var trailer [maxTrailer]byte
	last := at.length/BlockSize - 1
	for k := last; k >= 0; k-- {
		pos, off, err := s.trailerAt(h, trailer[:], k)
		if err != nil {
			return 0, 0, err
		}
		if k == last {
			at.lastKey = s.lastKey(trailer[:])
		}
		if off != noStart {
			return pos, k*BlockSize + int64(off), nil
		}
	}
	return 0, 0, nil
}

// Write appends p to the stream, with the trailer of each block that p fills, and no
// sync. p holds whole samples. Write stages at most one block and its trailer, so a
// large write takes one write call per block. A failed write puts the writer back to
// its last commit. A write that ends inside a variable-density sample, or that would
// grow the stream past Config.MaxLength, fails with validate.ErrValidation and changes
// nothing.
func (w *Writer) Write(p []byte) error {
	if w.cfg.Variable {
		if err := wholeSamples(p); err != nil {
			return err
		}
	}
	return w.write(p, true)
}

// zeroBlock is the source of the zeros that Pad writes. Nothing writes to it.
var zeroBlock [BlockSize]byte

// Pad appends zeros to the end of the unfinished last block, with its trailer, and
// counts no sample in them. It fails as Write does past Config.MaxLength.
func (w *Writer) Pad() error {
	return w.write(zeroBlock[:(BlockSize-w.at.length%BlockSize)%BlockSize], false)
}

// write appends p, and counts the variable-density samples that start in it when count
// is true.
func (w *Writer) write(p []byte, count bool) error {
	if w.at.length+int64(len(p)) > w.cfg.MaxLength {
		return errors.Wrapf(
			validate.ErrValidation,
			"segment of %d stream bytes cannot grow by %d past its limit of %d",
			w.at.length,
			len(p),
			w.cfg.MaxLength,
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
	for i := 0; i < len(p); {
		inBlock := int(w.at.length % BlockSize)
		n := min(BlockSize-inBlock, len(p)-i)
		if len(w.buf)+n+int(w.cfg.trailer()) > BlockSize+maxTrailer {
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

// countStarts counts the variable-density samples that start in the piece p[i:i+n] of
// one block, from the sample at next, and returns the offset of the sample after them.
func (w *Writer) countStarts(p []byte, next, i, n int) int {
	inBlock := int(w.at.length % BlockSize)
	for ; next < i+n; w.at.samples++ {
		if w.at.blockOff == noStart {
			w.at.blockOff = uint32(inBlock + next - i)
		}
		if w.cfg.keyframeAt(p[next:]) {
			w.at.lastKey = uint32(w.at.length) + uint32(next-i)
		}
		next += LengthSize + int(binary.LittleEndian.Uint32(p[next:]))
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
		if w.cfg.Version == KeyframeVersion {
			dst = binary.LittleEndian.AppendUint32(dst, w.at.lastKey)
		}
		dst = binary.LittleEndian.AppendUint32(dst, w.at.crc)
		tcrc := w.cfg.place(next - w.cfg.trailer()).Sum(dst[t:])
		dst = binary.LittleEndian.AppendUint32(dst, tcrc)
		w.at.blockPos, w.at.blockOff = w.at.samples, noStart
	} else {
		dst = binary.LittleEndian.AppendUint32(dst, w.at.crc)
	}
	w.at.crc = w.cfg.place(next).Start()
	return dst
}

// keyframeAt reports whether c is of KeyframeVersion and p starts with a keyframe. p
// starts with the length of a sample.
func (c Config) keyframeAt(p []byte) bool {
	return c.Version == KeyframeVersion && len(p) > LengthSize &&
		binary.LittleEndian.Uint32(p) > 0 &&
		telem.IsKeyframe(
			telem.DataTypeCode(c.DataType).DataType(),
			p[LengthSize:LengthSize+1],
		)
}

func wholeSamples(p []byte) error {
	for i := 0; i < len(p); {
		if len(p)-i < LengthSize {
			return errors.Wrapf(
				validate.ErrValidation,
				"variable-density write of %d bytes ends inside the length at %d",
				len(p),
				i,
			)
		}
		i += LengthSize + int(binary.LittleEndian.Uint32(p[i:]))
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

// Split ends the next Commit at the bytes written so far, so that the bytes written
// after the call stay uncommitted until the Commit after it. A second Split before the
// next Commit does nothing.
func (w *Writer) Split() {
	if !w.hasSplit {
		w.split, w.hasSplit = w.at, true
	}
}

// Commit marks the written bytes as committed, up to the last Split, and returns the
// stream length of the committed bytes and the running checksum of the unfinished last
// block there.
func (w *Writer) Commit() (length, tailCRC uint32) {
	w.committed = w.at
	if w.hasSplit {
		w.committed, w.hasSplit = w.split, false
	}
	return uint32(w.committed.length), w.committed.crc
}

// Uncommitted returns the written bytes past the last commit, read back from the file
// into buf, which it grows when it is too short. Its errors are those of
// Reader.ReadStored.
func (w *Writer) Uncommitted(buf []byte) ([]byte, error) {
	from := w.committed.length
	if n := int(w.at.length - from); cap(buf) < n {
		buf = make([]byte, n)
	} else {
		buf = buf[:n]
	}
	s := Committed{Config: w.cfg, Length: w.at.length}
	if err := s.readStored(nil, w.handle, buf, from); err != nil {
		return buf[:0], err
	}
	return buf, nil
}

// PutBack puts the writer back to its last commit, and takes back a Split since. Later
// writes overwrite the bytes past it.
func (w *Writer) PutBack() { w.at, w.hasSplit = w.committed, false }
