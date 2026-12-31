// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// clockOpSize and tableEditSize are the sizes of an encoded clockOp and tableEdit.
	clockOpSize   = 30
	tableEditSize = 8
	// maxFuzzStamps is the most stamps of one input.
	maxFuzzStamps = 30_000
)

// clockOp is reps runs of n stamps at step, each with gap after it. A jittered op draws
// the length of each gap from 1 to gap.
type clockOp struct {
	step, gap, jitter uint64
	n, reps           uint16
}

func (o clockOp) append(b []byte) []byte {
	b = binary.LittleEndian.AppendUint64(b, o.step)
	b = binary.LittleEndian.AppendUint64(b, o.gap)
	b = binary.LittleEndian.AppendUint64(b, o.jitter)
	b = binary.LittleEndian.AppendUint16(b, o.n)
	b = binary.LittleEndian.AppendUint16(b, o.reps)
	return append(b, 0, 0)
}

func clockOf(ops ...clockOp) []byte {
	var b []byte
	for _, o := range ops {
		b = o.append(b)
	}
	return b
}

// stampsOf returns the strictly rising stamps that the ops of b name from start, which
// end before a stamp would pass the largest int64.
func stampsOf(start int64, b []byte) []int64 {
	var out []int64
	x := start
	rise := func(d uint64) bool {
		if d > uint64(math.MaxInt64)-uint64(x) {
			return false
		}
		x += int64(d)
		return true
	}
	for ; len(b) >= clockOpSize; b = b[clockOpSize:] {
		step := max(binary.LittleEndian.Uint64(b), 1)
		gap := max(binary.LittleEndian.Uint64(b[8:]), 1)
		jitter := binary.LittleEndian.Uint64(b[16:])
		n := int(binary.LittleEndian.Uint16(b[24:]))%256 + 1
		reps := int(binary.LittleEndian.Uint16(b[26:])) + 1
		r := rand.New(rand.NewPCG(jitter, 1))
		for range reps {
			for i := range n {
				if len(out) == maxFuzzStamps {
					return out
				}
				out = append(out, x)
				if i < n-1 && !rise(step) {
					return out
				}
			}
			d := gap
			if jitter != 0 {
				d = 1 + r.Uint64N(gap)
			}
			if !rise(d) {
				return out
			}
		}
	}
	return out
}

// tableEdit adds delta to a word of 4 bytes of an encoded table: word at of a part.
type tableEdit struct {
	part  uint8
	at    uint16
	delta uint32
}

func (e tableEdit) append(b []byte) []byte {
	b = append(b, e.part, 0)
	b = binary.LittleEndian.AppendUint16(b, e.at)
	return binary.LittleEndian.AppendUint32(b, e.delta)
}

// The parts of a table that a tableEdit names.
const (
	partRaw uint8 = iota
	partEntries
	partFences
	partFooter
	parts
)

// applyEdits adds the delta of each edit of edits to stream, the bytes of a version 2
// segment whose footer is right.
func applyEdits(stream, edits []byte) {
	f := stream[len(stream)-20:]
	entries := int(binary.LittleEndian.Uint32(f[8:]))
	raw := int(binary.LittleEndian.Uint32(f[16:]))
	at := (8*raw + 15) &^ 15
	starts := [parts]int{0, at, at + 16*entries, len(stream) - 20}
	for ; len(edits) >= tableEditSize; edits = edits[tableEditSize:] {
		i := starts[edits[0]%parts] + 4*int(binary.LittleEndian.Uint16(edits[2:]))
		if i+4 > len(stream) {
			continue
		}
		v := binary.LittleEndian.Uint32(stream[i:]) +
			binary.LittleEndian.Uint32(edits[4:])
		binary.LittleEndian.PutUint32(stream[i:], v)
	}
}

// newTable returns the writer of an empty version 2 segment and its file, which closes
// at the end of tb.
func newTable(tb testing.TB) (*segment.Writer, *segment.Handle) {
	tb.Helper()
	budget, err := segment.NewBudget(4, 4, goExec)
	if err != nil {
		tb.Fatal(err)
	}
	h, err := budget.Create(xfs.NewMem(), "9.seg")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := h.Close(); err != nil {
			tb.Error(err)
		}
	})
	w, err := segment.NewWriter(h, clockCfg)
	if err != nil {
		tb.Fatal(err)
	}
	return w, h
}

