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

	"github.com/synnaxlabs/cesium/internal/pack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	// slotSize is the size of an entry of the table of a version 5 segment: the stream
	// offset of a packed block (uint32), its method (uint8), the width of its indexes
	// (uint8), and its count (uint16). The last entry holds only the end of the blocks.
	slotSize = 8
	// packedFooterSize is the size of the footer after the table: the raw length.
	packedFooterSize = 8
	// tailSize is the size of the end of the stream that a reader reads first.
	tailSize = 4_096
	// windowSlots is the number of entries that one read of the rest of the table
	// serves. It also reads the entry after them, which ends the last of their blocks.
	windowSlots = 512
)

// packedDensity returns the number of bytes of a sample of the data type code dataType,
// or false when version 5 cannot hold its samples.
func packedDensity(dataType uint8) (int, bool) {
	d := int(telem.DataTypeCode(dataType).DataType().Density())
	return d, d == 1 || d == 2 || d == 4 || d == 8
}

// Packable reports whether version 5 can hold samples of the data type code dataType.
func Packable(dataType uint8) bool {
	_, ok := packedDensity(dataType)
	return ok
}

// MaxPackedSize returns the most stream bytes that raw bytes of samples take in version
// 5: those of blocks that packing does not shrink.
func MaxPackedSize(raw int64) int64 { return packedSize(raw, raw) }

// slotCount returns the number of entries of the table for raw bytes of samples.
func slotCount(raw int64) int64 { return (raw+BlockSize-1)/BlockSize + 1 }

// packedSize returns the stream length of a version 5 segment whose packed blocks take
// blocks bytes and hold raw bytes of samples.
func packedSize(blocks, raw int64) int64 {
	end := blocks + slotCount(raw)*slotSize + packedFooterSize
	return (end + BlockSize - 1) / BlockSize * BlockSize
}

// Packer writes a sealed segment as version 5, through the writer of a new segment. Its
// stream is the packed blocks, zeros, a table with an entry for each block, and a
// footer, which ends the last block. A Packer is not safe for concurrent use.
type Packer struct {
	w       *Writer
	limit   int64
	density int
	enc     pack.Encoder
	// clock is true for the stamps of a clock. refused is then true once a stamp does
	// not rise past last, the one before it.
	clock, refused bool
	last           int64
	// blocks is the length of the packed blocks that the packer wrote, and raw the
	// number of their sample bytes.
	blocks, raw int64
	// in holds the sample bytes of the next block, and out a packed block.
	in, out []byte
	table   []byte
}

// NewPacker returns a packer that writes through w, which must hold no bytes yet. The
// packer fits only while the result takes at most limit stream bytes. It returns an
// error that wraps validate.ErrValidation when a sample of w does not take 1, 2, 4, or
// 8 bytes.
func NewPacker(w *Writer, limit int64) (*Packer, error) {
	d, ok := packedDensity(w.cfg.DataType)
	v := validate.New()
	v.Ternaryf("data_type", !ok, "a packed segment cannot hold data type %d",
		w.cfg.DataType)
	if err := v.Error(); err != nil {
		return nil, err
	}
	return &Packer{
		w:       w,
		limit:   limit,
		density: d,
		in:      make([]byte, 0, BlockSize),
	}, nil
}

// NewClockPacker returns a packer as NewPacker does, for the stamps of a clock. It also
// stops fitting at a stamp that does not rise past the one before it, as the search in
// a packed clock needs stamps that rise.
func NewClockPacker(w *Writer, limit int64) (*Packer, error) {
	p, err := NewPacker(w, limit)
	if err != nil {
		return nil, err
	}
	p.clock = true
	return p, nil
}

// Fits reports whether the result still fits.
func (p *Packer) Fits() bool {
	return !p.refused && packedSize(p.blocks, p.raw) <= p.limit
}

// Add adds the sample bytes in b. Once the packer does not fit, later calls do nothing.
func (p *Packer) Add(b []byte) error {
	for len(b) > 0 && p.Fits() {
		n := min(BlockSize-len(p.in), len(b))
		p.in, b = append(p.in, b[:n]...), b[n:]
		if len(p.in) == BlockSize {
			if err := p.flush(); err != nil {
				return err
			}
		}
	}
	return nil
}

