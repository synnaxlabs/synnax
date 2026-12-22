// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package split_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

func oldSplit(fr framer.Frame, at telem.TimeStamp) (before, after framer.Frame) {
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		s := fr.RawSeriesAt(i)
		n := int(s.Len())
		stamps, ok := fr.Time(i)
		if !ok || int(stamps.Len()) < n {
			before = before.Append(key, s)
			continue
		}
		pos := sort.Search(n, func(j int) bool {
			return stamps.ValueAt[telem.TimeStamp](j) >= at
		})
		switch pos {
		case 0:
			after = after.Append(key, s)
		case n:
			before = before.Append(key, s)
		default:
			offset := pos * int(s.DataType.Density())
			if s.DataType.IsVariable() {
				offset = 0
				for range pos {
					_, n := telem.UnmarshalVariableSample(s.Data[offset:])
					offset += n
				}
			}
			head, tail := s, s
			head.Data, tail.Data = s.Data[:offset:offset], s.Data[offset:]
			head.TimeRange.End = min(s.TimeRange.End, at)
			tail.TimeRange.Start = max(s.TimeRange.Start, at)
			tail.Alignment = s.Alignment.AddSamples(uint32(pos))
			before, after = before.Append(key, head), after.Append(key, tail)
		}
	}
	return before, after
}

func oldLayer(fr framer.Frame) (now, later framer.Frame, next telem.TimeStamp) {
	next = telem.TimeStampMax
	seen := make(set.Set[channel.Key], fr.Count())
	for key, s := range fr.Entries() {
		if seen.Contains(key) {
			next = min(next, s.TimeRange.Start)
		}
		seen.Add(key)
	}
	if next == telem.TimeStampMax {
		return fr, framer.Frame{}, next
	}
	if now, later = oldSplit(fr, next); now.Count() == 0 {
		return fr, framer.Frame{}, telem.TimeStampMax
	}
	return now, later, next
}

func byKey(fr framer.Frame) map[channel.Key][]telem.Series {
	out := make(map[channel.Key][]telem.Series)
	for key, s := range fr.Entries() {
		if len(s.Data) == 0 {
			continue
		}
		s.Data = slices.Clone(s.Data)
		out[key] = append(out[key], s)
	}
	// The series with no stamps of a channel come before its timed ones in a new layer.
	for _, series := range out {
		slices.SortFunc(series, func(a, b telem.Series) int {
			return strings.Compare(fmt.Sprintf("%#v", a), fmt.Sprintf("%#v", b))
		})
	}
	return out
}

// Scratch: the old code against the new one, on the same frames.
var _ = Describe("Old layers", func() {
	It("gives the same cycles", func() {
		r := rand.New(rand.NewPCG(3, 4))
		keys := set.New[channel.Key](1, 2, 11, 12, 13, 14)
		cut, many, loose, last := 0, 0, 0, 0
		defer func() { GinkgoWriter.Println(last); fmt.Println("LAST differs", last) }()
		for range 20000 {
			var fr framer.Frame
			for c := range uint32(1 + r.IntN(3)) {
				clock := channel.Key(1 + c)
				stamp, number := telem.TimeStamp(r.IntN(6)), uint32(r.IntN(3))
				for range r.IntN(6) {
					n := r.IntN(5)
					stamps := make([]telem.TimeStamp, n)
					for i := range stamps {
						stamps[i] = stamp
						stamp += telem.TimeStamp(r.IntN(4))
					}
					tr := telem.TimeRange{Start: stamp, End: stamp}
					if n > 0 {
						tr = telem.TimeRange{Start: stamps[0], End: stamps[n-1] + 1}
					}
					times := at(telem.NewSeries(stamps), clock, number)
					times.TimeRange = tr
					for d := range r.IntN(3) {
						var s telem.Series
						if r.IntN(3) == 0 {
							text := make([]string, n)
							for i := range text {
								text[i] = string(rune('a' + i))
							}
							s = telem.NewSeries(text)
						} else {
							v := make([]int32, n)
							for i := range v {
								v[i] = int32(number) + int32(i)
							}
							s = telem.NewSeries(v)
						}
						s = at(s, clock, number)
						s.TimeRange = tr
						if r.IntN(12) == 0 {
							s.Clock = 0
							loose++
						}
						fr = fr.Append(channel.Key(11+2*c+uint32(d)), s)
					}
					if r.IntN(15) != 0 {
						fr = fr.Append(clock, times)
					}
					number += uint32(n + r.IntN(2))
				}
			}
			all := make(set.Set[channel.Key])
			for key := range fr.Entries() {
				all.Add(key)
			}
			_ = keys
			var in framer.Frame
			for key, s := range fr.Entries() {
				if len(s.Data) > 0 {
					in = in.Append(key, s)
				}
			}
			if in.Count() == 0 {
				continue
			}
			l, k := split.NewLayers(fr, all), 0
			for {
				now, later, next := oldLayer(in)
				got, gotNext, ok := l.Next()
				Expect(ok).To(BeTrue())
				if gotNext != next &&
					(later.Count() > 0 || gotNext != telem.TimeStampMax) {
					show := func(name string, f framer.Frame) {
						fmt.Println("DBG", name)
						for key, s := range f.Entries() {
							fmt.Println(
								"DBG   ",
								key,
								s.DataType,
								"len",
								s.Len(),
								"clock",
								s.Clock,
								"a",
								s.Alignment,
								s.TimeRange.Start,
								s.TimeRange.End,
								s.Data,
							)
						}
					}
					fmt.Println(
						"DBG k",
						k,
						"old next",
						int64(next),
						"new next",
						int64(gotNext),
					)
					show("frame", fr)
					show("in", in)
					show("now", now)
					show("later", later)
					show("got", got)
				}
				if later.Count() > 0 {
					Expect(gotNext).To(Equal(next))
				} else if gotNext != next {
					Expect(gotNext).To(Equal(telem.TimeStampMax))
					last++
				}
				Expect(byKey(got)).To(Equal(byKey(now)))
				k++
				if later.Count() == 0 {
					break
				}
				in = later
			}
			_, _, ok := l.Next()
			Expect(ok).To(BeFalse())
			if k > 1 {
				cut++
			}
			many = max(many, k)
		}
		GinkgoWriter.Println(
			"frames with several cycles",
			cut,
			"most",
			many,
			"loose",
			loose,
		)
		Expect(cut).To(BeNumerically(">", 1000))
	})
})