func committedTable(w *segment.Writer) segment.Committed {
	length, tail := w.Commit()
	return segment.Committed{Config: clockCfg, Length: int64(length), TailCRC: tail}
}

// encodeTable writes stamps as version 2 in two passes, in adds of lengths that r
// draws. It returns false when they do not fit in limit.
func encodeTable(
	tb testing.TB,
	stamps []int64,
	limit int64,
	r *rand.Rand,
) (*segment.Handle, segment.Committed, bool) {
	tb.Helper()
	w, h := newTable(tb)
	e := segment.NewProgressionEncoder(w, limit)
	b := stampBytes(stamps)
	add := func() {
		size := 1 + r.IntN(1+r.IntN(1+len(stamps)))
		for i := 0; i < len(b); i += 8 * size {
			if err := e.Add(b[i:min(i+8*size, len(b))]); err != nil {
				tb.Fatalf("add at stamp %d of %d: %v", i/8, len(stamps), err)
			}
		}
	}
	add()
	fits, err := e.Rewind()
	if err != nil {
		tb.Fatalf("rewind after %d stamps: %v", len(stamps), err)
	}
	if !fits {
		return h, segment.Committed{}, false
	}
	add()
	if err := e.Close(); err != nil {
		tb.Fatalf("close after %d stamps: %v", len(stamps), err)
	}
	return h, committedTable(w), true
}

func fileBytes(tb testing.TB, h *segment.Handle, s segment.Committed) []byte {
	tb.Helper()
	b := make([]byte, s.FileOffset(s.Length))
	if _, err := h.ReadAt(b, 0); err != nil {
		tb.Fatal(err)
	}
	return b
}

// checkTable fails tb when a read or a search of the table s of stamps differs from
// that of the stamps alone.
func checkTable(
	tb testing.TB,
	h *segment.Handle,
	s segment.Committed,
	stamps []int64,
	r *rand.Rand,
) {
	tb.Helper()
	rd := segment.NewReader(nil)
	want := stampBytes(stamps)
	for i := range 8 {
		at, n := 0, len(stamps)
		if i > 0 {
			at = r.IntN(len(stamps) + 1)
			n = r.IntN(len(stamps) - at + 1)
		}
		got := make([]byte, 8*n)
		if err := rd.Stamps(h, s, got, int64(at)); err != nil {
			tb.Fatalf("read of %d stamps at %d: %v", n, at, err)
		}
		if !bytes.Equal(got, want[8*at:8*(at+n)]) {
			tb.Fatalf("read of %d stamps at %d gives other stamps", n, at)
		}
	}
	for range 32 {
		first := r.IntN(len(stamps))
		part := stamps[first : first+1+r.IntN(len(stamps)-first)]
		x := stamps[r.IntN(len(stamps))]
		for _, ts := range []int64{
			x, max(x, math.MinInt64+1) - 1, min(x, math.MaxInt64-1) + 1,
			math.MinInt64, math.MaxInt64, int64(r.Uint64()), part[0], part[len(part)-1],
		} {
			upper, exact := slices.BinarySearch(part, ts)
			lower := upper
			if !exact {
				lower--
			}
			gotLower, gotUpper, err := rd.Search(
				h,
				s,
				ts,
				int64(first),
				int64(len(part)),
			)
			if err != nil {
				tb.Fatalf("search of %d: %v", ts, err)
			}
			if gotLower != int64(lower) || gotUpper != int64(upper) {
				tb.Fatalf(
					"search of %d in %d stamps from %d to %d gives %d and %d, not %d "+
						"and %d",
					ts, len(part), part[0], part[len(part)-1], gotLower, gotUpper,
					lower, upper,
				)
			}
		}
	}
}

// damagedStream returns the stream bytes of the table s in h with edits applied.
func damagedStream(
	tb testing.TB,
	h *segment.Handle,
	s segment.Committed,
	edits []byte,
) []byte {
	tb.Helper()
	stream := make([]byte, s.Length)
	if err := segment.NewReader(nil).Read(h, s, stream, 0); err != nil {
		tb.Fatal(err)
	}
	applyEdits(stream, edits)
	return stream
}