// flush packs and writes the block in p.in.
func (p *Packer) flush() error {
	if len(p.in)%p.density != 0 {
		return errors.Newf("%d bytes hold no whole number of samples of %d bytes",
			len(p.in), p.density)
	}
	if p.clock && !p.rises() {
		p.refused = true
		return nil
	}
	var h pack.Header
	p.out, h = p.enc.Encode(p.out[:0], p.in, p.density)
	p.appendSlot(h)
	p.blocks += int64(len(p.out))
	p.raw += int64(len(p.in))
	p.in = p.in[:0]
	return p.w.Write(p.out)
}

// rises reports whether each stamp in p.in rises past the one before it, and sets last.
func (p *Packer) rises() bool {
	for i := 0; i < len(p.in); i += StampSize {
		x := int64(binary.LittleEndian.Uint64(p.in[i:]))
		if (p.raw > 0 || i > 0) && x <= p.last {
			return false
		}
		p.last = x
	}
	return true
}

// appendSlot appends an entry at the end of the stream.
func (p *Packer) appendSlot(h pack.Header) {
	p.table = binary.LittleEndian.AppendUint32(p.table, uint32(p.blocks))
	p.table = append(p.table, byte(h.Method), h.Width)
	p.table = binary.LittleEndian.AppendUint16(p.table, h.Count)
}

// Close writes the last block, zeros, the table, and the footer, and returns whether
// the result fits. A result that does not fit is no segment, so the caller drops it.
func (p *Packer) Close() (bool, error) {
	if len(p.in) > 0 && p.Fits() {
		if err := p.flush(); err != nil {
			return false, err
		}
	}
	if !p.Fits() || p.raw == 0 {
		return false, nil
	}
	p.appendSlot(pack.Header{})
	pad := packedSize(p.blocks, p.raw) - p.blocks - int64(len(p.table)) -
		packedFooterSize
	p.out = append(p.out[:0], zeroBlock[:pad]...)
	p.out = append(p.out, p.table...)
	p.out = binary.LittleEndian.AppendUint64(p.out, uint64(p.raw))
	if err := p.w.Write(p.out); err != nil {
		return false, err
	}
	return true, nil
}

// packed is the table of a version 5 segment, and the space to unpack its blocks.
type packed struct {
	db, id uint64
	// checked is true when the reader checked what the fields below hold.
	checked bool
	density int
	// raw is the raw length, slots the number of entries, and at the stream offset of
	// the first.
	raw, slots, at int64
	// tail holds the end of the stream, and window the entries from entry from on.
	tail   [tailSize]byte
	window [(windowSlots + 1) * slotSize]byte
	from   int64
	// in holds the packed block with index held, or none when held is negative. A read
	// that crosses a trailer lands in it too.
	in   [BlockSize + fixedTrailer + pack.Spare]byte
	held int64
	dec  pack.Decoder
}

// slot is an entry of the table: where the packed block lies in the stream, and what it
// holds.
type slot struct {
	pack.Header
	from, end int64
	samples   int
}

// UseChecks sets whether the next reads of version 5 segments check each block. A new
// reader checks them.
func (rd *Reader) UseChecks(use bool) { rd.checksOff = !use }

// readPacked reads the stream bytes of p at stream offset off of s, checked or as
// stored.
func (rd *Reader) readPacked(r io.ReaderAt, s Committed, p []byte, off int64) error {
	if rd.checksOff {
		return rd.ReadStored(r, s, p, off)
	}
	return rd.Read(r, s, p, off)
}

// loadPacked makes rd hold the footer and the last entries of the version 5 segment s.
func (rd *Reader) loadPacked(r io.ReaderAt, s Committed) error {
	if rd.packed == nil {
		rd.packed = &packed{}
	}
	t := rd.packed
	if t.id == s.ID && t.db == s.DB && t.id != 0 && (t.checked || rd.checksOff) {
		// The reads that follow without checks can put unchecked bytes in t.
		t.checked = !rd.checksOff
		return nil
	}
	t.id, t.held, t.from = 0, -1, -1
	var ok bool
	if t.density, ok = packedDensity(s.DataType); !ok {
		return rd.corrupt(s, "it cannot hold data type %d", s.DataType)
	}
	if s.Length < BlockSize || s.Length%BlockSize != 0 {
		return rd.corrupt(s, "length %d is no whole number of blocks", s.Length)
	}
	if err := rd.readPacked(r, s, t.tail[:], s.Length-tailSize); err != nil {
		return err
	}
	raw := binary.LittleEndian.Uint64(t.tail[tailSize-packedFooterSize:])
	if raw == 0 || raw > maxLength || raw%uint64(t.density) != 0 {
		return rd.corrupt(s, "raw length %d", raw)
	}
	t.raw, t.slots = int64(raw), slotCount(int64(raw))
	t.at = s.Length - packedFooterSize - t.slots*slotSize
	if t.at < 0 {
		return rd.corrupt(s, "raw length %d does not fit length %d", raw, s.Length)
	}
	n := min(t.slots, (tailSize-packedFooterSize)/slotSize)
	last := t.tail[tailSize-packedFooterSize-n*slotSize : tailSize-packedFooterSize]
	if err := rd.checkSlots(s, last, t.slots-n); err != nil {
		return err
	}
	t.db, t.id, t.checked = s.DB, s.ID, !rd.checksOff
	return nil
}

