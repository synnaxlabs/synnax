// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment

import (
	"encoding/binary"
	"io"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
)

// Committed is the committed part of a segment that a read covers.
type Committed struct {
	Config
	// Key is the key whose samples the segment holds. Errors name it.
	Key uint32
	// Length is the committed length in stream bytes.
	Length int64
	// TailCRC is the running checksum of the unfinished last block at Length.
	TailCRC uint32
}

// Reader reads and checks stream bytes of segments. It keeps the last block that it
// checked until Reset, so a later read inside that block reads no bytes again. It is
// not safe for concurrent use.
type Reader struct {
	block []byte
	// held names the checked bytes of block: their segment, the stream offset of the
	// block, and their size. size is zero when block holds none.
	held struct {
		db, id      uint64
		start, size int64
	}
}

// NewReader returns a reader that holds no checked block yet.
func NewReader() *Reader {
	return &Reader{block: make([]byte, BlockSize+variableTrailer)}
}

// Read reads len(p) stream bytes from stream offset off of the committed segment s in
// r, and checks every block that it reads: a full block against its trailer, and the
// unfinished last block against its tail checksum. It reads each block with one ReadAt,
// and reads a block that fails its check once more before it decides. A block that
// fails twice returns an error that wraps place.ErrCorrupt and names the key, the
// segment, and the stream offset of the block. The bytes must lie in s. A read of a
// file
// that is shorter than s.Length returns an error that wraps place.ErrCorrupt.
func (rd *Reader) Read(r io.ReaderAt, s Committed, p []byte, off int64) error {
	for len(p) > 0 {
		start := off - off%BlockSize
		end := min(start+BlockSize, s.Length)
		n := min(int(end-off), len(p))
		if n == BlockSize && len(p) >= BlockSize+int(s.trailer()) {
			// The block and its trailer land in p, and the next block overwrites the
			// trailer.
			b := p[:BlockSize+s.trailer()]
			if err := rd.readChecked(r, s, start, b); err != nil {
				return err
			}
		} else {
			if err := rd.hold(r, s, start, end); err != nil {
				return err
			}
			copy(p[:n], rd.block[off-start:])
		}
		p, off = p[n:], off+int64(n)
	}
	return nil
}

// Stamp returns stamp i of the samples of s, a clock segment in r, that start at stream
// offset off. It reads the stamp through rd as Read does, or as ReadStored does when rd
// is nil.
func (s *Committed) Stamp(rd *Reader, r io.ReaderAt, off int64, i int) (int64, error) {
	var b [stampSize]byte
	if err := s.read(rd, r, b[:], off+int64(i)*stampSize); err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b[:])), nil
}

// read reads len(p) stream bytes from stream offset off of s in r, through rd as Read
// does, or as ReadStored does when rd is nil.
func (s *Committed) read(rd *Reader, r io.ReaderAt, p []byte, off int64) error {
	if rd == nil {
		return s.ReadStored(r, p, off)
	}
	return rd.Read(r, *s, p, off)
}

// hold makes rd hold the checked block of s from stream offset start to end.
func (rd *Reader) hold(r io.ReaderAt, s Committed, start, end int64) error {
	size := end - start
	if size == BlockSize {
		size += s.trailer()
	}
	if rd.holds(s, start, size) {
		return nil
	}
	rd.held.size = 0
	if err := rd.readChecked(r, s, start, rd.block[:size]); err != nil {
		return err
	}
	rd.held.db, rd.held.id, rd.held.start, rd.held.size = s.DB, s.ID, start, size
	return nil
}

// Reset drops the block that rd holds, so the next read of it reads and checks it
// again. A caller resets a reader before it reads for another caller.
func (rd *Reader) Reset() { rd.held.size = 0 }

// holds reports whether rd holds the size checked bytes at stream offset start of s.
// Blocks only grow, so a longer checked tail holds a shorter one.
func (rd *Reader) holds(s Committed, start, size int64) bool {
	h := rd.held
	return h.size >= size && h.db == s.DB && h.id == s.ID && h.start == start
}

