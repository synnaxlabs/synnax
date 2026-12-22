// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// store holds one channel in a fake source, with ranges as the pointer log gives them.
type store struct {
	ch    channel.Channel
	src   *Source
	reads *unary.Reads
	// clock is the store of the clock, which is the store itself for an index.
	clock *store
}

func newStore(ins alamos.Instrumentation, ch channel.Channel, clock *store) *store {
	s := &store{
		ch:    ch,
		src:   &Source{Lowest: math.MaxInt64},
		reads: unary.NewReads(ins, ch),
		clock: clock,
	}
	if ch.IsIndex {
		s.clock = s
	}
	return s
}

func newClock(key channel.Key) *store {
	return newStore(PanicLogger(), channel.Channel{
		Key:      key,
		DataType: telem.TimestampT,
		IsIndex:  true,
		Index:    key,
	}, nil)
}

// newData returns the store of a channel of type dt on clock.
func newData(key channel.Key, dt telem.DataType, clock *store) *store {
	return newStore(
		PanicLogger(),
		channel.Channel{Key: key, DataType: dt, Index: clock.ch.Key},
		clock,
	)
}

// write adds a range of data whose samples take stamps, which the clock holds already
// when s is a data channel.
func (s *store) write(stamps []telem.TimeStamp, data telem.Series) {
	GinkgoHelper()
	s.writeFrom(stamps[0], stamps, data)
}

// writeFrom is write for a range that starts at start, at or before its first stamp.
func (s *store) writeFrom(
	start telem.TimeStamp,
	stamps []telem.TimeStamp,
	data telem.Series,
) {
	GinkgoHelper()
	n := uint32(len(s.src.Ranges)) + 1
	align := telem.NewAlignment(n, 0)
	if !s.ch.IsIndex {
		align = s.clock.alignmentOf(stamps[0])
	}
	s.src.Ranges = append(s.src.Ranges, Range{
		TimeRange: start.Range(stamps[len(stamps)-1] + 1),
		First:     stamps[0],
		Alignment: align,
		Clock:     s.clock.ch.Key,
		Location:  domain.Location{Segment: uint64(n)},
		Samples:   int64(len(stamps)),
		Data:      data.Data,
	})
}

// alignmentOf returns the alignment of the sample of s at stamp.
func (s *store) alignmentOf(stamp telem.TimeStamp) telem.Alignment {
	GinkgoHelper()
	for _, r := range s.src.Ranges {
		stamps := telem.Series{DataType: telem.TimestampT, Data: r.Data}.
			Unmarshal[telem.TimeStamp]()
		if i := slices.Index(stamps, stamp); i >= 0 {
			return r.Alignment.AddSamples(uint32(i))
		}
	}
	Fail("the clock does not hold " + stamp.String())
	return 0
}

// index returns the index of the clock of s.
func (s *store) index() *index.Domain {
	return &index.Domain{
		DB:              s.clock.src,
		Channel:         s.clock.ch,
		Instrumentation: PanicLogger(),
	}
}

// OpenIterator opens an iterator over s.
func (s *store) OpenIterator(cfg unary.IteratorConfig) (*unary.Iterator, error) {
	return s.reads.OpenIterator(s.src, s.index(), cfg)
}

// seconds returns count stamps, one per second from start.
func seconds(start telem.TimeStamp, count int) []telem.TimeStamp {
	stamps := make([]telem.TimeStamp, count)
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)*telem.SecondTS
	}
	return stamps
}

// counted returns the int64 samples from first up, one more each.
func counted(first int64, count int) telem.Series {
	values := make([]int64, count)
	for i := range values {
		values[i] = first + int64(i)
	}
	return telem.NewSeries(values)
}

var _ = Describe("Iterator at no range", func() {
	It("Should count from the view on the clock of the channel", func(
		ctx SpecContext,
	) {
		clock := newClock(1)
		data := newData(2, telem.Int64T, clock)
		clock.write(seconds(telem.SecondTS, 4), telem.NewSeries(
			seconds(telem.SecondTS, 4),
		))
		// The channel holds no range, so no range gives the iterator a clock.
		i := MustOpen(data.OpenIterator(unary.IteratorConfig{
			Bounds: telem.TimeRangeMax,
			Index:  clockIndexes{},
		}))
		Expect(i.SeekFirst(ctx)).To(BeFalse())
		i.MoveTo(ctx, telem.SecondTS)
		Expect(i.EndAfter(ctx, 2)).To(Equal(3 * telem.SecondTS))
		i.SetBounds((2 * telem.SecondTS).Range(3 * telem.SecondTS))
		Expect(i.EndAfter(ctx, 0)).To(Equal(3*telem.SecondTS + 1))
	})
})
