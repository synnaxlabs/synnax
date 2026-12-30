// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/engine"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Deletes", func() {
	early, later := telem.NewRangeSeconds(1, 5), telem.NewRangeSeconds(6, 9)

	It("Should join the deletes of one time, and keep the order of the others", func() {
		d := engine.NewDeletes()
		d.Track(channel.Keys{1, 2})
		Expect(d.Add(1, early, telem.TimeStampMax)).To(BeTrue())
		Expect(d.Add(2, early, telem.TimeStampMax)).To(BeTrue())
		Expect(d.Add(2, early, telem.TimeStampMax)).To(BeTrue())
		Expect(d.Add(1, later, telem.TimeStampMax)).To(BeTrue())
		Expect(d.Add(1, early, telem.TimeStampMax)).To(BeTrue())
		Expect(d.All()).To(Equal([]engine.Delete{
			{Channels: channel.Keys{1, 2}, TimeRange: early},
			{Channels: channel.Keys{1}, TimeRange: later},
			{Channels: channel.Keys{1}, TimeRange: early},
		}))
	})

	It("Should hold the lowest end of each channel with a delete", func() {
		d := engine.NewDeletes()
		d.Track(channel.Keys{1, 2})
		d.Add(1, later, 6)
		d.Add(1, early, 7)
		d.Add(2, early, telem.TimeStampMax)
		d.Add(3, early, 1)
		ends := d.Ends()
		d.Track(channel.Keys{2})
		Expect(d.Ends()).To(Equal(map[channel.Key]telem.TimeStamp{
			2: telem.TimeStampMax,
		}))
		Expect(ends).To(Equal(map[channel.Key]telem.TimeStamp{
			1: 6, 2: telem.TimeStampMax,
		}))
	})

	It("Should count each delete that it took", func() {
		d := engine.NewDeletes()
		d.Track(channel.Keys{1, 2})
		Expect(d.Count()).To(BeZero())
		Expect(d.Add(1, early, telem.TimeStampMax)).To(BeTrue())
		Expect(d.Add(2, early, telem.TimeStampMax)).To(BeTrue())
		Expect(d.Add(3, early, telem.TimeStampMax)).To(BeFalse())
		Expect(d.Count()).To(Equal(uint64(2)))
		d.Track(nil)
		Expect(d.Count()).To(Equal(uint64(2)))
	})

	It("Should leave out a channel that it does not track", func() {
		d := engine.NewDeletes()
		Expect(d.Add(1, early, telem.TimeStampMax)).To(BeFalse())
		Expect(d.All()).To(BeEmpty())
	})

	It("Should drop the deletes of a channel that it no longer tracks", func() {
		d := engine.NewDeletes()
		d.Track(channel.Keys{1, 2})
		Expect(d.Add(1, early, telem.TimeStampMax)).To(BeTrue())
		Expect(d.Add(2, early, telem.TimeStampMax)).To(BeTrue())
		Expect(d.Add(2, later, telem.TimeStampMax)).To(BeTrue())
		all := d.All()
		d.Track(channel.Keys{1})
		Expect(d.All()).To(Equal([]engine.Delete{
			{Channels: channel.Keys{1}, TimeRange: early},
		}))
		Expect(all).To(Equal([]engine.Delete{
			{Channels: channel.Keys{1, 2}, TimeRange: early},
			{Channels: channel.Keys{2}, TimeRange: later},
		}))
	})
})

var _ = Describe("EndAfter", func() {
	DescribeTable("Should return the end of what a delete left",
		func(ctx SpecContext, begin, end int64, expected telem.TimeStamp) {
			keys := here.CreateChannels(ctx, 1)
			w := MustOpen(here.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys: keys, Mode: framer.WriterModePersistOnly,
				ControlSubject: control.Subject{Name: "Recorder"},
			}))
			for _, second := range []int64{1, 2, 8} {
				MustSucceed(w.Write(framer.Frame{}.
					Append(w.Clocks()[keys[0]], telem.NewSeriesSecondsTSV(
						telem.TimeStamp(second),
					)).
					Append(keys[0], telem.NewSeriesV(second))))
			}
			MustSucceed2(w.Commit())
			Expect(w.Close()).To(Succeed())
			tr := telem.NewRangeSeconds(int(begin), int(end))
			Expect(here.Framer.DeleteTimeRange(ctx, keys, tr)).To(Succeed())
			Expect(engine.EndAfter(ctx, here.Channel, keys[0], tr)).To(Equal(expected))
		},
		Entry("of older samples", int64(0), int64(2), 8*telem.SecondTS+1),
		Entry("of the newest samples", int64(3), int64(9), 2*telem.SecondTS+1),
		Entry("of all samples", int64(0), int64(9), telem.TimeStamp(0)),
	)
})