// checkDecoder fails tb when a read or a search of stream, whole blocks written with
// valid trailers, panics, allocates more than the length of stream allows, or returns
// an error that does not wrap place.ErrCorrupt.
func checkDecoder(tb testing.TB, stream []byte, samples int, r *rand.Rand) {
	tb.Helper()
	w, h := newTable(tb)
	if err := w.Write(stream); err != nil {
		tb.Fatal(err)
	}
	s := committedTable(w)
	footer := binary.LittleEndian.Uint32(stream[len(stream)-8:])
	dst := make([]byte, 8*samples)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rd := segment.NewReader(nil)
	check := func(what string, err error) {
		if err != nil && !errors.Is(err, place.ErrCorrupt) {
			tb.Fatalf("%s of a damaged table: %v", what, err)
		}
	}
	for i := range 8 {
		at, n := 0, samples
		if i > 0 {
			at = r.IntN(samples + 1)
			n = r.IntN(samples - at + 1)
		}
		// A read past the sample count of the footer is an error of the caller.
		if uint64(at+n) <= uint64(footer) {
			check("read", rd.Stamps(h, s, dst[:8*n], int64(at)))
		}
		_, _, err := rd.Search(h, s, int64(r.Uint64()), int64(at), int64(n))
		check("search", err)
		x := int64(binary.LittleEndian.Uint64(stream[8*r.IntN(len(stream)/8):]))
		_, _, err = rd.Search(h, s, x, int64(at), int64(n))
		check("search", err)
	}
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > uint64(len(stream))+1<<20 {
		tb.Fatalf("decoder allocates %d bytes for a table of %d", got, len(stream))
	}
}

// checkEncoder fails tb when stamps encoded as version 2 read or search otherwise than
// the stamps alone, take no whole number of blocks, miss or pass limit, or give another
// file for adds of other sizes. It returns the encoded table.
func checkEncoder(
	tb testing.TB,
	stamps []int64,
	limit int64,
	r *rand.Rand,
) (*segment.Handle, segment.Committed) {
	tb.Helper()
	h, s, fits := encodeTable(tb, stamps, math.MaxInt64, r)
	if !fits {
		tb.Fatalf("%d rising stamps do not fit without a limit", len(stamps))
	}
	if s.Length%segment.BlockSize != 0 {
		tb.Fatalf("length %d is no whole number of blocks", s.Length)
	}
	checkTable(tb, h, s, stamps, r)
	file := fileBytes(tb, h, s)
	h2, s2, fits := encodeTable(tb, stamps, limit, r)
	if fits != (s.Length <= limit) {
		tb.Fatalf("%d bytes in a limit of %d fit: %t", s.Length, limit, fits)
	}
	if fits && !bytes.Equal(fileBytes(tb, h2, s2), file) {
		tb.Fatal("adds of other sizes give another file")
	}
	if len(stamps) == 1 {
		return h, s
	}
	flat := slices.Clone(stamps)
	i := 1 + r.IntN(len(flat)-1)
	flat[i] = flat[r.IntN(i)]
	if _, _, fits = encodeTable(tb, flat, math.MaxInt64, r); fits {
		tb.Fatalf("stamps that do not rise at %d fit", i)
	}
	return h, s
}

