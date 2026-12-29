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
	// Checks are the checksums of a bare segment that has its check file, which Read
	// then checks, or nil.
	Checks *Checks
}

// Reader reads and checks stream bytes of segments. It holds the last block that it
// read for part of a block until Reset, so a later read inside that block reads no
// bytes again. With a cache in use, a probe takes its full block from the cache when
// the cache holds it, and adds the block once it checks it. A probe is a read inside
// one block that does not go on from the last read of the reader. Other reads, such as
// scans, read past the cache. A Reader is not safe for concurrent use.
type Reader struct {
	cache *Cache
	// cacheOff is true while probes read past the cache.
	cacheOff bool
	// end is where the last read ended: its segment, and the stream offset after it.
	end struct {
		id  uint64
		off int64
	}
	// buf is what the next read from the disk fills, or nil until the reader needs one.
	buf []byte
	// block holds the checked bytes that held names: buf, or the bytes of cached.
	block []byte
	// cached is the block of the cache that the reader holds, or nil.
	cached *block
	// held names the checked bytes of block: their segment, the stream offset of the
	// block, and their size. size is zero when block holds none.
	held struct {
		db, id      uint64
		start, size int64
	}
	// tab is the table of the version 2 segment that the reader read last.
	tab table
	// word holds a footer or an entry of a version 2 table, or a stamp of a version 2
	// or
	// version 5 segment.
	word [footerSize]byte
	// packed is the table of the version 5 segment that the reader read last, or nil
	// until it reads one.
	packed *packed
	// checksOff is true while reads of version 5 segments check no block.
	checksOff bool
	// vec is the vectored read that rd keeps across its reads of stored bytes.
	vec vecRead
}

// NewReader returns a reader that holds no checked block yet. It shares the blocks of
// cache, or reads each block from the disk when cache is nil.
func NewReader(cache *Cache) *Reader {
	return &Reader{cache: cache}
}

// UseCache sets whether the probes of the next reads use the cache. A new reader uses
// it.
func (rd *Reader) UseCache(use bool) { rd.cacheOff = !use }

// Read reads len(p) stream bytes from stream offset off of the committed segment s in
// r, and checks every block that it reads: a full block against its trailer, and the
// unfinished last block against s.TailCRC. It reads each block with one ReadAt, and
// reads a block that fails its check once more before it decides. A block that fails
// twice returns an error that wraps place.ErrCorrupt and names the key, the segment,
// and the stream offset of the block. The bytes must lie in s. A read of a file that is
// shorter than s.Length returns an error that wraps place.ErrCorrupt. Read checks each
// block of a bare segment against its Checks, and reads a bare segment with no Checks
// as Reader.ReadStored does.
func (rd *Reader) Read(r io.ReaderAt, s Committed, p []byte, off int64) error {
	if s.Bare && s.Checks == nil {
		return rd.ReadStored(r, s, p, off)
	}
	probe := rd.cache != nil && !rd.cacheOff &&
		(s.ID != rd.end.id || off != rd.end.off) &&
		off/BlockSize == (off+int64(len(p))-1)/BlockSize
	rd.end.id, rd.end.off = s.ID, off+int64(len(p))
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
			if err := rd.hold(r, s, start, end, probe); err != nil {
				return err
			}
			copy(p[:n], rd.block[off-start:])
		}
		p, off = p[n:], off+int64(n)
	}
	return nil
}

// Stamp returns stamp i of the samples of s, a clock segment in r, that start at stream
// offset off. It reads the stamp through rd as Read does, or as Reader.ReadStored does
// when rd is nil. It decodes the stamp of a version 2 or version 5 segment through rd,
// which must not be nil.
func (s *Committed) Stamp(rd *Reader, r io.ReaderAt, off int64, i int) (int64, error) {
	var b [StampSize]byte
	if err := s.Stamps(rd, r, b[:], off, i); err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b[:])), nil
}

// Stamps reads the stamps from stamp i of the samples of s that start at stream offset
// off into dst, each an int64, little-endian, as Stamp reads one.
func (s *Committed) Stamps(
	rd *Reader,
	r io.ReaderAt,
	dst []byte,
	off int64,
	i int,
) error {
	switch s.Version {
	case ProgressionVersion:
		return rd.Stamps(r, *s, dst, off/StampSize+int64(i))
	case PackedVersion:
		return rd.Unpack(r, *s, dst, off+int64(i)*StampSize)
	default:
	}
	return s.read(rd, r, dst, off+int64(i)*StampSize)
}

// read reads len(p) stream bytes from stream offset off of s in r, through rd as Read
// does, or as Reader.ReadStored does when rd is nil.
func (s *Committed) read(rd *Reader, r io.ReaderAt, p []byte, off int64) error {
	if rd == nil {
		return s.readStored(nil, r, p, off)
	}
	if s.Bare && s.Checks == nil {
		return rd.ReadStored(r, *s, p, off)
	}
	return rd.Read(r, *s, p, off)
}

