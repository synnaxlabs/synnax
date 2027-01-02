// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert_test

import (
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/convert"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// record is an old pointer to samples from up to from+n of its file.
type record struct {
	start, end telem.TimeStamp
	from, n    int
}

// tornRoot is a root of an index and a data key. Each data sample holds the stamp that
// its writer gave it, so a sample at another stamp shows.
type tornRoot struct {
	index, data []record
	// stamps and values are the samples of the two keys.
	stamps, values []telem.TimeStamp
	// indexRolls and dataRolls are the positions of the first sample in each file of a
	// key after its first one.
	indexRolls, dataRolls []int
	// text is true for string samples.
	text bool
	// unsteady names the old file whose reads never agree, or is empty for none.
	unsteady string
}

// every returns the stamps from first to last, 10 ns apart.
func every(first, last telem.TimeStamp) []telem.TimeStamp {
	var ts []telem.TimeStamp
	for t := first; t <= last; t += 10 {
		ts = append(ts, t)
	}
	return ts
}

// after returns r after n samples of each key, 10 ns apart, so that record at of key
// moves to position at+n of its index.domain. Each of those samples of key has its own
// record, and the other key has one for all. A start of 0 and an end of 1 stay.
func (r tornRoot) after(n, key int) tornRoot {
	if n == 0 {
		return r
	}
	by := telem.TimeStamp(10 * n)
	move := func(recs []record, split bool) []record {
		moved := []record{{start: 10, end: by + 1, n: n}}
		if split {
			moved = moved[:0]
			for i := range n {
				t := telem.TimeStamp(10 * (i + 1))
				moved = append(moved, record{start: t - 9, end: t + 1, from: i, n: 1})
			}
		}
		for _, x := range recs {
			if x.start != 0 {
				x.start += by
			}
			if x.end > 1 {
				x.end += by
			}
			x.from += n
			moved = append(moved, x)
		}
		return moved
	}
	later := func(ts []telem.TimeStamp) []telem.TimeStamp {
		moved := every(10, by)
		for _, t := range ts {
			moved = append(moved, t+by)
		}
		return moved
	}
	r.index, r.data = move(r.index, key == 1), move(r.data, key == 2)
	r.stamps, r.values = later(r.stamps), later(r.values)
	roll := func(at []int) []int {
		moved := slices.Clone(at)
		for i := range moved {
			moved[i] += n
		}
		return moved
	}
	r.indexRolls, r.dataRolls = roll(r.indexRolls), roll(r.dataRolls)
	return r
}

// torn returns r with record at of key split by a sector edge after tear of its bytes,
// and the number of samples that come before those of r.
func (r tornRoot) torn(key, at, tear int) (tornRoot, int) {
	n := 0
	for (at+n)*26%512 != 512-tear {
		n++
	}
	return r.after(n, key), n
}

// encode returns the samples ts of a file and the offset of each, with the end last.
func encode(ts []telem.TimeStamp, text bool) (b []byte, offs []int) {
	for _, t := range ts {
		offs = append(offs, len(b))
		if text {
			s := strconv.FormatInt(int64(t), 10) + strings.Repeat("x", int(t/10%3))
			b = append(b, strs(s)...)
		} else {
			b = append(b, stamps(t)...)
		}
	}
	return b, append(offs, len(b))
}

// write writes the samples ts of key, with a new file from each position of rolls on,
// and the records recs of them. It returns the offset of each sample from the start of
// the first file.
func (r tornRoot) write(
	root oldRoot,
	key uint32,
	ts []telem.TimeStamp,
	rolls []int,
	text bool,
	recs []record,
) []int {
	GinkgoHelper()
	b, offs := encode(ts, text)
	starts := append([]int{0}, rolls...)
	for i, from := range starts {
		to := len(ts)
		if i < len(rolls) {
			to = rolls[i]
		}
		root.file(key, uint16(i+1), b[offs[from]:offs[to]])
	}
	ptrs := make([]old, 0, len(recs))
	for _, x := range recs {
		end := x.from + x.n
		// A record past the end of its file claims 8 bytes for each sample there.
		size := offs[min(end, len(ts))] + 8*max(end-len(ts), 0) - offs[x.from]
		file := len(starts)
		for starts[file-1] > x.from {
			file--
		}
		off := offs[x.from] - offs[starts[file-1]]
		ptrs = append(
			ptrs,
			old{x.start, x.end, uint16(file), uint32(off), uint32(size)},
		)
	}
	root.pointers(key, ptrs...)
	return offs
}

// root writes r to a new file system, and returns it with the offset of each data
// sample.
func (r tornRoot) root() (xfs.FS, []int) {
	GinkgoHelper()
	fs := xfs.NewMem()
	root := oldRoot{fs: fs}
	root.channel(idx(1))
	r.write(root, 1, r.stamps, r.indexRolls, false, r.index)
	dt := telem.Int64T
	if r.text {
		dt = telem.StringT
	}
	root.channel(data(dt))
	return fs, r.write(root, 2, r.values, r.dataRolls, r.text, r.data)
}

// overlap is a root where a user deleted 50 to 70 and wrote it again with one sample.
var overlap = tornRoot{
	index:  []record{{10, 50, 0, 4}, {50, 80, 10, 1}, {80, 101, 7, 3}},
	data:   []record{{10, 101, 0, 10}, {50, 80, 10, 1}},
	stamps: append(every(10, 100), 55),
	values: append(every(10, 100), 55),
}

// tornFirst returns r with the first record of key split by a sector edge after tear of
// its bytes.
func tornFirst(r tornRoot, key, tear int) tornRoot {
	moved, _ := r.torn(key, 0, tear)
	return moved
}

// readFailing converts r with read at of the index file failing, and counts the reads
// of that file in reads.
func (r tornRoot) readFailing(at int, reads *int) error {
	GinkgoHelper()
	fs, _ := r.root()
	_, err := convert.Read(convert.Config{
		FS:       failFS{FS: fs, name: "1/1.domain", at: at, reads: reads},
		Codec:    codec,
		Pointers: pointers,
	})
	return err
}

// convert converts r, and returns the position of each data sample that it keeps, in
// the order of the data file. It fails when a sample is not at its own stamp, and when
// one of a record goes and no log line names its key.
func (r tornRoot) convert() []int {
	GinkgoHelper()
	kept, _ := r.convertLogs()
	return kept
}

// convertLogs is convert, and also returns the warnings of the conversion.
func (r tornRoot) convertLogs() ([]int, *observer.ObservedLogs) {
	GinkgoHelper()
	fs, doffs := r.root()
	ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
	readFS := fs
	if r.unsteady != "" {
		readFS = unsteadyFS{FS: fs, name: r.unsteady}
	}
	s := MustSucceed(convert.Read(convert.Config{
		Instrumentation: ins,
		FS:              readFS,
		Codec:           codec,
		Pointers:        pointers,
	})).Snapshot
	var (
		// base holds the sample of the index file at position 0 of each alignment
		// number.
		base = make(map[uint32]int)
		kept []int
	)
	for _, ch := range s.Channels {
		for seg := range ch.All() {
			file := int(seg.File)
			for _, p := range seg.Pointers.All() {
				num, pos := p.Alignment.DomainIndex(), int(p.Alignment.SampleIndex())
				off := int(p.Offset)
				if ch.Key == 1 {
					if base[num] = off/8 - pos; file > 1 {
						base[num] += r.indexRolls[file-2]
					}
					continue
				}
				if file > 1 {
					off += doffs[r.dataRolls[file-2]]
				}
				from := MustBeOK(slices.BinarySearch(doffs, off))
				Expect(base).To(HaveKey(num))
				for i := range int(p.Samples) {
					Expect(r.values[from+i]).To(
						Equal(r.stamps[base[num]+pos+i]),
						"sample %d of %+v",
						from+i,
						p,
					)
					kept = append(kept, from+i)
				}
			}
		}
	}
	r.expectLogged(logs, kept)
	return kept, logs
}

// expectLogged fails when a data sample of r is not in kept and no log line names its
// key. A cut of stamps has one line for the index, which names the keys it times.
func (r tornRoot) expectLogged(logs *observer.ObservedLogs, kept []int) {
	GinkgoHelper()
	warned := logs.FilterField(zap.Uint32("key", 2)).Len() > 0 ||
		logs.FilterField(zap.Uint32s("keys", []uint32{2})).Len() > 0
	for _, x := range r.data {
		for i := x.from; i < min(x.from+x.n, len(r.values)); i++ {
			Expect(warned || slices.Contains(kept, i)).To(
				BeTrue(),
				"sample %d went with no log line",
				i,
			)
		}
	}
}

// upTo returns the positions from up to to.
func upTo(from, to int) []int {
	var at []int
	for i := from; i < to; i++ {
		at = append(at, i)
	}
	return at
}

var _ = Describe("Torn records", func() {
	// keeps asserts which samples of r stay, for fixed and variable-type data.
	keeps := func(r tornRoot, kept []int) {
		GinkgoHelper()
		for _, r.text = range []bool{false, true} {
			Expect(r.convert()).To(Equal(kept), "text %t", r.text)
		}
	}
	// keepsTorn asserts which samples of r stay when a sector edge splits record at of
	// key, for each of tears.
	keepsTorn := func(key, at int, tears []int, r tornRoot, kept []int) {
		GinkgoHelper()
		for _, tear := range tears {
			for _, r.text = range []bool{false, true} {
				moved, n := r.torn(key, at, tear)
				want := upTo(0, n)
				for _, i := range kept {
					want = append(want, i+n)
				}
				Expect(
					moved.convert(),
				).To(Equal(want), "tear %d, text %t", tear, r.text)
			}
		}
	}
	var (
		inStart = []int{2, 4, 6, 8}
		between = []int{10, 12, 14, 16, 18, 20}
		inSize  = []int{22, 24}
		anyTear = slices.Concat(inStart, between, inSize)
		whole   = []record{{10, 81, 0, 8}}
		// holed is an index that lacks the stamps 30 and 40.
		holed       = []record{{10, 21, 0, 2}, {50, 61, 2, 2}}
		holedStamps = []telem.TimeStamp{10, 20, 50, 60}
	)

	It("Should keep a healthy record that a sector edge splits, which a delete ended "+
		"where the index holds nothing", func() {
		// The delete of 50 to 80 took the whole index record of those stamps.
		keepsTorn(2, 0, slices.Concat(inStart, between), tornRoot{
			index:  []record{{5, 41, 0, 4}, {80, 101, 7, 3}},
			data:   []record{{5, 50, 0, 4}, {80, 101, 7, 3}},
			stamps: every(10, 100),
			values: every(10, 100),
		}, []int{0, 1, 2, 3, 7, 8, 9})
	})

	It(
		"Should keep every sample of a healthy record that a sector edge splits",
		func() {
			keepsTorn(2, 1, anyTear, tornRoot{
				index:  whole,
				data:   []record{{10, 41, 0, 4}, {41, 61, 4, 2}, {61, 81, 6, 2}},
				stamps: every(10, 80),
				values: every(10, 80),
			}, upTo(0, 8))
			keepsTorn(1, 1, anyTear, tornRoot{
				index:  []record{{10, 41, 0, 4}, {41, 61, 4, 2}, {61, 81, 6, 2}},
				data:   whole,
				stamps: every(10, 80),
				values: every(10, 80),
			}, upTo(0, 8))
		},
	)

	It("Should keep every healthy sample beside an index record with a start of zero "+
		"whose file is lost", func() {
		keepsTorn(1, 0, []int{22}, tornRoot{
			index:  []record{{0, 61, 1, 6}},
			stamps: every(16, 16),
			values: every(16, 16),
		}, nil)
	})

	DescribeTable(
		"Should count the samples of a data record that a sector edge splits "+
			"in its start from its end",
		func(r tornRoot, kept []int) {
			keepsTorn(2, 0, inStart, r, kept)
		},
		Entry("a start from before a delete", tornRoot{
			index:  whole,
			data:   []record{{10, 51, 2, 3}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(2, 5)),
		Entry("a start from after a delete", tornRoot{
			index:  whole,
			data:   []record{{30, 51, 0, 5}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 5)),
		Entry("a start past its end", tornRoot{
			index:  whole,
			data:   []record{{70, 51, 0, 5}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 5)),
		Entry("an end on a stamp, with a stamp at its start", tornRoot{
			index:  whole,
			data:   []record{{10, 40, 0, 3}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 3)),
		Entry("no stamp in front of its last ones", tornRoot{
			index:  holed,
			data:   []record{{10, 61, 0, 6}},
			stamps: holedStamps,
			values: every(10, 60),
		}, upTo(4, 6)),
	)

	DescribeTable(
		"Should count the samples of a data record that a sector edge splits "+
			"in its size by its time range",
		func(r tornRoot, kept []int) {
			keepsTorn(2, 0, inSize, r, kept)
		},
		Entry("a size that is too small", tornRoot{
			index:  whole,
			data:   []record{{10, 31, 0, 1}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 3)),
		Entry("a size that is too large", tornRoot{
			index:  whole,
			data:   []record{{10, 31, 0, 7}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 3)),
		Entry("a size of zero", tornRoot{
			index:  whole,
			data:   []record{{10, 31, 0, 0}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 3)),
		Entry("a size past its file", tornRoot{
			index:  whole,
			data:   []record{{10, 81, 0, 20}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 8)),
		Entry("a hole in the index", tornRoot{
			index:  holed,
			data:   []record{{10, 61, 0, 6}},
			stamps: holedStamps,
			values: every(10, 60),
		}, upTo(0, 2)),
	)

	DescribeTable(
		"Should keep a data record that a sector edge splits between its "+
			"times and its size only when nothing shows two records in one",
		func(
			at int,
			r tornRoot,
			kept []int,
		) {
			keepsTorn(2, at, between, r, kept)
		},
		Entry("as many stamps as samples", 0, tornRoot{
			index:  whole,
			data:   []record{{10, 31, 0, 3}, {31, 81, 3, 5}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 8)),
		Entry("as many unused samples before it as stamps, which a delete left", 0,
			tornRoot{
				index:  whole,
				data:   []record{{40, 61, 3, 3}},
				stamps: every(10, 80),
				values: every(10, 80),
			}, upTo(3, 6)),
		Entry("the times of one record and the samples of another", 1, tornRoot{
			index:  []record{{10, 121, 0, 12}},
			data:   []record{{10, 31, 0, 3}, {40, 61, 9, 3}},
			stamps: every(10, 120),
			values: every(10, 120),
		}, upTo(0, 3)),
		// The file before is not full, so it took the samples from 70 to 90 later.
		Entry("the first of its file, with as many unused samples in the file before "+
			"and unused stamps after it as it holds, which a delete left", 1, tornRoot{
			index:     []record{{10, 121, 0, 12}},
			data:      []record{{10, 31, 0, 3}, {40, 61, 6, 3}},
			stamps:    every(10, 120),
			values:    slices.Concat(every(10, 30), every(70, 90), every(40, 60)),
			dataRolls: []int{6},
		}, []int{0, 1, 2, 6, 7, 8}),
		Entry("as many unused samples and stamps around it as it holds, which deletes "+
			"left, after a roll of the index", 1, tornRoot{
			index:      []record{{10, 41, 0, 4}, {41, 81, 4, 4}},
			data:       []record{{10, 21, 0, 2}, {50, 61, 4, 2}},
			stamps:     every(10, 80),
			values:     every(10, 80),
			indexRolls: []int{4},
		}, []int{0, 1, 4, 5}),
		Entry("the samples of one record and the times of one that came later", 1,
			tornRoot{
				index: []record{
					{10, 31, 0, 3},
					{40, 51, 9, 2},
					{60, 71, 3, 2},
					{80, 121, 5, 4},
				},
				data:   []record{{10, 31, 0, 3}, {40, 51, 3, 2}, {80, 121, 5, 4}},
				stamps: append(every(10, 30), 60, 70, 80, 90, 100, 120, 40, 50),
				values: append(every(10, 30), 60, 70, 80, 90, 100, 120, 40, 50),
			}, []int{0, 1, 2, 5, 6, 7, 8}),
		Entry("unused stamps after it, whose samples were never written", 1, tornRoot{
			index:  []record{{10, 121, 0, 12}},
			data:   []record{{10, 31, 0, 3}, {70, 91, 3, 3}},
			stamps: every(10, 120),
			values: append(every(10, 30), every(70, 90)...),
		}, upTo(0, 6)),
		Entry("fewer samples than stamps in the last record", 1, tornRoot{
			index:  whole,
			data:   []record{{10, 31, 0, 3}, {31, 81, 3, 2}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 5)),
		Entry("one sample fewer than stamps in the last record, which a writer was "+
			"making longer", 1, tornRoot{
			index:  whole,
			data:   []record{{10, 31, 0, 3}, {31, 81, 3, 4}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 7)),
		Entry("one sample fewer than stamps in the last record, which a writer was "+
			"making longer, after the samples that a delete took from the record "+
			"before it", 1, tornRoot{
			index:  whole,
			data:   []record{{10, 21, 0, 2}, {31, 81, 3, 4}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 2)),
		Entry("fewer samples than stamps in the last record, after unused samples", 1,
			tornRoot{
				index:  whole,
				data:   []record{{10, 31, 0, 3}, {31, 81, 6, 2}},
				stamps: every(10, 80),
				values: every(10, 80),
			}, upTo(0, 3)),
		Entry("fewer samples than stamps in the last record, the first of its file, "+
			"after unused samples in the file before", 1, tornRoot{
			index:     whole,
			data:      []record{{10, 31, 0, 3}, {40, 81, 6, 2}},
			stamps:    every(10, 80),
			values:    slices.Concat(every(10, 30), every(60, 80), every(40, 50)),
			dataRolls: []int{6},
		}, []int{0, 1, 2, 6, 7}),
		Entry("the times of one record and the samples of another, after unused "+
			"samples in the file before", 1, tornRoot{
			index:     []record{{10, 121, 0, 12}},
			data:      []record{{10, 31, 0, 3}, {31, 61, 6, 3}},
			stamps:    every(10, 120),
			values:    every(10, 120),
			dataRolls: []int{6},
		}, upTo(0, 3)),
		Entry("the times of one record and the samples of another, after a file that "+
			"no record holds", 1, tornRoot{
			index:     []record{{10, 121, 0, 12}},
			data:      []record{{10, 31, 0, 3}, {31, 61, 6, 3}},
			stamps:    every(10, 120),
			values:    every(10, 120),
			dataRolls: []int{3, 6},
		}, upTo(0, 3)),
		Entry("fewer samples than stamps in the last record, after a file that no "+
			"record holds", 1, tornRoot{
			index:     whole,
			data:      []record{{10, 31, 0, 3}, {31, 81, 6, 2}},
			stamps:    every(10, 80),
			values:    every(10, 80),
			dataRolls: []int{3, 6},
		}, upTo(0, 3)),
		Entry(
			"a healthy record after a roll, and unused stamps after it, whose samples "+
				"were never written",
			1,
			tornRoot{
				index:     []record{{10, 121, 0, 12}},
				data:      []record{{10, 31, 0, 3}, {31, 61, 3, 3}},
				stamps:    every(10, 120),
				values:    every(10, 60),
				dataRolls: []int{3},
			},
			upTo(0, 6),
		),
	)

	DescribeTable(
		"Should return a failed read of the index from any step of a repair",
		func(r tornRoot) {
			reads := 0
			Expect(r.readFailing(-1, &reads)).To(Succeed())
			Expect(reads).To(BeNumerically(">", 0))
			for at := range reads {
				Expect(
					r.readFailing(at, new(int)),
				).To(MatchError(errRead), "read %d", at)
			}
		},
		Entry("records that claim the same time", overlap),
		Entry("an index record with a start of zero", tornRoot{
			index:  []record{{0, 81, 0, 8}},
			data:   []record{{10, 81, 0, 8}},
			stamps: every(10, 80),
			values: every(10, 80),
		}),
		Entry("a torn start of a record that claims time of another",
			tornFirst(overlap, 2, 2)),
		Entry("a torn record that claims time of another", tornFirst(overlap, 2, 12)),
		Entry("a torn index record that claims time of another",
			tornFirst(overlap, 1, 12)),
		Entry("a torn index record with a start of zero", tornFirst(tornRoot{
			index:  []record{{0, 81, 0, 8}},
			data:   []record{{10, 81, 0, 8}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, 1, 4)),
		Entry("a hole in the index", tornRoot{
			index:  []record{{10, 21, 0, 2}, {50, 61, 2, 2}},
			data:   []record{{10, 61, 0, 4}},
			stamps: []telem.TimeStamp{10, 20, 50, 60},
			values: []telem.TimeStamp{10, 20, 50, 60},
		}),
		Entry(
			"a hole in the index after a data file that ends at a lost stamp",
			tornRoot{
				index:  []record{{10, 71, 0, 7}, {100, 111, 7, 2}},
				data:   []record{{10, 111, 0, 4}},
				stamps: []telem.TimeStamp{10, 20, 30, 0, 0, 60, 70, 100, 110},
				values: every(10, 40),
			},
		),
	)

	Describe("Overlaps", func() {
		// A user deleted 50 to 70 and recorded it again with one sample, so the old
		// record and the new one claim that time with other numbers of samples.
		again := tornRoot{
			index:  []record{{10, 50, 0, 4}, {50, 80, 10, 1}, {80, 101, 7, 3}},
			data:   []record{{10, 101, 0, 10}, {50, 80, 10, 1}},
			stamps: append(every(10, 100), 55),
			values: append(every(10, 100), 55),
		}
		It("Should count each side of a whole data record from its own end", func() {
			keeps(again, []int{0, 1, 2, 3, 7, 8, 9, 10})
		})
		It("Should count only the side after an overlap when a sector edge splits the "+
			"start of a record", func() {
			keepsTorn(2, 0, inStart, again, []int{7, 8, 9, 10})
		})
		It(
			"Should count only the side before an overlap when a sector edge splits "+
				"the size of a record",
			func() {
				keepsTorn(2, 0, inSize, again, []int{0, 1, 2, 3, 10})
			},
		)
		It("Should keep no side of a record whose times and samples can come from two "+
			"writes", func() {
			keepsTorn(2, 0, between, again, []int{10})
		})
		It("Should drop the side after an overlap when the record ends on no stamp",
			func() {
				r := again
				r.data = []record{{10, 106, 0, 10}, {50, 80, 10, 1}}
				keeps(r, []int{0, 1, 2, 3, 10})
			})
		It("Should drop what lies between two overlaps", func() {
			keeps(tornRoot{
				index: []record{
					{10, 30, 0, 2},
					{30, 50, 10, 1},
					{50, 70, 4, 2},
					{70, 90, 11, 1},
					{90, 101, 8, 2},
				},
				data:   []record{{10, 101, 0, 10}, {30, 50, 10, 1}, {70, 90, 11, 1}},
				stamps: append(every(10, 100), 35, 75),
				values: append(every(10, 100), 35, 75),
			}, []int{0, 1, 8, 9, 10, 11})
		})
		It("Should drop only the bytes that two records claim for other times", func() {
			// The second record starts one sample early, as an old delete can leave it.
			keeps(tornRoot{
				index:  whole,
				data:   []record{{10, 81, 0, 8}, {30, 71, 3, 4}},
				stamps: every(10, 80),
				values: every(10, 80),
			}, []int{0, 1, 2, 7})
		})
		It("Should drop the bytes that three records claim for other times, where one "+
			"claim lies inside another", func() {
			keeps(tornRoot{
				index:  []record{{10, 321, 0, 32}},
				data:   []record{{10, 21, 4, 2}, {30, 121, 2, 10}, {130, 321, 0, 20}},
				stamps: every(10, 320),
				values: every(130, 320),
			}, slices.Concat(upTo(0, 2), upTo(12, 20)))
		})
		It("Should keep one of two records that claim the same samples, when a sector "+
			"edge splits each", func() {
			// The second one is 20 records later, with 8 bytes before its edge.
			twice := record{10, 31, 0, 3}
			recs := append(make([]record, 0, 21), twice)
			for i := range 19 {
				t := telem.TimeStamp(40 + 10*i)
				recs = append(recs, record{t - 9, t + 1, 3 + i, 1})
			}
			keepsTorn(2, 0, []int{16}, tornRoot{
				index:  []record{{10, 221, 0, 22}},
				data:   append(recs, twice),
				stamps: every(10, 220),
				values: every(10, 220),
			}, upTo(0, 22))
		})
	})

	DescribeTable(
		"Should put right a fixed-type data record that an old delete stored one "+
			"sample off",
		func(r tornRoot, kept []int) { Expect(r.convert()).To(Equal(kept)) },
		Entry(
			"one stamp more than samples, from a stamp to 1 ns after one, starts one "+
				"stamp later",
			tornRoot{
				index:  whole,
				data:   []record{{20, 51, 2, 3}},
				stamps: every(10, 80),
				values: every(10, 80),
			},
			upTo(2, 5),
		),
		Entry("one sample more than stamps takes the next stamp", tornRoot{
			index:  whole,
			data:   []record{{30, 50, 2, 3}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(2, 5)),
	)

	DescribeTable(
		"Should put right a data record that an old delete left",
		func(
			r tornRoot,
			kept []int,
		) {
			keeps(r, kept)
		},
		Entry("a start of zero takes the last stamps before its end", tornRoot{
			index:  whole,
			data:   []record{{0, 81, 6, 2}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(6, 8)),
		Entry("a start of zero, with an end at the next stamp", tornRoot{
			index:  whole,
			data:   []record{{0, 70, 4, 2}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(4, 6)),
		Entry("a start of zero, with an end at the end of an index record", tornRoot{
			index:  []record{{10, 75, 0, 7}},
			data:   []record{{0, 75, 5, 2}},
			stamps: every(10, 70),
			values: every(10, 70),
		}, upTo(5, 7)),
		Entry("a start of zero, where the index lost its last stamps", tornRoot{
			index:  []record{{10, 61, 0, 6}},
			data:   []record{{0, 81, 5, 3}},
			stamps: every(10, 60),
			values: every(10, 80),
		}, nil),
		Entry("a start of zero, where as many stamps stay as it has samples", tornRoot{
			index:  []record{{10, 21, 0, 2}},
			data:   []record{{0, 81, 6, 2}},
			stamps: every(10, 20),
			values: every(10, 80),
		}, nil),
		Entry(
			"a start of zero, where the index lost some of its first stamps",
			tornRoot{
				index:  []record{{50, 81, 0, 4}},
				data:   []record{{0, 81, 2, 6}},
				stamps: every(50, 80),
				values: every(10, 80),
			},
			nil,
		),
		Entry("a start of zero of a whole record stays", tornRoot{
			index:  []record{{0, 81, 0, 9}},
			data:   []record{{0, 81, 0, 9}},
			stamps: every(0, 80),
			values: every(0, 80),
		}, upTo(0, 9)),
		Entry("an end of 1 ns takes the first stamp from its start on", tornRoot{
			index:  whole,
			data:   []record{{25, 1, 2, 1}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(2, 3)),
		Entry("an end of 1 ns of more than one sample", tornRoot{
			index:  whole,
			data:   []record{{10, 21, 0, 2}, {25, 1, 2, 2}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 2)),
		Entry("an end of 1 ns, where the index can lack a stamp", tornRoot{
			index:  holed,
			data:   []record{{10, 21, 0, 2}, {25, 1, 2, 1}},
			stamps: holedStamps,
			values: every(10, 60),
		}, upTo(0, 2)),
		Entry("an end of 1 ns, where another record holds the stamp", tornRoot{
			index:  whole,
			data:   []record{{25, 1, 1, 1}, {30, 51, 2, 3}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(2, 5)),
		Entry(
			"one sample more than stamps, with a hole before the next stamp",
			tornRoot{
				index:  []record{{10, 41, 0, 4}, {50, 81, 4, 4}},
				data:   []record{{30, 50, 2, 3}},
				stamps: every(10, 80),
				values: every(10, 80),
			},
			upTo(2, 4),
		),
		Entry("the index lacks the first stamps", tornRoot{
			index:  []record{{30, 81, 0, 6}},
			data:   whole,
			stamps: every(30, 80),
			values: every(10, 80),
		}, upTo(2, 8)),
		Entry("the index lacks the first stamps and more inside", tornRoot{
			index:  []record{{30, 41, 0, 2}, {70, 81, 2, 2}},
			data:   whole,
			stamps: []telem.TimeStamp{30, 40, 70, 80},
			values: every(10, 80),
		}, upTo(6, 8)),
		Entry("the index lacks stamps inside", tornRoot{
			index:  holed,
			data:   []record{{10, 61, 0, 6}},
			stamps: holedStamps,
			values: every(10, 60),
		}, upTo(0, 2)),
		Entry("the start has no stamp, and the index lacks none up to the first one",
			tornRoot{
				index:  []record{{5, 41, 0, 4}, {70, 81, 4, 2}},
				data:   []record{{5, 81, 0, 8}},
				stamps: []telem.TimeStamp{10, 20, 30, 40, 70, 80},
				values: every(10, 80),
			}, upTo(0, 4)),
		Entry("the index lacks the first stamps, and nothing tells the last one",
			tornRoot{
				index:  []record{{30, 81, 0, 6}},
				data:   []record{{10, 86, 0, 8}},
				stamps: every(30, 80),
				values: every(10, 80),
			}, nil),
		Entry("two records of one start: the longer one stays", tornRoot{
			index:  whole,
			data:   []record{{10, 31, 0, 3}, {10, 51, 0, 5}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 5)),
		Entry("two records that share time: the later samples stay", tornRoot{
			index:  whole,
			data:   []record{{10, 51, 0, 5}, {40, 71, 5, 4}},
			stamps: every(10, 80),
			values: append(every(10, 50), every(40, 70)...),
		}, []int{0, 1, 2, 5, 6, 7, 8}),
		Entry("two records that share samples at the same stamps", tornRoot{
			index:  whole,
			data:   []record{{10, 51, 0, 5}, {30, 81, 2, 6}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 8)),
		Entry("records of zeros go", tornRoot{
			index:  whole,
			data:   []record{{}, {10, 31, 0, 3}, {}, {31, 81, 3, 5}, {}},
			stamps: every(10, 80),
			values: every(10, 80),
		}, upTo(0, 8)),
	)

	It("Should cut the last sample of a data record with one sample more than stamps, "+
		"where a record that a sector edge splits holds the next stamp", func() {
		// A delete from 40 on kept one sample too many, and a write of 40 to 60
		// followed. Numbers only: the strings of a whole text record past its last
		// stamp go with no log line.
		r := tornRoot{
			index:  []record{{10, 61, 0, 6}},
			data:   []record{{10, 40, 0, 4}, {40, 61, 4, 3}},
			stamps: every(10, 60),
			values: []telem.TimeStamp{10, 20, 30, 40, 40, 50, 60},
		}
		kept := []int{0, 1, 2, 4, 5, 6}
		Expect(r.convert()).To(Equal(kept))
		for _, tear := range anyTear {
			moved, n := r.torn(2, 1, tear)
			want := upTo(0, n)
			for _, i := range kept {
				want = append(want, i+n)
			}
			Expect(moved.convert()).To(Equal(want), "tear %d", tear)
		}
	})

	DescribeTable("Should put right an index record that an old delete left", func(
		index []record,
		kept []int,
	) {
		keeps(tornRoot{
			index:  index,
			data:   whole,
			stamps: every(10, 80),
			values: every(10, 80),
		}, kept)
	},
		Entry("an end of 1 ns holds its one stamp",
			[]record{{10, 21, 0, 2}, {21, 1, 2, 1}, {31, 81, 3, 5}}, upTo(0, 8)),
		Entry("an end of 1 ns holds its one stamp, after a gap",
			[]record{{10, 21, 0, 2}, {25, 1, 2, 1}, {31, 81, 3, 5}}, upTo(0, 2)),
		Entry("a start of zero starts at its own first stamp",
			[]record{{10, 21, 0, 2}, {0, 81, 2, 6}}, upTo(0, 8)),
		Entry("a start of zero with an end of 1 ns goes",
			[]record{{10, 21, 0, 2}, {0, 1, 2, 1}}, upTo(0, 2)),
		Entry("a start of zero with a stamp past its end goes",
			[]record{{10, 21, 0, 2}, {0, 71, 2, 6}}, upTo(0, 2)),
		Entry("records of zeros go",
			[]record{{}, {10, 21, 0, 2}, {}, {21, 81, 2, 6}}, upTo(0, 8)),
		Entry("the longer of two with one start stays",
			[]record{{10, 41, 0, 4}, {10, 81, 0, 8}}, upTo(0, 8)),
	)

	It("Should keep the data of an index record whose stamps a second one claims, "+
		"when a sector edge splits each", func() {
		// The second one is 20 records later, with 8 bytes before its edge.
		twice := record{10, 31, 0, 3}
		recs := append(make([]record, 0, 21), twice)
		for i := range 19 {
			t := telem.TimeStamp(40 + 10*i)
			recs = append(recs, record{t - 9, t + 1, 3 + i, 1})
		}
		keepsTorn(1, 0, []int{16}, tornRoot{
			index:  append(recs, twice),
			data:   []record{{10, 221, 0, 22}},
			stamps: every(10, 220),
			values: every(10, 220),
		}, upTo(0, 22))
	})

	It("Should keep an index record between the parts of another, when a sector edge "+
		"splits one that claims its time", func() {
		// The record of 10 to 101 is the oldest. It keeps only its stamps from 80 on.
		keepsTorn(1, 2, anyTear, tornRoot{
			index: []record{
				{5, 41, 6, 3}, {10, 101, 0, 6}, {45, 70, 11, 2}, {61, 71, 9, 2},
			},
			data: []record{{5, 41, 6, 3}, {61, 71, 9, 2}},
			stamps: []telem.TimeStamp{
				10, 20, 30, 80, 90, 100, 15, 25, 35, 65, 70, 50, 66,
			},
			values: []telem.TimeStamp{
				10, 20, 30, 80, 90, 100, 15, 25, 35, 65, 70, 50, 66,
			},
		}, upTo(6, 11))
	})

	It("Should keep a healthy record after stamps of another key, when a sector edge "+
		"splits it and the samples after it were deleted", func() {
		keepsTorn(2, 1, between, tornRoot{
			index:  []record{{10, 121, 0, 12}},
			data:   []record{{10, 31, 0, 3}, {70, 91, 3, 3}},
			stamps: every(10, 120),
			values: append(every(10, 30), every(70, 120)...),
		}, upTo(0, 6))
	})

	It("Should not count data across two index records that claim the same time with "+
		"other stamps, when a sector edge splits each", func() {
		// The second one is 20 records later, with 8 bytes before its edge.
		recs := append(make([]record, 0, 21), record{10, 31, 0, 3})
		for i := range 19 {
			t := telem.TimeStamp(70 + 10*i)
			recs = append(recs, record{t - 9, t + 1, 3 + i, 1})
		}
		keepsTorn(1, 0, []int{16}, tornRoot{
			index: append(recs, record{10, 61, 22, 8}),
			data:  []record{{10, 61, 0, 6}},
			stamps: slices.Concat(
				every(10, 30),
				every(70, 250),
				[]telem.TimeStamp{12, 17, 22, 27, 35, 40, 50, 60},
			),
			values: every(10, 60),
		}, upTo(0, 3))
	})

	Describe("A stretch that a delete took and a later write filled", func() {
		// The delete took 40 to 60 from a record of 10 to 90. The write then put as
		// many stamps there.
		var (
			old     = record{10, 91, 0, 9}
			left    = record{10, 40, 0, 3}
			fill    = record{42, 63, 9, 3}
			right   = record{70, 91, 6, 3}
			now     = []record{left, fill, right}
			stamps  = append(every(10, 90), 42, 52, 62)
			all     = slices.Concat(upTo(0, 3), upTo(6, 12))
			inFirst = record{41, 63, 9, 3}
		)

		It(
			"Should not count the samples of a record from before the delete across "+
				"the gaps",
			func() {
				keeps(tornRoot{
					index: now, data: []record{old}, stamps: stamps, values: stamps,
				}, upTo(0, 3))
			},
		)

		It("Should keep the samples of the write when a sector edge splits its record "+
			"and the data has the record from before the delete", func() {
			keepsTorn(2, 1, inStart, tornRoot{
				index:  now,
				data:   []record{old, inFirst, right},
				stamps: stamps,
				values: stamps,
			}, all)
		})

		It("Should keep the stamps of the write when a sector edge splits its record "+
			"and the index has the record from before the delete", func() {
			keepsTorn(1, 1, inStart, tornRoot{
				index:  []record{old, inFirst, right},
				data:   now,
				stamps: stamps,
				values: stamps,
			}, all)
		})

		It("Should cut the record from before the delete to the time that the later "+
			"ones leave, in the index and the data", func() {
			recs := []record{old, fill, right}
			keeps(tornRoot{
				index: recs, data: recs, stamps: stamps, values: stamps,
			}, slices.Concat(upTo(0, 4), upTo(6, 12)))
		})

		It("Should not time the samples of the write with the stamps that the delete "+
			"took, when only a torn record shows the delete", func() {
			keepsTorn(1, 1, inStart, tornRoot{
				index:  []record{old, {95, 91, 6, 3}},
				data:   now,
				stamps: stamps,
				values: stamps,
			}, slices.Concat(upTo(0, 3), upTo(6, 9)))
		})

		It(
			"Should not count the samples of a record from before the delete across "+
				"the gaps, when a sector edge splits the index record of the write",
			func() {
				keepsTorn(1, 1, anyTear, tornRoot{
					index: now, data: []record{old}, stamps: stamps, values: stamps,
				}, upTo(0, 3))
			},
		)

		It("Should not time the samples of the write with the stamps that the delete "+
			"took, when only a record cut in its end shows the delete", func() {
			keepsTorn(1, 1, []int{10, 12, 14, 16}, tornRoot{
				index:  []record{old, {95, 88, 6, 3}},
				data:   now,
				stamps: stamps,
				values: stamps,
			}, slices.Concat(upTo(0, 3), upTo(6, 9)))
		})

		It("Should keep each stamp from before the delete that the start of a torn "+
			"record claims and its stamps do not hold", func() {
			keepsTorn(1, 1, inStart, tornRoot{
				index:  []record{old, {55, 91, 6, 3}},
				data:   []record{old},
				stamps: stamps,
				values: stamps,
			}, upTo(0, 9))
		})

		It("Should not count the samples of a record from before the delete over the "+
			"stamps of a write that ends where the next record starts", func() {
			touching := append(every(10, 90), 45, 69)
			keeps(tornRoot{
				index:  []record{old, {45, 70, 9, 2}, right},
				data:   []record{old},
				stamps: touching,
				values: touching,
			}, upTo(0, 4))
		})

		DescribeTable("Should keep the samples of the record after a write that ends "+
			"where that record starts",
			func(data []record, kept []int) {
				touching := append(every(10, 90), 45, 69)
				keeps(tornRoot{
					index:  []record{old, {45, 70, 9, 2}, right},
					data:   data,
					stamps: touching,
					values: touching,
				}, kept)
			},
			Entry("without the data of the write", []record{old, right},
				slices.Concat(upTo(0, 4), upTo(6, 9))),
			Entry("with the data of the write", []record{old, {45, 70, 9, 2}, right},
				slices.Concat(upTo(0, 4), upTo(6, 11))),
		)

		It("Should keep the samples of a record up to the write when a whole index "+
			"record covers its start", func() {
			late := append(every(10, 90), 62, 72, 82)
			keeps(tornRoot{
				index:  []record{{10, 41, 0, 4}, {41, 91, 4, 5}, {62, 83, 9, 3}},
				data:   []record{old},
				stamps: late,
				values: late,
			}, upTo(0, 6))
		})

		It(
			"Should drop a record with the time of the write and the place of the "+
				"record after it",
			func() {
				more := slices.Concat(every(10, 120), []telem.TimeStamp{42, 52, 62})
				keepsTorn(2, 1, []int{16}, tornRoot{
					index:  []record{left, {42, 63, 12, 3}, right, {100, 121, 9, 3}},
					data:   []record{left, fill},
					stamps: more,
					values: more,
				}, upTo(0, 3))
			},
		)
	})

	DescribeTable(
		"Should time the samples of an index record with a start of zero by its good "+
			"stamps",
		func(lost int) {
			stamps := every(10, 100)
			clear(stamps[2 : 2+lost])
			keeps(tornRoot{
				index:  []record{{10, 21, 0, 2}, {0, 101, 2, 8}},
				data:   []record{{10, 21, 0, 2}, {30, 71, 2, 5}, {71, 101, 7, 3}},
				stamps: stamps,
				values: every(10, 100),
			}, slices.Concat(upTo(0, 2), upTo(2+lost, 10)))
		},
		Entry("no lost stamp", 0),
		Entry("its first stamp lost", 1),
		Entry("its first two stamps lost", 2),
		Entry("its first three stamps lost", 3),
	)

	It("Should not count data across a hole in the index that the end of a record "+
		"hides, when a sector edge splits that record", func() {
		// A delete took 50 and 60 from the index.
		keepsTorn(1, 0, anyTear, tornRoot{
			index:  []record{{10, 81, 0, 4}, {70, 101, 6, 4}},
			data:   []record{{10, 101, 0, 10}},
			stamps: every(10, 100),
			values: every(10, 100),
		}, upTo(0, 4))
	})

	It("Should not count data from the start of an index record whose stamps can come "+
		"from another write, when a sector edge splits that record", func() {
		// The stamps 40 to 60 have no record.
		keepsTorn(1, 1, slices.Concat(inStart, between), tornRoot{
			index:  []record{{10, 31, 0, 3}, {31, 91, 6, 3}},
			data:   []record{{10, 41, 0, 4}, {41, 81, 4, 4}},
			stamps: every(10, 90),
			values: every(10, 80),
		}, []int{0, 1, 2, 6, 7})
	})

	It("Should keep the samples up to the end of an index record that claims more "+
		"stamps than its file holds, when that end is 1 ns after its last stamp and a "+
		"sector edge splits the last data record", func() {
		keepsTorn(2, 1, between, tornRoot{
			index:  []record{{10, 31, 0, 3}, {31, 61, 3, 6}},
			data:   []record{{10, 31, 0, 3}, {31, 81, 3, 5}},
			stamps: every(10, 60),
			values: every(10, 80),
		}, upTo(0, 6))
	})

	It(
		"Should drop a data record that a sector edge splits in its start, when the index "+
			"record at its end claims more stamps than its file holds",
		func() {
			// The index file lost two more stamps of 60.
			keepsTorn(2, 1, inStart, tornRoot{
				index:  []record{{10, 31, 0, 3}, {31, 61, 3, 5}},
				data:   []record{{10, 31, 0, 3}, {31, 61, 3, 5}},
				stamps: every(10, 60),
				values: append(every(10, 60), 60, 60),
			}, upTo(0, 3))
		},
	)

	DescribeTable(
		"Should keep a data record that a sector edge splits when it fills a time "+
			"that a delete took",
		func(tears []int, x record, rolls []int) {
			// The delete took the data from 40 on, and the write stopped after 60.
			keepsTorn(2, 1, tears, tornRoot{
				index:     []record{{10, 121, 0, 12}},
				data:      []record{{10, 40, 0, 3}, x},
				stamps:    every(10, 120),
				values:    slices.Concat(every(10, 120), every(40, 60)),
				dataRolls: rolls,
			}, []int{0, 1, 2, 12, 13, 14})
		},
		Entry("in the same file", anyTear, record{40, 61, 12, 3}, nil),
		Entry("in the next file", anyTear, record{40, 61, 12, 3}, []int{12}),
		Entry("in the next file, with an end from a later write", between,
			record{40, 81, 12, 3}, []int{12}),
	)

	It("Should count data across a roll of the index when a sector edge splits a "+
		"healthy record on either side of it", func() {
		for at := range 2 {
			keepsTorn(1, at, anyTear, tornRoot{
				index:      []record{{10, 41, 0, 4}, {41, 81, 4, 4}},
				data:       whole,
				stamps:     every(10, 80),
				values:     every(10, 80),
				indexRolls: []int{4},
			}, upTo(0, 8))
		}
	})

	It("Should not count data across the end of an index file whose last stamps a "+
		"torn record lacks", func() {
		// The size is from before the stamps 40 and 50.
		keepsTorn(1, 0, inSize, tornRoot{
			index:      []record{{10, 51, 0, 3}, {51, 101, 5, 5}},
			data:       []record{{10, 101, 0, 10}},
			stamps:     every(10, 100),
			values:     every(10, 100),
			indexRolls: []int{5},
		}, upTo(0, 3))
	})

	It("Should log the drop of an index record whose size a sector edge tore to "+
		"zero", func() {
		moved, n := tornRoot{
			index:  []record{{10, 81, 0, 0}},
			data:   whole,
			stamps: every(10, 80),
			values: every(10, 80),
		}.torn(1, 0, 22)
		kept, logs := moved.convertLogs()
		Expect(kept).To(Equal(upTo(0, n)))
		Expect(logs.FilterMessage(
			"dropped a pointer that a torn index.domain or an old delete left wrong",
		).FilterField(zap.Uint32("key", 1)).Len()).To(Equal(1))
	})

	DescribeTable(
		"Should keep the stamps of an index record that a sector edge splits "+
			"which one write gave it",
		func(tears []int, x record, kept []int) {
			keepsTorn(1, 0, tears, tornRoot{
				index:  []record{x},
				data:   []record{{10, 81, 0, 8}},
				stamps: every(10, 80),
				values: every(10, 80),
			}, kept)
		},
		Entry("a start below its stamps", inStart, record{10, 81, 2, 6}, upTo(2, 8)),
		Entry("a start above its stamps", inStart, record{50, 81, 0, 8}, upTo(0, 8)),
		Entry("a start past its end", inStart, record{95, 81, 0, 8}, upTo(0, 8)),
		Entry("stamps past its time range", between, record{10, 41, 0, 8}, upTo(0, 4)),
		Entry("stamps past its time range, from its size", inSize,
			record{10, 41, 0, 8}, upTo(0, 4)),
		Entry("too few stamps for its time range", inSize,
			record{10, 81, 0, 4}, upTo(0, 4)),
	)

	DescribeTable(
		"Should keep only the samples that nothing puts in doubt",
		func(r tornRoot, kept []int) { keeps(r, kept) },
		Entry(
			"a lost first stamp of an index record whose end another one holds",
			tornRoot{
				index:  []record{{10, 21, 0, 1}, {21, 50, 1, 2}, {41, 61, 3, 1}},
				data:   []record{{10, 51, 0, 3}},
				stamps: []telem.TimeStamp{20, 0, 40, 60},
				values: []telem.TimeStamp{20, 30, 40, 60},
			},
			[]int{0, 2},
		),
		Entry("an index record from before a delete with no good stamp in the time "+
			"left to it", tornRoot{
			index:  []record{{10, 71, 0, 3}, {30, 71, 2, 1}},
			data:   []record{{10, 71, 0, 3}},
			stamps: []telem.TimeStamp{0, 0, 70},
			values: []telem.TimeStamp{10, 20, 70},
		}, []int{2}),
		Entry("a data record across a gap in the index", tornRoot{
			index:  []record{{10, 20, 0, 1}, {50, 51, 2, 1}},
			data:   []record{{10, 61, 0, 2}},
			stamps: []telem.TimeStamp{10, 60, 14},
			values: []telem.TimeStamp{10, 60, 14},
		}, []int{0}),
		Entry(
			"a data record from before a delete that the stamps of the index count",
			tornRoot{
				index:  []record{{10, 81, 0, 4}},
				data:   []record{{10, 81, 0, 4}, {22, 46, 4, 1}, {60, 81, 2, 2}},
				stamps: []telem.TimeStamp{10, 50, 60, 80, 45},
				values: []telem.TimeStamp{10, 50, 60, 80, 45},
			},
			[]int{0, 1, 2, 3},
		),
		Entry(
			"a data record around one with too few samples for its time range",
			tornRoot{
				index:  []record{{21, 51, 0, 2}},
				data:   []record{{21, 51, 0, 2}, {31, 51, 1, 1}},
				stamps: every(40, 50),
				values: every(40, 50),
			},
			[]int{0},
		),
		Entry("a data record around one with no stamp at its start", tornRoot{
			index:  []record{{21, 41, 0, 2}, {0, 41, 1, 1}},
			data:   []record{{21, 41, 0, 2}, {0, 41, 1, 1}},
			stamps: every(30, 40),
			values: every(30, 40),
		}, []int{1}),
		Entry("two equal data records", tornRoot{
			index:  []record{{21, 91, 0, 2}},
			data:   []record{{90, 91, 1, 1}, {90, 91, 1, 1}},
			stamps: []telem.TimeStamp{0, 90},
			values: every(80, 90),
		}, []int{1}),
		Entry(
			"a start that no stamp proves, in an index record from before a delete",
			tornRoot{
				index:  []record{{10, 50, 0, 1}, {45, 80, 2, 1}},
				data:   []record{{41, 51, 1, 1}},
				stamps: []telem.TimeStamp{40, 50, 45},
				values: []telem.TimeStamp{40, 50, 45},
			},
			nil,
		),
		Entry("a start at no stamp, where an index record from before a delete "+
			"covers it", tornRoot{
			index:      []record{{10, 41, 0, 1}, {31, 58, 3, 2}},
			data:       []record{{41, 61, 1, 2}},
			stamps:     []telem.TimeStamp{30, 50, 60, 45, 57},
			values:     []telem.TimeStamp{30, 50, 60, 45, 57},
			indexRolls: []int{3},
		}, nil),
		Entry("too few samples for an index record from before a delete", tornRoot{
			index:  []record{{10, 51, 0, 2}, {0, 51, 1, 1}},
			data:   []record{{30, 51, 1, 1}},
			stamps: []telem.TimeStamp{30, 50},
			values: []telem.TimeStamp{30, 50},
		}, nil),
		Entry(
			"a data record with more stamps than samples on both sides of a gap",
			tornRoot{
				index:  []record{{16, 22, 1, 1}, {30, 41, 0, 1}},
				data:   []record{{11, 41, 0, 1}},
				stamps: []telem.TimeStamp{40, 21},
				values: []telem.TimeStamp{40, 21},
			},
			[]int{0},
		),
		Entry(
			"a data record in the time of another, with its samples in a second file",
			tornRoot{
				index:     []record{{10, 51, 0, 3}},
				data:      []record{{10, 51, 0, 1}, {13, 22, 3, 1}, {30, 51, 2, 1}},
				stamps:    []telem.TimeStamp{10, 20, 30, 21},
				values:    []telem.TimeStamp{10, 20, 30, 21},
				dataRolls: []int{3},
			},
			[]int{0, 2},
		),
		Entry("an index record whose stamps lie past its file", tornRoot{
			index:  []record{{10, 21, 0, 1}, {0, 51, 2, 2}},
			data:   []record{{10, 51, 0, 2}},
			stamps: []telem.TimeStamp{20, 50},
			values: []telem.TimeStamp{20, 50},
		}, []int{0}),
		Entry("an index record with a start of zero inside another", tornRoot{
			index:  []record{{10, 51, 0, 2}, {0, 51, 1, 1}},
			data:   []record{{10, 51, 0, 2}},
			stamps: []telem.TimeStamp{10, 50},
			values: []telem.TimeStamp{10, 50},
		}, []int{0, 1}),
		Entry("an index record with a start of zero and one stamp", tornRoot{
			index:  []record{{0, 61, 0, 1}},
			data:   []record{{10, 61, 0, 1}},
			stamps: every(60, 60),
			values: every(60, 60),
		}, []int{0}),
	)

	DescribeTable(
		"Should keep only the samples that nothing puts in doubt when a sector edge "+
			"splits one field",
		func(key, at int, tears []int, r tornRoot, kept []int) {
			keepsTorn(key, at, tears, r, kept)
		},
		Entry("the start of an index record, which begins at the end of the one "+
			"before it", 1, 1, []int{2}, tornRoot{
			index:  []record{{10, 21, 0, 1}, {21, 50, 1, 1}},
			data:   []record{{21, 50, 1, 1}, {42, 61, 2, 1}},
			stamps: []telem.TimeStamp{20, 40, 60},
			values: []telem.TimeStamp{20, 40, 60},
		}, []int{1}),
		Entry(
			"the start of an index record, at a time that another one holds",
			1,
			0,
			[]int{2},
			tornRoot{
				index:  []record{{0, 51, 0, 1}},
				data:   []record{{3, 24, 1, 2}},
				stamps: []telem.TimeStamp{20, 17, 23},
				values: []telem.TimeStamp{20, 17, 23},
			},
			nil,
		),
		Entry(
			"the end of an index record, where a lost stamp can be in its time range",
			1,
			0,
			[]int{12},
			tornRoot{
				index:  []record{{10, 61, 0, 3}},
				data:   []record{{10, 61, 0, 3}},
				stamps: []telem.TimeStamp{6, 0, 32},
				values: []telem.TimeStamp{6, 17, 32},
			},
			nil,
		),
		Entry("the end of a data record whose first stamp is lost, in an index "+
			"record from before a delete", 2, 0, []int{12}, tornRoot{
			index:  []record{{10, 70, 0, 2}, {63, 77, 2, 1}},
			data:   []record{{10, 81, 0, 2}},
			stamps: []telem.TimeStamp{0, 60, 76},
			values: []telem.TimeStamp{10, 60, 76},
		}, nil),
		Entry("the start of a data record, where it reads zero and the index ends "+
			"before its end", 2, 0, []int{4}, tornRoot{
			index:  []record{{32, 43, 1, 1}},
			data:   []record{{0, 61, 0, 1}},
			stamps: []telem.TimeStamp{60, 42},
			values: []telem.TimeStamp{60, 42},
		}, nil),
		Entry(
			"the place of a data record across a gap in the index",
			2,
			0,
			[]int{18},
			tornRoot{
				index:  []record{{10, 11, 0, 1}, {14, 27, 5, 4}},
				data:   []record{{10, 51, 0, 5}},
				stamps: []telem.TimeStamp{10, 20, 30, 40, 50, 14, 21, 23, 26},
				values: []telem.TimeStamp{10, 20, 30, 40, 50, 14, 21, 23, 26},
			},
			nil,
		),
		Entry("the place of a data record with no stamp at its start, in an index "+
			"record from before a delete", 2, 0, []int{20}, tornRoot{
			index:  []record{{21, 50, 0, 1}, {43, 85, 2, 1}},
			data:   []record{{21, 50, 0, 2}},
			stamps: []telem.TimeStamp{40, 50, 43},
			values: []telem.TimeStamp{40, 50, 43},
		}, nil),
		Entry("the start of a data record past a lost stamp at the end of an index "+
			"record", 2, 0, []int{2}, tornRoot{
			index:  []record{{40, 51, 0, 2}, {51, 61, 2, 1}},
			data:   []record{{40, 61, 2, 1}},
			stamps: []telem.TimeStamp{40, 0, 60},
			values: every(40, 60),
		}, nil),
		Entry(
			"the start of a data record whose end is at a stamp",
			2,
			0,
			[]int{2},
			tornRoot{
				index:  []record{{10, 31, 0, 1}},
				data:   []record{{10, 41, 0, 2}},
				stamps: []telem.TimeStamp{10, 40},
				values: []telem.TimeStamp{10, 40},
			},
			[]int{0},
		),
		Entry("the start of a data record that overlaps another and ends after no "+
			"stamp", 2, 1, []int{2}, tornRoot{
			index:  []record{{10, 61, 0, 2}},
			data:   []record{{11, 50, 0, 1}, {41, 59, 2, 2}},
			stamps: []telem.TimeStamp{40, 50, 51, 58},
			values: []telem.TimeStamp{40, 50, 51, 58},
		}, []int{0}),
		Entry(
			"the start of a data record that overlaps no other",
			2,
			0,
			[]int{4},
			tornRoot{
				index:  []record{{41, 91, 0, 2}},
				data:   []record{{41, 60, 1, 1}},
				stamps: every(40, 50),
				values: every(40, 50),
			},
			[]int{1},
		),
		Entry(
			"the place of a data record in the time of another",
			2,
			0,
			[]int{18},
			tornRoot{
				index:  []record{{10, 41, 0, 4}},
				data:   []record{{10, 41, 4, 4}, {31, 41, 3, 1}},
				stamps: []telem.TimeStamp{10, 20, 30, 40, 3, 13, 27, 28},
				values: []telem.TimeStamp{10, 20, 30, 40, 3, 13, 27, 28},
			},
			[]int{3},
		),
	)
	DescribeTable(
		"Should take no sample from an old data file with no two agreeing reads in "+
			"three, by a data record torn in its size",
		func(text bool, tear, kept int) {
			r, n := tornRoot{
				index:     whole,
				data:      []record{{10, 41, 0, 4}, {41, 81, 4, 4}},
				stamps:    every(10, 80),
				values:    every(10, 80),
				dataRolls: []int{4},
				text:      text,
				unsteady:  "2/2.domain",
			}.torn(2, 1, tear)
			Expect(r.convert()).To(Equal(upTo(0, n+kept)))
		},
		// The conversion reads no byte of a fixed-type data file, so none is unread.
		Entry("fixed, torn after 22 bytes", false, 22, 8),
		Entry("fixed, torn after 24 bytes", false, 24, 8),
		Entry("text, torn after 22 bytes", true, 22, 4),
		Entry("text, torn after 24 bytes", true, 24, 4),
	)
	DescribeTable(
		"Should keep the samples of a torn index record that holds stamps beside a "+
			"torn one that holds none",
		func(tear int) {
			// The record with stamps ends past its last stamp, so they do not prove its
			// range. The record with no stamps points past the end of its file. It lies
			// 20 records after the other, so the next sector edge cuts it 8 bytes
			// sooner.
			index := make([]record, 0, 21)
			index = append(index, record{10, 85, 0, 8})
			for i := range 19 {
				t := telem.TimeStamp(90 + 10*i)
				index = append(index, record{t - 9, t + 1, 8 + i, 1})
			}
			index = append(index, record{10, 81, 27, 2})
			r, n := tornRoot{
				index:  index,
				data:   []record{{10, 81, 0, 8}, {81, 271, 8, 19}},
				stamps: every(10, 270),
				values: every(10, 270),
			}.torn(1, 0, tear)
			Expect(r.convert()).To(Equal(upTo(0, n+27)))
		},
		Entry("torn after 10 and 2 bytes", 10),
		Entry("torn after 16 and 8 bytes", 16),
		Entry("torn after 18 and 10 bytes", 18),
		Entry("torn after 24 and 16 bytes", 24),
	)
	DescribeTable(
		"Should keep a data record with one stamp more than samples that a sector "+
			"edge splits between its times and its size only when it has a count",
		func(text bool, kept []int) {
			r := tornRoot{
				index:  whole,
				data:   []record{{10, 31, 1, 2}, {31, 81, 3, 5}},
				stamps: every(10, 80),
				values: every(10, 80),
				text:   text,
			}
			for _, tear := range between {
				moved, n := r.torn(2, 0, tear)
				want := upTo(0, n)
				for _, i := range kept {
					want = append(want, i+n)
				}
				Expect(moved.convert()).To(Equal(want), "tear %d", tear)
			}
		},
		// The count proves that an old delete stored the start one stamp early.
		Entry("a fixed type starts one stamp later", false, upTo(1, 8)),
		// A text record has no count without a walk of every sample.
		Entry("a text record goes", true, upTo(3, 8)),
	)

	DescribeTable(
		"Should start a fixed-type data record that an old delete stored one stamp "+
			"early one stamp later, when a sector edge cuts it between its times and "+
			"its size",
		func(tear int) {
			r, n := tornRoot{
				index:  whole,
				data:   []record{{10, 11, 0, 1}, {20, 51, 2, 3}},
				stamps: every(10, 80),
				values: every(10, 80),
			}.torn(2, 1, tear)
			want := upTo(0, n+1)
			Expect(r.convert()).To(Equal(append(want, upTo(n+2, n+5)...)))
		},
		Entry("torn after 10 bytes", 10),
		Entry("torn after 12 bytes", 12),
		Entry("torn after 14 bytes", 14),
		Entry("torn after 16 bytes", 16),
		Entry("torn after 18 bytes", 18),
		Entry("torn after 20 bytes", 20),
	)

	DescribeTable(
		"Should start a fixed-type data record that an old delete stored one stamp "+
			"early one stamp later, when a sector edge cuts it between its times and "+
			"its size, as the first record of its data file",
		func(r tornRoot) {
			for _, tear := range between {
				moved, n := r.torn(2, 1, tear)
				want := upTo(0, n+1)
				Expect(moved.convert()).To(
					Equal(append(want, upTo(n+2, n+5)...)),
					"tear %d", tear,
				)
			}
		},
		Entry("after a data roll", tornRoot{
			index:     whole,
			data:      []record{{10, 11, 0, 1}, {20, 51, 2, 3}},
			stamps:    every(10, 80),
			values:    every(10, 80),
			dataRolls: []int{1},
		}),
	)

	It("Should drop a data record that a sector edge cuts between its times and its "+
		"size, with one stamp more than samples, right after an index roll", func() {
		// The order of the writes is out of reach, so the unused sample before it can
		// be the tail of the record before it, and a later start can be one stamp late.
		r := tornRoot{
			index:      []record{{10, 11, 0, 1}, {20, 81, 1, 7}},
			data:       []record{{10, 11, 0, 1}, {20, 51, 2, 3}},
			stamps:     every(10, 80),
			values:     every(10, 80),
			indexRolls: []int{1},
		}
		for _, tear := range between {
			moved, n := r.torn(2, 1, tear)
			Expect(moved.convert()).To(Equal(upTo(0, n+1)), "tear %d", tear)
		}
	})

	It("Should count a growing last data record from its start after the samples "+
		"that a delete took from the record before it, right after an index roll",
		func() {
			r := tornRoot{
				index:      []record{{10, 31, 0, 3}, {31, 81, 3, 5}},
				data:       []record{{10, 21, 0, 2}, {31, 81, 3, 4}},
				stamps:     every(10, 80),
				values:     every(10, 80),
				indexRolls: []int{3},
			}
			for _, tear := range between {
				moved, n := r.torn(2, 1, tear)
				Expect(moved.convert()).To(Equal(upTo(0, n+2)), "tear %d", tear)
			}
		})

	DescribeTable(
		"Should end a fixed-type data record that an old delete stored with one "+
			"sample more than stamps at the next stamp, when a sector edge cuts it "+
			"between its times and its size",
		func(tear int) {
			r, n := tornRoot{
				index:  whole,
				data:   []record{{10, 11, 0, 1}, {30, 50, 2, 3}},
				stamps: every(10, 80),
				values: every(10, 80),
			}.torn(2, 1, tear)
			want := upTo(0, n+1)
			Expect(r.convert()).To(Equal(append(want, upTo(n+2, n+5)...)))
		},
		Entry("torn after 10 bytes", 10),
		Entry("torn after 14 bytes", 14),
		Entry("torn after 20 bytes", 20),
	)

	DescribeTable(
		"Should not move the start of a torn last record past one stamp when the "+
			"unused samples before it took more stamps than one",
		func(tear int, text bool) {
			r := tornRoot{
				index: []record{{10, 81, 0, 8}},
				// Two unused samples lie between the records, so by the order of the
				// writes the first sample of the second record takes stamp 50, not the
				// 40 that one taken sample gives.
				data:   []record{{10, 21, 0, 2}, {30, 71, 4, 4}},
				stamps: every(10, 80),
				values: every(10, 80),
				text:   text,
			}
			moved, n := r.torn(2, 1, tear)
			Expect(moved.convert()).To(Equal(upTo(0, n+2)))
		},
		Entry("torn after 10 bytes, fixed", 10, false),
		Entry("torn after 12 bytes, fixed", 12, false),
		Entry("torn after 14 bytes, fixed", 14, false),
		Entry("torn after 16 bytes, fixed", 16, false),
		Entry("torn after 18 bytes, fixed", 18, false),
		Entry("torn after 20 bytes, fixed", 20, false),
		Entry("torn after 10 bytes, text", 10, true),
		Entry("torn after 14 bytes, text", 14, true),
		Entry("torn after 20 bytes, text", 20, true),
	)
})
