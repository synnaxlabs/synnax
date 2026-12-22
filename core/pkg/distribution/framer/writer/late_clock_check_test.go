// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: old stamps after another writer gave its channels up", func() {
	var (
		host        testutil.Node
		index, data channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		host = testutil.NewNode(ctx)
		index, data = createClock(ctx, host, "late_clock")
	})
	open := func(
		ctx SpecContext,
		name string,
		start telem.TimeStamp,
		authority control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             channel.Keys{index, data},
			Start:            start,
			Authorities:      []control.Authority{authority},
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}))
	}
	frameOf := func(stamps []telem.TimeStamp, values ...int64) frame.Frame {
		return frame.NewMulti(
			channel.Keys{index, data},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		)
	}
	// store writes and commits fr, closes w, and returns the refusal of any of these.
	store := func(w *writer.Writer, fr frame.Frame) error {
		_, err := w.Write(fr)
		if err == nil {
			_, _, err = w.Commit()
		}
		return errors.Join(err, w.Close())
	}
	// stored returns the stored stamp of each stored value.
	stored := func(ctx SpecContext) map[int64]telem.TimeStamp {
		GinkgoHelper()
		fr := MustSucceed(host.Storage.TS.Read(
			ctx,
			telem.TimeRangeMax,
			cesium.ChannelKey(index),
			cesium.ChannelKey(data),
		))
		var (
			clock  = fr.Get(cesium.ChannelKey(index))
			stamps = make([]telem.TimeStamp, 0, clock.Len())
			values = make([]int64, 0, clock.Len())
		)
		for _, s := range clock.Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		for _, s := range fr.Get(cesium.ChannelKey(data)).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		Expect(stamps).To(HaveLen(len(values)))
		out := make(map[int64]telem.TimeStamp, len(values))
		for i, v := range values {
			out[v] = stamps[i]
		}
		return out
	}

	DescribeTable(
		"Should store a sample up to 90 minutes behind its arrival after the "+
			"last stamp of the writer that lost control, and refuse an older one",
		func(ctx SpecContext, ahead, behind telem.TimeSpan, moves bool) {
			now := telem.Now()
			first, last := now.Add(-3*telem.Hour), now.Add(ahead)
			holder := open(ctx, "holder", first, 100)
			next := open(ctx, "next", now.Add(-behind), 50)
			Expect(MustSucceed(holder.Write(
				frameOf([]telem.TimeStamp{first, last}, 1, 2),
			))).To(BeTrue())
			MustCommit(holder)
			Expect(holder.SetAuthority(writer.Config{
				Authorities: []control.Authority{1},
			})).To(Succeed())
			sent := telem.Now().Add(-behind)
			err := store(next, frameOf([]telem.TimeStamp{sent}, 3))
			Expect(holder.Close()).To(Succeed())
			want := map[int64]telem.TimeStamp{1: first, 2: last}
			if moves {
				want[3] = last + 1
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(err).To(MatchError(validate.ErrValidation))
			}
			Expect(stored(ctx)).To(Equal(want))
		},
		Entry("60 minutes and 1 second behind",
			telem.TimeSpan(0), telem.Hour+telem.Second, true),
		Entry("89 minutes behind", telem.TimeSpan(0), 89*telem.Minute, true),
		Entry("91 minutes behind", telem.TimeSpan(0), 91*telem.Minute, false),
		Entry("in time, after a writer 2 hours ahead",
			2*telem.Hour, telem.TimeSpan(0), true),
		Entry("89 minutes behind, after a writer 2 hours ahead",
			2*telem.Hour, 89*telem.Minute, true),
		Entry("91 minutes behind, after a writer 2 hours ahead",
			2*telem.Hour, 91*telem.Minute, false),
	)

	DescribeTable(
		"Should keep the stamps of a script that writes history, or refuse "+
			"it over stored samples, when it waited for a live writer that closed",
		func(ctx SpecContext, liveFor telem.TimeSpan, free bool) {
			now := telem.Now()
			liveFrom, liveTo := now.Add(-liveFor), now
			sent := make([]telem.TimeStamp, 3)
			for i := range sent {
				sent[i] = now.Add(-3 * telem.Hour).
					Add(telem.TimeSpan(i) * telem.Minute)
			}
			live := open(ctx, "live", liveFrom, 100)
			script := open(ctx, "script", sent[0], 50)
			Expect(MustSucceed(live.Write(
				frameOf([]telem.TimeStamp{liveFrom, liveTo}, 1, 2),
			))).To(BeTrue())
			MustCommit(live)
			Expect(live.Close()).To(Succeed())
			err := store(script, frameOf(sent, 10, 11, 12))
			got := stored(ctx)
			var out strings.Builder
			MustSucceed(fmt.Fprintf(&out, "live writer stored %s and %s\n",
				liveFrom, liveTo))
			for i, stamp := range sent {
				at, ok := got[int64(10+i)]
				if !ok {
					MustSucceed(fmt.Fprintf(&out, "sent %s: not stored\n", stamp))
					continue
				}
				MustSucceed(fmt.Fprintf(&out, "sent %s: stored at %s (%s later)\n",
					stamp, at, stamp.Span(at)))
			}
			MustSucceed(fmt.Fprintf(&out, "error of the script: %v", err))
			AddReportEntry("history", out.String())
			want := map[int64]telem.TimeStamp{1: liveFrom, 2: liveTo}
			if free {
				want[10], want[11], want[12] = sent[0], sent[1], sent[2]
			}
			Expect(got).To(Equal(want))
			if free {
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(err).To(MatchError(validate.ErrValidation))
			}
		},
		Entry("inside the time that the live writer stored", 4*telem.Hour, false),
		Entry(
			"in free time before the samples of the live writer",
			10*telem.Minute,
			true,
		),
	)
})
