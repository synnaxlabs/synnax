// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert

import (
	"cmp"
	"maps"
	"slices"
	"sort"

	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// compareBytes orders pointers by their place in the old data files.
func compareBytes(a, b pointer) int {
	return cmp.Or(
		cmp.Compare(a.file, b.file),
		cmp.Compare(a.offset, b.offset),
		cmp.Compare(a.size, b.size),
	)
}

func compareStart(a, b pointer) int { return cmp.Compare(a.start, b.start) }

// byBytes returns the positions of ptrs in the order of their bytes.
func byBytes(ptrs []pointer) []int {
	order := make([]int, len(ptrs))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int {
		return compareBytes(ptrs[a], ptrs[b])
	})
	return order
}

// sharesBytes reports whether a and b hold bytes of one file in common.
func sharesBytes(a, b pointer) bool {
	return a.file == b.file && a.offset < b.offset+b.size && b.offset < a.offset+a.size
}

// clashes returns the positions in ptrs, which rise in start, of the pointers that
// share time or bytes with another one.
func clashes(ptrs []pointer) []int {
	clash := set.New[int]()
	for i, last := 1, 0; i < len(ptrs); i++ {
		if ptrs[i].start < ptrs[last].end {
			clash.Add(i, last)
		}
		if ptrs[i].end > ptrs[last].end {
			last = i
		}
	}
	last := -1
	for _, i := range byBytes(ptrs) {
		p := ptrs[i]
		if p.size == 0 {
			continue
		}
		if last >= 0 && ptrs[last].file == p.file {
			if p.offset < ptrs[last].offset+ptrs[last].size {
				clash.Add(i, last)
			}
			if p.offset+p.size <= ptrs[last].offset+ptrs[last].size {
				continue
			}
		}
		last = i
	}
	return slices.Sorted(maps.Keys(clash))
}

// older returns the positions of clash, as clashes returns them for ptrs, of the
// pointers that hold the time and the bytes of others that start after them, each with
// the positions of those. Only a delete of the old layout leaves such a piece of a
// pointer, so the one that holds it is from before that delete.
func older(ptrs []pointer, clash []int) map[int][]int {
	pieces := make(map[int][]int)
	for n, i := range clash {
		p := ptrs[i]
		for _, j := range clash[n+1:] {
			q := ptrs[j]
			if q.start >= p.end {
				break
			}
			if q.size > 0 && q.file == p.file && q.start != p.start &&
				q.offset > p.offset && q.end <= p.end &&
				q.offset+q.size <= p.offset+p.size {
				pieces[i] = append(pieces[i], j)
			}
		}
	}
	return pieces
}

// outside returns the parts of tr that no range of held covers. held rises, and its
// ranges share no time.
func outside(held []telem.TimeRange, tr telem.TimeRange) []telem.TimeRange {
	var parts []telem.TimeRange
	i := sort.Search(len(held), func(i int) bool { return held[i].End > tr.Start })
	for ; i < len(held) && held[i].Start < tr.End; i++ {
		if tr.Start < held[i].Start {
			parts = append(parts, telem.TimeRange{Start: tr.Start, End: held[i].Start})
		}
		tr.Start = held[i].End
	}
	if tr.Start < tr.End {
		parts = append(parts, tr)
	}
	return parts
}

// outsideAll returns the parts of trs that no range of held covers.
func outsideAll(held, trs []telem.TimeRange) []telem.TimeRange {
	parts := make([]telem.TimeRange, 0, len(trs))
	for _, tr := range trs {
		parts = append(parts, outside(held, tr)...)
	}
	return parts
}

// claim adds trs, which share no time with held, to held, and keeps it in order.
func claim(held, trs []telem.TimeRange) []telem.TimeRange {
	for _, tr := range trs {
		at := sort.Search(
			len(held),
			func(i int) bool { return held[i].Start > tr.Start },
		)
		held = slices.Insert(held, at, tr)
	}
	return held
}

// shares returns the time ranges that each pointer of clash, positions in ptrs, keeps.
// Of two in one file that share time, the one whose bytes end last keeps it, since the
// old layout only appends to a file, and then the longer one. Of two in two files,
// neither keeps it: the old layout also fills a file with room before the newest one. A
// pointer with no samples keeps what the others leave.
func shares(ptrs []pointer, clash []int) map[int][]telem.TimeRange {
	order := slices.Clone(clash)
	slices.SortStableFunc(order, func(i, j int) int {
		a, b := ptrs[i], ptrs[j]
		return cmp.Or(
			cmp.Compare(min(b.size, 1), min(a.size, 1)),
			cmp.Compare(a.file, b.file),
			cmp.Compare(b.offset+b.size, a.offset+a.size),
			cmp.Compare(b.size, a.size),
		)
	})
	var (
		files []uint16
		// held is the time that the pointers of each file claim.
		held = make(map[uint16][]telem.TimeRange)
		kept = make(map[int][]telem.TimeRange, len(order))
		rest []telem.TimeRange
	)
	for _, i := range order {
		p := ptrs[i]
		if p.size == 0 {
			break
		}
		if len(files) == 0 || files[len(files)-1] != p.file {
			files = append(files, p.file)
		}
		kept[i] = outside(held[p.file], p.timeRange())
		held[p.file] = claim(held[p.file], kept[i])
	}
	for _, f := range files {
		rest = claim(rest, outsideAll(rest, held[f]))
	}
	for _, i := range order {
		p := ptrs[i]
		if p.size == 0 {
			kept[i] = outside(rest, p.timeRange())
			rest = claim(rest, kept[i])
			continue
		}
		for _, f := range files {
			if f != p.file {
				kept[i] = outsideAll(held[f], kept[i])
			}
		}
	}
	return kept
}

// outerBytes returns ptrs in the order of their bytes, without the ones whose bytes
// another one holds too, so that both the offsets and the ends rise within a file.
func outerBytes(ptrs []pointer) []pointer {
	out := slices.Clone(ptrs)
	slices.SortFunc(out, compareBytes)
	n := 0
	for _, p := range out {
		for n > 0 && sharesBytes(out[n-1], p) && out[n-1].offset == p.offset {
			// The longer of two with one offset comes last.
			n--
		}
		if n == 0 || out[n-1].file != p.file ||
			out[n-1].offset+out[n-1].size < p.offset+p.size {
			out[n] = p
			n++
		}
	}
	return out[:n]
}