// checkSlots checks that the blocks of the entries in b, which start at entry k, follow
// one another and end before the table.
func (rd *Reader) checkSlots(s Committed, b []byte, k int64) error {
	from := int64(binary.LittleEndian.Uint32(b))
	for b = b[slotSize:]; len(b) > 0; b, k = b[slotSize:], k+1 {
		end := int64(binary.LittleEndian.Uint32(b))
		if end <= from || end > from+BlockSize || end > rd.packed.at {
			return rd.corrupt(s, "block %d lies from %d to %d", k, from, end)
		}
		from = end
	}
	return nil
}

// slotBytes returns the entries from entry k on that rd holds, at least two of them: in
// the end of the stream, or in the window, which it reads first when k is not in it.
func (rd *Reader) slotBytes(r io.ReaderAt, s Committed, k int64) ([]byte, error) {
	t := rd.packed
	if at := tailSize - packedFooterSize - (t.slots-k)*slotSize; at >= 0 {
		return t.tail[at:], nil
	}
	if from := k - k%windowSlots; from != t.from {
		t.from = -1
		p := t.window[:min(windowSlots+1, t.slots-from)*slotSize]
		if err := rd.readPacked(r, s, p, t.at+from*slotSize); err != nil {
			return nil, err
		}
		if err := rd.checkSlots(s, p, from); err != nil {
			return nil, err
		}
		t.from = from
	}
	return t.window[(k-t.from)*slotSize:], nil
}

// slotAt returns the entry of block k, which must be a block of the segment s that rd
// holds the table of.
func (rd *Reader) slotAt(r io.ReaderAt, s Committed, k int64) (slot, error) {
	b, err := rd.slotBytes(r, s, k)
	if err != nil {
		return slot{}, err
	}
	t := rd.packed
	e := slot{
		from:    int64(binary.LittleEndian.Uint32(b)),
		end:     int64(binary.LittleEndian.Uint32(b[slotSize:])),
		samples: int(min(BlockSize, t.raw-k*BlockSize)) / t.density,
	}
	e.Method, e.Width = pack.Method(b[4]), b[5]
	e.Count = binary.LittleEndian.Uint16(b[6:])
	if e.Method == pack.Raw && e.end-e.from != int64(e.samples*t.density) {
		return slot{}, rd.corrupt(s, "raw block %d of %d samples lies from %d to %d",
			k, e.samples, e.from, e.end)
	}
	return e, nil
}

// packedBlock returns the packed block k of s, whose entry is e, in memory that the
// next call can reuse.
func (rd *Reader) packedBlock(
	r io.ReaderAt,
	s Committed,
	k int64,
	e slot,
) (pack.Block, error) {
	t, size := rd.packed, int(e.end-e.from)
	b := pack.Block{
		Header:  e.Header,
		Density: t.density,
		Samples: e.samples,
		Bytes:   t.in[:size+pack.Spare],
	}
	if t.held == k {
		return b, nil
	}
	t.held = -1
	if !rd.checksOff {
		if err := rd.Read(r, s, t.in[:size], e.from); err != nil {
			return pack.Block{}, err
		}
	} else {
		// One read takes the trailer that the block crosses too.
		at, end := s.FileOffset(e.from), s.FileOffset(e.end-1)+1
		if _, err := r.ReadAt(t.in[:end-at], at); err != nil {
			return pack.Block{}, s.ReadError(err, e.from)
		}
		if end-at > int64(size) {
			cut := BlockSize - e.from%BlockSize
			copy(t.in[cut:size], t.in[cut+fixedTrailer:])
		}
	}
	t.held = k
	return b, nil
}