// addTables adds the starting inputs of FuzzTable to f.
func addTables(f *testing.F) {
	f.Helper()
	regular := clockOf(clockOp{step: 40_000, gap: 40_000, n: 255, reps: 78})
	driver := clockOf(clockOp{step: 40_000, gap: 90_000, jitter: 3, n: 124, reps: 160})
	blocks := clockOf(clockOp{step: 1_000, gap: 9_000, jitter: 5, n: 4, reps: 5_500})
	random := clockOf(clockOp{gap: 1_000, jitter: 9, reps: 20_000})
	mixed := append(slices.Clone(random[:clockOpSize:clockOpSize]), driver...)
	none := []byte(nil)
	f.Add(int64(0), regular, int64(65_536), uint64(1), none)
	f.Add(int64(1_000_000_000), driver, int64(65_536), uint64(2), none)
	f.Add(int64(5), blocks, int64(math.MaxInt64), uint64(3), none)
	f.Add(int64(-5), random, int64(160_000), uint64(4), none)
	f.Add(int64(5), mixed, int64(math.MaxInt64), uint64(5), none)
	f.Add(int64(5), random, int64(3*65_536), uint64(6), none)
	// Stamps that span more than the largest int64.
	f.Add(
		int64(math.MinInt64),
		clockOf(
			clockOp{step: 1, gap: math.MaxInt64, n: 9, reps: 0},
			clockOp{step: 1, gap: 1 << 61, n: 9, reps: 3},
		),
		int64(math.MaxInt64), uint64(7), none,
	)
	// The first entry of the second block of the table, whose position and stamp a
	// fence also holds: each 1 off, and the same for a raw entry's index and a step of
	// zero.
	const second = 4_096 * 4
	for _, e := range []tableEdit{
		{part: partEntries, at: second + 2, delta: 1},
		{part: partEntries, at: second + 2, delta: math.MaxUint32},
		{part: partEntries, at: second + 2, delta: math.MaxUint32 - 5_000},
		{part: partEntries, at: second, delta: 1},
		{part: partEntries, at: second + 3, delta: 1 << 31},
		{part: partEntries, at: second + 3, delta: math.MaxUint32 - 999},
		{part: partFences, at: 3 + 2, delta: 1},
		{part: partFences, at: 3 + 2, delta: math.MaxUint32},
		{part: partFences, at: 3 + 2, delta: 5},
		{part: partFences, at: 3 + 2, delta: 7},
		{part: partFooter, at: 2, delta: 1},
		{part: partFooter, at: 3, delta: math.MaxUint32},
		{part: partFooter, at: 4, delta: 2},
	} {
		f.Add(int64(5), blocks, int64(math.MaxInt64), uint64(8), e.append(nil))
	}
}

// FuzzTable checks that stamps encoded as version 2 read and search as the stamps alone
// do, take whole blocks within the limit, and give the same file for any size of the
// adds. It then damages the table under valid trailers, and checks that the decoder
// returns a result or an error that wraps place.ErrCorrupt.
func FuzzTable(f *testing.F) {
	addTables(f)
	f.Fuzz(func(
		t *testing.T,
		start int64,
		clock []byte,
		limit int64,
		draw uint64,
		edits []byte,
	) {
		stamps := stampsOf(start, clock)
		if len(stamps) == 0 {
			return
		}
		r := rand.New(rand.NewPCG(draw, 2))
		h, s := checkEncoder(t, stamps, limit, r)
		checkDecoder(t, damagedStream(t, h, s, edits), len(stamps), r)
	})
}

var _ = Describe("Progressions (check)", func() {
	It("Should find each stamp of a clock that spans more than the largest int64",
		func() {
			stamps := append(regular(math.MinInt64, 1, 10), regular(1<<61, 1, 10)...)
			r := rand.New(rand.NewPCG(1, 1))
			h, s, fits := encodeTable(GinkgoTB(), stamps, math.MaxInt64, r)
			Expect(fits).To(BeTrue())
			rd := segment.NewReader(nil)
			lower, upper := MustSucceed2(rd.Search(h, s, 1<<60, 0, 20))
			Expect([]int64{lower, upper}).To(Equal([]int64{9, 10}))
		})

	// A fence also holds the position of the first entry of its block. Each entry here
	// is 5 stamps, and the second block of the table starts at entry 4,095.
	DescribeTable(
		"Should refuse a fence whose position is not that of the first entry of its block",
		func(delta uint32) {
			r := rand.New(rand.NewPCG(1, 1))
			stamps := stampsOf(5, clockOf(
				clockOp{step: 1_000, gap: 9_000, n: 4, reps: 4_094},
				clockOp{gap: 777},
				clockOp{step: 1_000, gap: 9_000, n: 4, reps: 9},
			))
			h, s, fits := encodeTable(GinkgoTB(), stamps, math.MaxInt64, r)
			Expect(fits).To(BeTrue())
			edit := tableEdit{part: partFences, at: 3 + 2, delta: delta}
			stream := damagedStream(GinkgoTB(), h, s, edit.append(nil))
			w, damaged := newTable(GinkgoTB())
			Expect(w.Write(stream)).To(Succeed())
			got := make([]byte, 8*len(stamps))
			Expect(segment.NewReader(nil).Stamps(damaged, committedTable(w), got, 0)).
				To(MatchError(place.ErrCorrupt))
		},
		Entry("past the end of the entry", uint32(3)),
		Entry("before a raw entry", uint32(math.MaxUint32)),
	)
})