// ReadStored reads the stream bytes of p at stream offset off of s from r as stored,
// with no check, in one ReadAt for each block that they cross, past the trailers
// between blocks. The bytes must lie in s. Its errors are those of Reader.Read for a
// file that does not fit s.
func (s *Committed) ReadStored(r io.ReaderAt, p []byte, off int64) error {
	for len(p) > 0 {
		n := min(int(BlockSize-off%BlockSize), len(p))
		if _, err := r.ReadAt(p[:n], s.FileOffset(off)); err != nil {
			return s.ReadError(err, off)
		}
		p, off = p[n:], off+int64(n)
	}
	return nil
}

// ReadError returns the error of ReadStored for err, the error of a read of the stored
// bytes at stream offset off of s. It lets a caller that reads the bytes of one block
// itself, at the file offset from BlockOffset, return the same errors as ReadStored.
func (s *Committed) ReadError(err error, off int64) error {
	return errors.Wrapf(corruptIfShort(err), "read at stream offset %d of segment %d "+
		"of key %d", off, s.ID, s.Key)
}

// tailCRC returns the running checksum of the unfinished last block of s: TailCRC, or
// the start sum of block 0 when s holds no byte, which a segment that no commit wrote
// stores as 0.
func (s *Committed) tailCRC() uint32 {
	if s.Length == 0 {
		return s.place(0).Start()
	}
	return s.TailCRC
}

// corruptIfShort replaces err with place.ErrCorrupt when it is the error of a file that
// is shorter than its segment. The result does not wrap err, since the readers of a
// range take io.EOF as its end.
func corruptIfShort(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.Wrapf(place.ErrCorrupt, "%v", err)
	}
	return err
}

// readChecked reads the block at stream offset start into b, which holds the block and
// its trailer, or the unfinished last block, and checks it as readTwice does.
func (rd *Reader) readChecked(r io.ReaderAt, s Committed, start int64, b []byte) error {
	err := s.readTwice(r, start, b, checkData)
	if err == nil {
		return nil
	}
	err = corruptIfShort(err)
	if errors.Is(err, place.ErrCorrupt) {
		return errors.Wrapf(err, "block at stream offset %d of segment %d of key %d "+
			"fails two reads", start, s.ID, s.Key)
	}
	return err
}

// check names what readTwice checks a block against.
type check uint8

const (
	// checkData checks a full block against the crc of its trailer, and the unfinished
	// last block against TailCRC.
	checkData check = iota
	// checkTrailer checks as checkData does, and also the trailer of a variable-density
	// full block against its own checksum.
	checkTrailer
)

// readTwice reads b at stream offset start of s from r, and checks it as c says. It
// reads once more when the first read or its check fails, and returns the error of the
// second.
func (s *Committed) readTwice(
	r io.ReaderAt,
	start int64,
	b []byte,
	c check,
) (err error) {
	fileOff := s.FileOffset(start)
	for range 2 {
		var n int
		// io.ReaderAt allows io.EOF with a full read at the end of a file.
		if n, err = r.ReadAt(b, fileOff); err == nil ||
			(errors.Is(err, io.EOF) && n == len(b)) {
			if err = s.checkBlock(fileOff, b); err == nil && c == checkTrailer {
				err = s.checkTrailer(fileOff, b)
			}
			if err == nil {
				return nil
			}
		}
	}
	return err
}

// checkBlock checks b, read at file offset fileOff of s: a full block against the crc
// of its trailer, or the unfinished last block against its tail checksum.
func (s *Committed) checkBlock(fileOff int64, b []byte) error {
	data, want := b, s.tailCRC()
	if len(b) > BlockSize {
		data = b[:BlockSize]
		want = binary.LittleEndian.Uint32(b[BlockSize+crcOffset(s.Variable):])
	}
	if s.place(fileOff).Sum(data) != want {
		return errors.Wrapf(place.ErrCorrupt, "block at file offset %d fails its check",
			fileOff)
	}
	return nil
}

// crcOffset returns the offset of the crc field in a trailer.
func crcOffset(variable bool) int {
	if variable {
		return 8
	}
	return 0
}