// Unpack reads the sample bytes from raw offset off of the version 5 segment s in r
// into dst. Both must cover whole samples. It reads the footer and the last entries of
// the table first when rd does not hold them, then the packed blocks of the range. It
// checks each block as Reader.Read does, unless UseChecks turned the checks off. A
// table or a packed block that does not make sense, or a read past the samples, returns
// an error that wraps place.ErrCorrupt.
func (rd *Reader) Unpack(r io.ReaderAt, s Committed, dst []byte, off int64) error {
	if err := rd.loadPacked(r, s); err != nil {
		return err
	}
	t := rd.packed
	if d := int64(t.density); off < 0 || off%d != 0 || int64(len(dst))%d != 0 {
		return errors.Newf("read of %d bytes at offset %d of a version 5 segment "+
			"holds no whole samples of %d bytes", len(dst), off, d)
	}
	if off+int64(len(dst)) > t.raw {
		return rd.corrupt(s, "read of %d bytes at offset %d of %d", len(dst), off,
			t.raw)
	}
	for len(dst) > 0 {
		k, skip := off/BlockSize, int(off%BlockSize)
		e, err := rd.slotAt(r, s, k)
		if err != nil {
			return err
		}
		n := min(e.samples*t.density-skip, len(dst))
		if e.Method == pack.Raw {
			err = rd.readPacked(r, s, dst[:n], e.from+int64(skip))
		} else {
			err = rd.unpackBlock(r, s, dst[:n], k, e, skip/t.density)
		}
		if err != nil {
			return err
		}
		dst, off = dst[n:], off+int64(n)
	}
	return nil
}

// unpackBlock fills dst with the samples of block k of s from sample from.
func (rd *Reader) unpackBlock(
	r io.ReaderAt,
	s Committed,
	dst []byte,
	k int64,
	e slot,
	from int,
) error {
	b, err := rd.packedBlock(r, s, k, e)
	if err == nil {
		err = rd.packed.dec.Decode(dst, b, from)
	}
	if err != nil {
		// Wrapf allocates its arguments also for a nil error.
		return errors.Wrapf(err, "block %d of version 5 segment %d of key %d", k, s.ID,
			s.Key)
	}
	return nil
}

// positionPacked is position for the version 5 clock segment s, among its n stamps from
// position first. It reads the first stamp of a few blocks, then one block.
func (rd *Reader) positionPacked(
	r io.ReaderAt,
	s Committed,
	ts, first, n int64,
) (int64, bool, error) {
	if err := rd.loadPacked(r, s); err != nil {
		return 0, false, err
	}
	if n <= 0 || first < 0 || (first+n)*StampSize > rd.packed.raw {
		return 0, false, rd.corrupt(s, "search of %d stamps from stamp %d of %d",
			n, first, rd.packed.raw/StampSize)
	}
	const perBlock = BlockSize / StampSize
	// Find the last block whose first stamp is not after ts.
	lo, hi := first/perBlock, (first+n-1)/perBlock
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		x, err := rd.firstStamp(r, s, mid)
		if err != nil {
			return 0, false, err
		}
		if x <= ts {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	e, err := rd.slotAt(r, s, lo)
	if err != nil {
		return 0, false, err
	}
	b, err := rd.packedBlock(r, s, lo, e)
	if err != nil {
		return 0, false, err
	}
	i, err := b.Search(ts)
	if err != nil {
		return 0, false, errors.Wrapf(err, "block %d of version 5 segment %d of key %d",
			lo, s.ID, s.Key)
	}
	exact := false
	if i < e.samples {
		at := rd.word[:StampSize]
		if err = rd.unpackBlock(r, s, at, lo, e, i); err != nil {
			return 0, false, err
		}
		exact = int64(binary.LittleEndian.Uint64(at)) == ts
	}
	return lo*perBlock + int64(i), exact, nil
}

// firstStamp returns the first stamp of block k of the clock segment s. A block of
// steps starts with it, as a raw block does, and rising stamps pack no other way.
func (rd *Reader) firstStamp(r io.ReaderAt, s Committed, k int64) (int64, error) {
	e, err := rd.slotAt(r, s, k)
	if err != nil {
		return 0, err
	}
	if (e.Method != pack.Raw && e.Method != pack.Steps) || e.end-e.from < StampSize {
		return 0, rd.corrupt(s, "block %d of a clock has method %d", k, e.Method)
	}
	b := rd.word[:StampSize]
	if err = rd.readPacked(r, s, b, e.from); err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b)), nil
}
