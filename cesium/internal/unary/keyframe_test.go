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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Iterator SeekKeyframe", func() {
	// newVideo returns the store of a video channel with one frame per second from
	// second 1. K in frames is a keyframe, f is another frame, x is a second that the
	// clock holds and the channel does not, and | starts a range of the channel.
	newVideo := func(frames string) *store {
		GinkgoHelper()
		stamps := seconds(telem.SecondTS, len(strings.ReplaceAll(frames, "|", "")))
		clock := newClock(1)
		clock.write(stamps, telem.NewSeries(stamps))
		video := newData(2, telem.VideoT, clock)
		var (
			held []telem.TimeStamp
			data []byte
		)
		end := func() {
			if len(held) > 0 {
				video.write(held, telem.Series{DataType: telem.VideoT, Data: data})
			}
			held, data = nil, nil
		}
		for _, f := range frames {
			if f == '|' {
				end()
				continue
			}
			stamp := stamps[0]
			stamps = stamps[1:]
			if f == 'x' {
				end()
				continue
			}
			sample := telem.EncodeVideoSample(telem.VideoSample{
				Codec: telem.VideoCodecH264, Keyframe: f == 'K', Data: []byte{0, 0, 1},
			})
			held = append(held, stamp)
			data = append(data, telem.MarshalVariableSample(sample)...)
		}
		end()
		return video
	}
	open := func(video *store, bounds telem.TimeRange) *unary.Iterator {
		GinkgoHelper()
		return MustOpen(video.OpenIterator(unary.IteratorConfig{Bounds: bounds}))
	}

	// Each digit of want is the second of the keyframe that a seek to that second
	// finds, and - is a seek that finds none.
	DescribeTable(
		"Should move the view to the last keyframe from which every frame up "+
			"to the time is there",
		func(ctx SpecContext, frames, want string) {
			i := open(newVideo(frames), telem.TimeRangeMax)
			for n, w := range want {
				ts := telem.TimeStamp(n+1) * telem.SecondTS
				Expect(i.SeekKeyframe(ctx, ts)).To(Equal(w != '-'), "second %d", n+1)
				Expect(i.Error()).To(Succeed())
				key := ts
				if w != '-' {
					key = telem.TimeStamp(w-'0') * telem.SecondTS
				}
				Expect(i.View()).To(Equal(key.SpanRange(0)), "second %d", n+1)
			}
		},
		Entry("in one range", "KffKf", "11144"),
		Entry("before the first keyframe", "ffKf", "--33"),
		Entry("over ranges with no frame missing between them", "Kf|ff|f|Kf",
			"1111166"),
		Entry("past a missing frame", "KffxffKf", "1111--77"),
		Entry("past a range with no keyframe", "ff|fK", "---4"),
	)

	It("Should find no keyframe before the bounds", func(ctx SpecContext) {
		i := open(newVideo("KffKf"), (2 * telem.SecondTS).Range(6*telem.SecondTS))
		Expect(i.SeekKeyframe(ctx, 3*telem.SecondTS)).To(BeFalse())
		Expect(i.SeekKeyframe(ctx, 5*telem.SecondTS)).To(BeTrue())
		Expect(i.View()).To(Equal((4 * telem.SecondTS).SpanRange(0)))
	})

	DescribeTable(
		"Should stop on a fault until the next seek",
		func(ctx SpecContext, fail func(*Source)) {
			video := newVideo("Kf|ff")
			i := open(video, telem.TimeRangeMax)
			video.src.Reset()
			fail(video.src)
			Expect(i.SeekKeyframe(ctx, 4*telem.SecondTS)).To(BeFalse())
			Expect(i.Error()).To(MatchError(fstestutil.ErrFault))
			Expect(i.SeekKeyframe(ctx, 4*telem.SecondTS)).To(BeTrue())
			Expect(i.Error()).To(Succeed())
			Expect(i.View()).To(Equal(telem.SecondTS.SpanRange(0)))
		},
		// The first move and the first reader are those of the SeekLE.
		Entry("in the step to the range before", func(s *Source) { s.FailMove = 2 }),
		Entry("in the read of a range", func(s *Source) { s.FailReader = 2 }),
	)

	It("Should fail once closed", func(ctx SpecContext) {
		i := MustSucceed(newVideo("K").OpenIterator(unary.IteratorConfig{
			Bounds: telem.TimeRangeMax,
		}))
		Expect(i.Close()).To(Succeed())
		Expect(i.SeekKeyframe(ctx, telem.SecondTS)).To(BeFalse())
		Expect(i.Error()).To(MatchError(unary.ErrIteratorClosed))
	})

	It("Should stop on a channel that is not video", func(ctx SpecContext) {
		clock := newClock(1)
		stamps := seconds(telem.SecondTS, 2)
		clock.write(stamps, telem.NewSeries(stamps))
		data := newData(2, telem.Int64T, clock)
		data.write(stamps, counted(1, 2))
		i := MustSucceed(data.OpenIterator(unary.IteratorConfig{
			Bounds: telem.TimeRangeMax,
		}))
		Expect(i.SeekKeyframe(ctx, 2*telem.SecondTS)).To(BeFalse())
		Expect(i.Error()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(HavePrefix(
				"channel <2>: cannot seek a keyframe in a channel of type int64",
			)),
		))
		Expect(i.Close()).To(MatchError(validate.ErrValidation))
	})
})
