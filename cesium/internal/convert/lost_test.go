// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert_test

import (
	"fmt"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// span is a span of the samples of a root, from from up to to.
type span struct{ from, to int }

// part is an old pointer that holds the samples of span. It starts at its first stamp,
// or when rolled at 1 ns after the stamp before it, as a roll of the old layout does.
// An old delete can leave a data pointer early, with its start at the stamp before its
// first one, zero, with a start of 0, or long, with its end 1 ns after the stamp before
// its last one.
type part struct {
	span
	rolled, early, zero, long bool
	// loose is true when its own start does not tell the stamps of its samples, so a
	// spec takes them at any stamp.
	loose bool
}

func opened(from, to int) part { return part{span: span{from, to}} }
func rolled(from, to int) part { return part{span: span{from, to}, rolled: true} }
func early(from, to int) part  { return part{span: span{from, to}, early: true} }

// lostRoot is a root of an index and a data key. Sample i has the stamp 10*(i+1).
type lostRoot struct {
	// index and data are the pointers of the two keys. Each one of index has its own
	// file.
	index, data []part
	// lost are the stamps that read as zeros.
	lost []span
	// short is the number of stamps missing from the end of the first index file.
	short int
	// text is true for string samples.
	text bool
}

func (l lostRoot) String() string {
	return fmt.Sprintf(
		"index %v, data %v, lost %v, short %d, text %t",
		l.index,
		l.data,
		l.lost,
		l.short,
		l.text,
	)
}

func (l lostRoot) stamp(i int) telem.TimeStamp { return telem.TimeStamp(10 * (i + 1)) }

// within reports whether one of spans holds sample i.
func within(spans []span, i int) bool {
	return slices.ContainsFunc(spans, func(s span) bool {
		return i >= s.from && i < s.to
	})
}

func (l lostRoot) isLost(i int) bool {
	end := l.index[0].to
	return within(l.lost, i) || i >= end-l.short && i < end
}

// crosses reports whether data pointer q crosses a gap between two index pointers. An
// early one also does when its samples start right after the gap.
func (l lostRoot) crosses(q int) bool {
	p := l.data[q]
	return slices.ContainsFunc(l.index, func(x part) bool {
		return !x.rolled && x.from < p.to &&
			(x.from > p.from || x.from == p.from && p.early)
	})
}

// joined reports whether data pointer q starts at the end of the one before it. One
// that crosses a gap is from before a delete, so its end proves nothing.
func (l lostRoot) joined(q int) bool {
	return q > 0 && l.data[q].rolled && l.data[q-1].to == l.data[q].from &&
		!l.crosses(q-1)
}

// ends reports whether the end of data pointer q tells where it starts: the next one
// starts there, its last stamp is good, and it crosses no gap.
func (l lostRoot) ends(q int) bool {
	return q+1 < len(l.data) && l.joined(q+1) && !l.isLost(l.data[q].to-1)
}

// placed reports whether the stamps of l, which is not short, tell where data pointer q
// starts: where an index pointer does, at its own good stamp, right after a good stamp
// of its index pointer, by its end, or at the end of a data pointer that they place.
// The last one needs a data pointer before it that joins another one, or a good first
// stamp. A data pointer that a roll started in a gap of the index also needs its count.
func (l lostRoot) placed(q int) bool {
	p, inside := l.data[q], true
	for _, x := range l.index {
		if x.from != p.from {
			continue
		}
		if x.rolled == p.rolled {
			return true
		}
		if !l.isLost(p.from) {
			return x.rolled || l.full(q)
		}
		inside = false
	}
	if !p.rolled {
		return !l.isLost(p.from) || l.ends(q)
	}
	return inside && !l.isLost(p.from-1) || l.ends(q) ||
		l.joined(q) && l.counts(q-1) && (l.joined(q-1) || !l.isLost(p.from))
}

// full reports whether the last stamp of data pointer q tells that the index lacks no
// stamp of it. A lost one does so when its index pointer ends or starts with it, or
// when the stamp before it is good.
func (l lostRoot) full(q int) bool {
	p := l.data[q]
	last := p.to - 1
	return !l.isLost(last) || slices.ContainsFunc(l.index, func(x part) bool {
		return last >= x.from && last < x.to && (x.to == p.to ||
			x.from == last && !x.rolled ||
			x.from < last && !l.isLost(last-1))
	})
}

// counts reports whether the samples of data pointer q tell where the next one starts:
// the stamps place q, and no gap is between the index pointers from its start on.
func (l lostRoot) counts(q int) bool {
	p := l.data[q]
	return !p.early && l.placed(q) && !slices.ContainsFunc(l.index, func(x part) bool {
		return !x.rolled &&
			(x.from > p.from && x.from <= p.to || x.from == p.from && p.rolled)
	})
}

// counted returns the end of the samples of data pointer q that its stamps count, which
// is at the first gap between two index pointers that q crosses.
func (l lostRoot) counted(q int) int {
	p := l.data[q]
	for _, x := range l.index {
		if !x.rolled && x.from > p.from && x.from < p.to {
			return x.from
		}
	}
	return p.to
}

func (l lostRoot) isLoose(i int) bool {
	return slices.ContainsFunc(l.data, func(p part) bool {
		return p.loose && i >= p.from && i < p.to
	})
}

func (l lostRoot) pointer(p part, file uint16, offset, size int) old {
	start, end := l.stamp(p.from), l.stamp(p.to-1)+1
	switch {
	case p.rolled:
		start = l.stamp(p.from-1) + 1
	case p.early:
		start = l.stamp(p.from - 1)
	case p.zero:
		start = 0
	}
	if p.long {
		end = l.stamp(p.to-2) + 1
	}
	return old{start, end, file, uint32(offset), uint32(size)}
}

// write writes l to fs, and returns the sample at each offset of the data file.
func (l lostRoot) write(fs xfs.FS) map[uint32]int {
	GinkgoHelper()
	var (
		root    = oldRoot{fs: fs}
		ptrs    = make([]old, 0, len(l.index)+len(l.data))
		samples = make(map[uint32]int)
		b       []byte
	)
	for k, p := range l.index {
		ts := make([]telem.TimeStamp, 0, p.to-p.from)
		for i := p.from; i < p.to; i++ {
			s := l.stamp(i)
			if l.isLost(i) {
				s = 0
			}
			ts = append(ts, s)
		}
		ptrs = append(ptrs, l.pointer(p, uint16(k+1), 0, 8*len(ts)))
		if k == 0 {
			ts = ts[:len(ts)-l.short]
		}
		root.file(1, uint16(k+1), stamps(ts...))
	}
	root.channel(idx(1))
	root.pointers(1, ptrs...)
	ptrs = ptrs[:0]
	for _, p := range l.data {
		from := len(b)
		for i := p.from; i < p.to; i++ {
			samples[uint32(len(b))] = i
			if l.text {
				b = append(b, strs(strings.Repeat("x", i%3))...)
			} else {
				b = append(b, telem.NewSeriesV(int64(i)).Data...)
			}
		}
		ptrs = append(ptrs, l.pointer(p, 1, from, len(b)-from))
	}
	dt := telem.Int64T
	if l.text {
		dt = telem.StringT
	}
	root.channel(data(dt))
	root.file(2, 1, b)
	root.pointers(2, ptrs...)
	return samples
}

// convert converts l, and returns the spans of data samples that it keeps. It returns
// an error text when a sample is not at its own stamp. With no short file, it does so
// too when a sample with a good stamp goes from a data pointer that the stamps place
// and count, or stays elsewhere. A sample of an early data pointer can also go, or be
// at the stamp before its own, where the old layout shows it.
func (l lostRoot) convert() (kept []span, wrong string) {
	GinkgoHelper()
	fs := xfs.NewMem()
	samples := l.write(fs)
	s := MustSucceed(
		convert.Read(convert.Config{FS: fs, Codec: codec, Pointers: pointers}),
	).Snapshot
	// base holds the sample at position 0 of each alignment number.
	base := make(map[uint32]int)
	for _, ch := range s.Channels {
		for _, p := range allOf(ch) {
			num, pos := p.Alignment.DomainIndex(), int(p.Alignment.SampleIndex())
			if ch.Key == 1 {
				base[num] = int(p.Last/10) - int(p.Samples) - pos
				continue
			}
			from, whole := samples[p.Offset]
			if whole && l.isLoose(from) {
				continue
			}
			at, timed := base[num]
			to, before := from+int(p.Samples), 0
			if from != at+pos && slices.ContainsFunc(l.data, func(x part) bool {
				return x.early && from >= x.from && from < x.to
			}) {
				before = 1
			}
			if !whole || !timed || from != at+pos+before ||
				p.First != l.stamp(from-before) || p.Last != l.stamp(to-1-before) {
				return nil, fmt.Sprintf(
					"%v: sample %d of %+v is at %d",
					l,
					from,
					p,
					at+pos,
				)
			}
			kept = append(kept, span{from, to})
		}
	}
	if l.short > 0 {
		return kept, ""
	}
	if wrong = l.misplaced(kept); wrong != "" {
		return nil, wrong
	}
	return kept, ""
}

// misplaced returns an error text when a sample with a good stamp goes from a data
// pointer that the stamps place and count, or stays elsewhere.
func (l lostRoot) misplaced(kept []span) string {
	for q, p := range l.data {
		if p.early || p.loose {
			continue
		}
		placed, end := l.placed(q), l.counted(q)
		for i := p.from; i < p.to; i++ {
			if stays := placed && i < end; !l.isLost(i) && within(kept, i) != stays {
				return fmt.Sprintf("%v: sample %d: stays is %t", l, i, stays)
			}
		}
	}
	return ""
}

// allOf returns the pointers of ch.
func allOf(ch *state.Channel) []state.Pointer {
	var ps []state.Pointer
	for seg := range ch.All() {
		for _, p := range seg.Pointers.All() {
			ps = append(ps, p)
		}
	}
	return ps
}

var _ = Describe("Lost stamps", func() {
	keeps := func(l lostRoot, kept ...span) {
		for _, l.text = range []bool{false, true} {
			got, wrong := l.convert()
			Expect(wrong).To(BeEmpty())
			Expect(got).To(HaveExactElements(kept), l.String())
		}
	}

	DescribeTable("Should keep each sample that a stamp times, at that stamp",
		keeps,
		Entry("a lost stamp after the start of a data pointer", lostRoot{
			index: []part{opened(0, 4)},
			data:  []part{opened(0, 1), opened(1, 4)},
			lost:  []span{{2, 3}},
		}, span{0, 1}, span{1, 4}),
		Entry("a lost stamp right before the start", lostRoot{
			index: []part{opened(0, 6)},
			data:  []part{opened(0, 2), opened(3, 6)},
			lost:  []span{{1, 3}},
		}, span{0, 1}, span{3, 6}),
		Entry("a roll in a block, with a roll at the end of the data pointer", lostRoot{
			index: []part{opened(0, 9)},
			data:  []part{opened(0, 3), rolled(3, 7), rolled(7, 9)},
			lost:  []span{{2, 5}},
		}, span{0, 2}, span{5, 7}, span{7, 9}),
		Entry("a roll in a block, after a data pointer that a roll started", lostRoot{
			index: []part{opened(0, 9)},
			data:  []part{opened(0, 2), rolled(2, 4), rolled(4, 9)},
			lost:  []span{{3, 6}},
		}, span{0, 2}, span{2, 3}, span{6, 9}),
		Entry("a roll right after a block, after a first data pointer", lostRoot{
			index: []part{opened(0, 9)},
			data:  []part{opened(0, 4), rolled(4, 9)},
			lost:  []span{{2, 4}},
		}, span{0, 2}, span{4, 9}),
		Entry("a roll in a block, with a count from the end across two index rolls",
			lostRoot{
				index: []part{opened(0, 4), rolled(4, 5), rolled(5, 8)},
				data:  []part{opened(0, 2), rolled(2, 6), rolled(6, 8)},
				lost:  []span{{1, 3}},
			}, span{0, 1}, span{3, 4}, span{4, 5}, span{5, 6}, span{6, 8}),
		Entry("a block from the first stamp of a data pointer that a roll started",
			lostRoot{
				index: []part{opened(0, 2000)},
				data:  []part{opened(0, 600), rolled(600, 2000)},
				lost:  []span{{600, 1112}},
			}, span{0, 600}, span{1112, 2000}),
		Entry("a block around the first stamp of a data pointer between two rolls",
			lostRoot{
				index: []part{opened(0, 2000)},
				data:  []part{opened(0, 600), rolled(600, 1900), rolled(1900, 2000)},
				lost:  []span{{512, 1024}},
			}, span{0, 512}, span{1024, 1900}, span{1900, 2000}),
		Entry("a lost first stamp right after a good one that times no sample",
			lostRoot{
				index: []part{opened(0, 5)},
				data:  []part{rolled(2, 5)},
				lost:  []span{{2, 3}},
			}, span{3, 5}),
		Entry("the first stamp of an index file, and one after it", lostRoot{
			index: []part{opened(0, 5)},
			data:  []part{opened(0, 5)},
			lost:  []span{{0, 1}, {2, 3}},
		}, span{1, 5}),
		Entry("a block inside a data pointer", lostRoot{
			index: []part{opened(0, 2000)},
			data:  []part{opened(0, 2000)},
			lost:  []span{{512, 1024}},
		}, span{0, 2000}),
		Entry("a block longer than one read of a scan", lostRoot{
			index: []part{opened(0, 30000)},
			data:  []part{opened(0, 200), rolled(200, 29500), rolled(29500, 30000)},
			lost:  []span{{100, 29000}},
		}, span{0, 100}, span{29000, 29500}, span{29500, 30000}),
		Entry("a roll of the data in a block that a roll of the index comes before",
			lostRoot{
				index: []part{opened(0, 4), rolled(4, 12)},
				data:  []part{opened(0, 7), rolled(7, 11), rolled(11, 12)},
				lost:  []span{{6, 9}},
			}, span{0, 4}, span{4, 6}, span{9, 11}, span{11, 12}),
		Entry("the end of an index file", lostRoot{
			index: []part{opened(0, 4), rolled(4, 8)},
			data:  []part{opened(0, 8)},
			lost:  []span{{2, 4}},
		}, span{0, 2}, span{4, 8}),
		Entry("the end of an index file where a data pointer starts", lostRoot{
			index: []part{opened(0, 4), rolled(4, 8)},
			data:  []part{opened(0, 3), rolled(3, 7), rolled(7, 8)},
			lost:  []span{{2, 4}},
		}, span{0, 2}, span{4, 7}, span{7, 8}),
		Entry("the start of an index file", lostRoot{
			index: []part{opened(0, 4), rolled(4, 8)},
			data:  []part{opened(0, 8)},
			lost:  []span{{4, 6}},
		}, span{0, 4}, span{6, 8}),
		Entry("both ends of an index file", lostRoot{
			index: []part{opened(0, 2), rolled(2, 8), rolled(8, 10)},
			data:  []part{opened(0, 10)},
			lost:  []span{{2, 3}, {6, 8}},
		}, span{0, 2}, span{3, 6}, span{8, 10}),
		Entry("a whole index file", lostRoot{
			index: []part{opened(0, 2), rolled(2, 6), rolled(6, 8)},
			data:  []part{opened(0, 8)},
			lost:  []span{{2, 6}},
		}, span{0, 2}, span{6, 8}),
		Entry("more than one block, some of them in the halves of one search", lostRoot{
			index: []part{opened(0, 16)},
			data:  []part{opened(0, 9), opened(9, 16)},
			lost:  []span{{4, 6}, {7, 8}, {11, 13}},
		}, span{0, 9}, span{9, 16}),
	)

	DescribeTable(
		"Should cut a data pointer when nothing tells which stamps time it",
		keeps,
		Entry("a lost first stamp, where a writer started the data pointer", lostRoot{
			index: []part{opened(0, 3)},
			data:  []part{opened(0, 1), opened(1, 3)},
			lost:  []span{{1, 2}},
		}, span{0, 1}),
		Entry("a roll in a block, after a data pointer whose start nothing proves",
			lostRoot{
				index: []part{opened(0, 2000)},
				data:  []part{opened(0, 600), rolled(600, 2000)},
				lost:  []span{{512, 1024}},
			}, span{0, 512}),
		Entry("a roll in a block, with a count from the end across a short index file",
			lostRoot{
				index: []part{opened(0, 5), rolled(5, 7)},
				data:  []part{opened(0, 2), rolled(2, 6), rolled(6, 7)},
				lost:  []span{{1, 3}},
				short: 1,
			}, span{0, 1}, span{6, 7}),
		Entry("a roll in a block, where a delete left its data pointer long",
			lostRoot{
				index: []part{opened(0, 9)},
				data: []part{
					opened(0, 3),
					{span: span{3, 7}, rolled: true, long: true},
					opened(8, 9),
				},
				lost: []span{{2, 4}},
			}, span{0, 2}, span{8, 9}),
		Entry("a roll in a block, between the marks of two deletes", lostRoot{
			index: []part{opened(0, 9)},
			data: []part{
				{span: span{1, 4}, early: true, loose: true},
				{span: span{4, 8}, rolled: true, long: true},
			},
			lost: []span{{3, 6}},
		}),
		Entry("a roll in a block, after a data pointer that starts early", lostRoot{
			index: []part{opened(0, 9)},
			data: []part{
				{span: span{1, 4}, early: true, loose: true},
				rolled(4, 9),
			},
			lost: []span{{3, 6}},
		}),
		Entry("a block that ends by chance where a start of zero counts to", lostRoot{
			index: []part{{span: span{3, 10}, zero: true}},
			data: []part{
				{span: span{2, 5}, zero: true, loose: true},
				rolled(5, 10),
			},
			lost: []span{{4, 6}},
		}),
		Entry("a block that ends by chance where a count across a gap does", lostRoot{
			index: []part{opened(0, 3), opened(5, 12)},
			data: []part{
				{span: span{0, 6}, loose: true},
				rolled(6, 12),
			},
			lost: []span{{5, 8}},
		}),
		Entry("a count across a gap from a data pointer that a roll started", lostRoot{
			index: []part{opened(0, 4), opened(6, 14)},
			data: []part{
				opened(0, 2),
				{span: span{2, 7}, rolled: true, loose: true},
				rolled(7, 14),
			},
			lost: []span{{6, 9}},
		}, span{0, 2}),
		Entry("a block that ends by chance where a count from a gap does", lostRoot{
			index: []part{opened(0, 2), opened(4, 12)},
			data: []part{
				{span: span{3, 6}, loose: true},
				rolled(6, 12),
			},
			lost: []span{{5, 7}},
		}),
		Entry(
			"a lost first stamp, where a delete took the data before a roll",
			lostRoot{
				index: []part{opened(0, 6)},
				data:  []part{opened(0, 2), rolled(3, 6)},
				lost:  []span{{2, 3}},
			},
			span{0, 2},
		),
		Entry("a data pointer past the end of a short index file", lostRoot{
			index: []part{opened(0, 4), rolled(4, 8)},
			data:  []part{opened(0, 3), opened(3, 8)},
			short: 1,
		}, span{0, 3}),
		Entry("a data pointer across the end of a short index file", lostRoot{
			index: []part{opened(0, 4), rolled(4, 8)},
			data:  []part{opened(0, 8)},
			short: 1,
		}, span{0, 3}),
	)

	It(
		"Should keep each sample that a stamp provably times, and none at the stamp of "+
			"another, for each way to lose stamps of a small root",
		func() {
			const n = 5
			indexes := [][]part{{opened(0, n)}}
			for at := 1; at < n; at++ {
				indexes = append(
					indexes,
					[]part{opened(0, at), opened(at, n)},
					[]part{opened(0, at), rolled(at, n)},
				)
			}
			// datas are the ways to cut the samples into up to three pointers.
			var datas [][]part
			for _, first := range []part{
				opened(0, n), opened(1, n), rolled(1, n), early(1, n),
			} {
				datas = append(datas, []part{first})
			}
			for q := 0; q < len(datas); q++ {
				d := datas[q]
				last := len(d) - 1
				if last == 2 {
					break
				}
				for at := d[last].from + 1; at < n; at++ {
					before := slices.Clone(d)
					before[last].to = at
					add := func(next part) {
						datas = append(datas, append(slices.Clone(before), next))
					}
					for from := at; from < min(at+2, n); from++ {
						add(opened(from, n))
						add(rolled(from, n))
						if from > at {
							add(early(from, n))
						}
					}
				}
			}
			for _, index := range indexes {
				for _, data := range datas {
					texts := []bool{false, true}
					if len(data) == 3 {
						// These roots are many, so they hold only fixed samples.
						texts = texts[:1]
					}
					for set := range 1 << n {
						l := lostRoot{index: index, data: data}
						for i := range n {
							if set&(1<<i) != 0 {
								l.lost = append(l.lost, span{i, i + 1})
							}
						}
						for _, l.text = range texts {
							for l.short = range min(index[0].to, 2) {
								if _, wrong := l.convert(); wrong != "" {
									Fail(wrong)
								}
							}
						}
					}
				}
			}
		},
	)
})
