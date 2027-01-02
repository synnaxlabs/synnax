// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint

import (
	"encoding/binary"
	"io"
	"os"
	"reflect"

	xfs "github.com/synnaxlabs/x/io/fs"
)

// reader reads and checks the bytes of one file of format f. A range whose read or
// check fails gets one second try, and only the second failure decides.
type reader struct {
	f    *format
	file io.ReaderAt
	// whole holds the bytes of the file when they were read before, and nil otherwise.
	// The reader checks them first, and reads only a range that fails again, into them.
	whole []byte
	h     Header
	// sums holds the checksum of each chunk of the body.
	sums []uint32
}

// check returns the header of b, the bytes of file, which is a head of generation id or
// the part of identity id. It checks the header sector, the chunk table and each chunk.
func (f *format) check(file io.ReaderAt, b []byte, id uint64) (Header, error) {
	r := reader{f: f, file: file, whole: b}
	if err := r.header(uint64(len(b)), id); err != nil {
		return Header{}, err
	}
	if _, err := r.read(bodyStart, r.h.chunks); err != nil {
		return Header{}, err
	}
	return r.h, nil
}

// at returns the space for the bytes lo to hi of the file.
func (r *reader) at(lo, hi uint64) []byte {
	if r.whole != nil {
		return r.whole[lo:hi]
	}
	return make([]byte, hi-lo)
}

// load fills b, which at returned, from off of the file, and returns the error of check
// for it. With whole set, it runs check first, and reads only when check fails.
func (r *reader) load(b []byte, off uint64, check func() error) error {
	read := func() error {
		if len(b) > 0 {
			if err := readFullAt(r.file, b, off); err != nil {
				return err
			}
		}
		return check()
	}
	if r.whole != nil {
		return again(check(), read)
	}
	return again(read(), read)
}

// header reads the header sector and the chunk table of the file, which holds size
// bytes and is a head of generation id or the part of identity id.
func (r *reader) header(size, id uint64) error {
	sector := r.at(0, min(size, sectorSize))
	if err := r.load(sector, 0, func() (err error) {
		r.h, err = r.f.decodeSector(sector, size, id)
		return err
	}); err != nil {
		return err
	}
	b := r.at(r.h.chunks, r.h.length)
	if err := r.load(b, r.h.chunks, func() error {
		if r.sum(b, r.h.chunks) != binary.LittleEndian.Uint32(sector[96:]) {
			return r.f.corrupt("chunk table fails its check")
		}
		return nil
	}); err != nil {
		return err
	}
	r.sums = make([]uint32, chunkCount(r.h))
	for i := range r.sums {
		r.sums[i] = binary.LittleEndian.Uint32(b[4*i:])
	}
	return nil
}

// sum returns the checksum of b at off of the file.
func (r *reader) sum(b []byte, off uint64) uint32 {
	return r.f.place(r.h.DB, r.h.Generation, off, formatVersion).Sum(b)
}

// read returns bytes lo to hi of the body. It reads the whole chunks that hold them and
// checks each.
func (r *reader) read(lo, hi uint64) ([]byte, error) {
	if lo >= hi {
		return nil, nil
	}
	first, last := (lo-bodyStart)/chunkSize, (hi-1-bodyStart)/chunkSize
	start, _ := chunkRange(r.h, first)
	_, stop := chunkRange(r.h, last)
	b := r.at(start, stop)
	for i := first; i <= last; i++ {
		clo, chi := chunkRange(r.h, i)
		chunk := b[clo-start : chi-start]
		if err := r.load(chunk, clo, func() error {
			if r.sum(chunk, clo) != r.sums[i] {
				return r.f.corrupt("chunk at %d fails its check", clo)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return b[lo-start : hi-start], nil
}

// openFile opens the file name for reads, and tries a failed open again.
func openFile(fs xfs.FS, name string) (f xfs.File, err error) {
	open := func() (err error) {
		f, err = fs.Open(name, os.O_RDONLY)
		return err
	}
	err = again(open(), open)
	return f, err
}

// bareEOF reports whether err is io.EOF itself, which means that the file ended. A
// joined error carries another failure.
func bareEOF(err error) bool {
	return reflect.ValueOf(io.EOF).Equal(reflect.ValueOf(err))
}

func readFullAt(f io.ReaderAt, b []byte, off uint64) error {
	_, err := f.ReadAt(b, int64(off))
	if err != nil && bareEOF(err) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// again returns nil when err is nil, and else the result of retry. A failed read and a
// failed check each get one second try, and only the second failure decides.
func again(err error, retry func() error) error {
	if err != nil {
		return retry()
	}
	return nil
}
