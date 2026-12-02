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
	"context"
	"encoding/binary"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/encoding/json"
	xfs "github.com/synnaxlabs/x/io/fs"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// readStamps returns the stamps in the value of iter.
func readStamps(iter *unary.Iterator) []telem.TimeStamp {
	stamps := []telem.TimeStamp{}
	for s := range iter.Value().Series() {
		for k := range int(s.Len()) {
			ts := binary.LittleEndian.Uint64(s.At(k))
			stamps = append(stamps, xmath.Reinterpret[telem.TimeStamp](ts))
		}
	}
	return stamps
}

var _ = Describe("Seek bounds check", func() {
	DescribeTable("Should read in the bounds and on the seek's side on the move after "+
		"a seek, also after a seek that fails",
		func(
			ctx SpecContext,
			bounds telem.TimeRange,
			seek func(*unary.Iterator, context.Context, telem.TimeStamp) bool,
			ts telem.TimeStamp,
			move func(*unary.Iterator, context.Context, telem.TimeSpan) bool,
			read []telem.TimeStamp,
		) {
			db := MustOpen(unary.Open(ctx, unary.Config{
				FS:        xfs.NewMem(),
				MetaCodec: json.Codec,
				Channel: channel.Channel{
					Key:      1,
					DataType: telem.TimestampT,
					IsIndex:  true,
					Index:    1,
				},
				Instrumentation: PanicLogger(),
			}))
			for _, s := range []telem.TimeStamp{10, 20} {
				Expect(unary.Write(
					ctx,
					db,
					s*telem.SecondTS,
					telem.NewSeriesSecondsTSV(s, s+1, s+2, s+3, s+4),
				)).To(Succeed())
			}
			iter := MustOpen(db.OpenIterator(unary.IteratorConfig{
				Bounds: telem.TimeRangeMax,
			}))
			iter.SetBounds(bounds)
			// The iterator holds the first domain, so a seek that fails must not read
			// from it.
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			seek(iter, ctx, ts)
			move(iter, ctx, telem.Second)
			Expect(iter.Error()).To(Succeed())
			Expect(readStamps(iter)).To(Equal(read))
			view := iter.View()
			Expect(view.Start >= bounds.Start && view.End <= bounds.End).To(
				BeTrue(),
				"view %v outside %v",
				view,
				bounds,
			)
		},
		Entry(
			"SeekGE before the bounds, in a domain, then Next",
			(11*telem.SecondTS).Range(13*telem.SecondTS),
			(*unary.Iterator).SeekGE,
			5*telem.SecondTS,
			(*unary.Iterator).Next,
			[]telem.TimeStamp{11 * telem.SecondTS},
		),
		Entry(
			"SeekLE after the bounds, in a domain, then Prev",
			(11*telem.SecondTS).Range(13*telem.SecondTS),
			(*unary.Iterator).SeekLE,
			18*telem.SecondTS,
			(*unary.Iterator).Prev,
			[]telem.TimeStamp{12 * telem.SecondTS},
		),
		Entry(
			"SeekLE inside a domain, then Next",
			telem.TimeRangeMax,
			(*unary.Iterator).SeekLE,
			12*telem.SecondTS+500*telem.MillisecondTS,
			(*unary.Iterator).Next,
			[]telem.TimeStamp{13 * telem.SecondTS},
		),
		Entry(
			"SeekGE inside a domain, then Prev",
			telem.TimeRangeMax,
			(*unary.Iterator).SeekGE,
			11*telem.SecondTS+500*telem.MillisecondTS,
			(*unary.Iterator).Prev,
			[]telem.TimeStamp{11 * telem.SecondTS},
		),
		Entry(
			"SeekGE in the gap between domains, then Next",
			telem.TimeRangeMax,
			(*unary.Iterator).SeekGE,
			16*telem.SecondTS,
			(*unary.Iterator).Next,
			[]telem.TimeStamp{20 * telem.SecondTS},
		),
		Entry(
			"SeekLE in the gap between domains, then Prev",
			telem.TimeRangeMax,
			(*unary.Iterator).SeekLE,
			17*telem.SecondTS,
			(*unary.Iterator).Prev,
			[]telem.TimeStamp{14 * telem.SecondTS},
		),
		Entry(
			"SeekLE before every domain, then Prev",
			telem.TimeRangeMax,
			(*unary.Iterator).SeekLE,
			5*telem.SecondTS,
			(*unary.Iterator).Prev,
			[]telem.TimeStamp{},
		),
		Entry(
			"SeekGE after every domain, then Next",
			telem.TimeRangeMax,
			(*unary.Iterator).SeekGE,
			30*telem.SecondTS,
			(*unary.Iterator).Next,
			[]telem.TimeStamp{},
		),
	)
})