// hold makes rd hold the checked block of s from stream offset start to end, through
// the cache for a probe.
func (rd *Reader) hold(r io.ReaderAt, s Committed, start, end int64, probe bool) error {
	size := end - start
	if size == BlockSize {
		size += s.trailer()
	}
	if rd.holds(s, start, size) {
		return nil
	}
	rd.held.size = 0
	if err := rd.fill(r, s, start, size, probe && end-start == BlockSize); err != nil {
		return err
	}
	rd.held.db, rd.held.id, rd.held.start, rd.held.size = s.DB, s.ID, start, size
	return nil
}

// fill makes the block of rd the checked size bytes at stream offset start of s: from
// the cache for a shared full block that it holds, or from r.
func (rd *Reader) fill(
	r io.ReaderAt,
	s Committed,
	start, size int64,
	shared bool,
) error {
	k := blockKey{id: s.ID, start: start}
	if !shared {
		rd.release()
	} else if b, ok := rd.cache.get(k, rd.cached); ok {
		rd.cached, rd.block = b, b.data
		return nil
	} else {
		rd.cached = nil
	}
	if rd.buf == nil {
		rd.buf = make([]byte, BlockSize+maxTrailer)
	}
	if err := rd.readChecked(r, s, start, rd.buf[:size]); err != nil {
		return err
	}
	rd.block = rd.buf
	if shared {
		rd.cached, rd.buf = rd.cache.put(k, rd.buf)
		rd.block = rd.cached.data
	}
	return nil
}

// Reset makes rd as a new reader: it drops the block that rd holds, forgets where the
// last read ended, and uses the cache and the checks again. A caller resets a reader
// when it is done with it, which lets the cache drop the block.
func (rd *Reader) Reset() {
	rd.release()
	rd.vec.reset()
	rd.held.size, rd.end.id, rd.cacheOff = 0, 0, false
	rd.checksOff = false
}

// release drops the hold of rd on its cached block.
func (rd *Reader) release() {
	if rd.cached != nil {
		rd.cache.release(rd.cached)
		rd.cached = nil
	}
}

// holds reports whether rd holds the size checked bytes at stream offset start of s.
// Blocks only grow, so a longer checked tail holds a shorter one.
func (rd *Reader) holds(s Committed, start, size int64) bool {
	h := rd.held
	return h.size >= size && h.db == s.DB && h.id == s.ID && h.start == start
}

// ReadStored reads the stream bytes of p at stream offset off of s from r as stored,
// with no check, past the trailers between blocks. It reads an os.File on Linux and
// macOS in one preadv per 500 blocks, and other readers in one ReadAt for each block
// that the bytes cross. The bytes must lie in s. Its errors are those of Reader.Read
// for a file that does not fit s. rd keeps the iovec list and the RawConn of its
// vectored reads for its next reads, so later reads of the same file do not allocate
// them again.
func (rd *Reader) ReadStored(r io.ReaderAt, s Committed, p []byte, off int64) error {
	return s.readStored(&rd.vec, r, p, off)
}

// readStored reads as Reader.ReadStored does, through v, or a new vecRead when v is
// nil.
func (s *Committed) readStored(v *vecRead, r io.ReaderAt, p []byte, off int64) error {
	if len(p) > 0 && off/BlockSize != (off+int64(len(p))-1)/BlockSize &&
		s.readVectored(v, r, p, off) {
		return nil
	}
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
// its trailer, or the unfinished last block, and checks it. It reads once more when the
// first read fails.
func (rd *Reader) readChecked(r io.ReaderAt, s Committed, start int64, b []byte) error {
	err := rd.readBlock(r, s, start, b)
	if err == nil {
		return nil
	}
	if err = rd.readBlock(r, s, start, b); err == nil {
		return nil
	}
	err = corruptIfShort(err)
	if errors.Is(err, place.ErrCorrupt) {
		return errors.Wrapf(err, "block at stream offset %d of segment %d of key %d "+
			"fails two reads", start, s.ID, s.Key)
	}
	return err
}

func (rd *Reader) readBlock(r io.ReaderAt, s Committed, start int64, b []byte) error {
	fileOff := s.FileOffset(start)
	if _, err := r.ReadAt(b, fileOff); err != nil {
		return err
	}
	at, data, want := s.place(fileOff), b, s.TailCRC
	switch {
	case s.Bare:
		at, want = s.barePlace(fileOff), s.Checks.Sums[start/BlockSize-s.Checks.From]
	case len(b) > BlockSize:
		data = b[:BlockSize]
		want = binary.LittleEndian.Uint32(b[BlockSize+s.crcOffset():])
	}
	if at.Sum(data) != want {
		return errors.Wrapf(place.ErrCorrupt, "block at file offset %d fails its check",
			fileOff)
	}
	return nil
}
