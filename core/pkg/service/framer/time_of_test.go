// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"fmt"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Values at the stamps of a source", func() {
	create := func(ctx SpecContext, dt telem.DataType) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: UniqueChannelName(), DataType: dt}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	at := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	// openSource opens a writer of a new channel with default settings, commits the
	// sample of the channel at at(0), and returns the writer, a function that writes
	// the sample at at(i), and the channel.
	openSource := func(ctx SpecContext) (*framer.Writer, func(i int), channel.Channel) {
		GinkgoHelper()
		source := create(ctx, telem.Float64T)
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{source.Key()},
			Start:          at(0),
			ControlSubject: testSubject,
		}))
		write := func(i int) {
			GinkgoHelper()
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[source.Key()], source.Key()},
				[]telem.Series{telem.NewSeriesV(at(i)), telem.NewSeriesV(float64(i))},
			))).To(BeTrue())
		}
		write(0)
		MustCommit(w)
		return w, write, source
	}
	stored := func(ctx SpecContext, key channel.Key) int {
		GinkgoHelper()
		it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{key},
			Bounds: telem.TimeRangeMax,
		}))
		n := 0
		for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
			framer.IteratorAutoSpan,
		) {
			for _, s := range it.Value().Get(key).Series {
				n += int(s.Len())
			}
		}
		Expect(it.Close()).To(Succeed())
		return n
	}
	// openTimeOf opens a writer of keys at the stamps of source, with the default
	// settings, as every client does.
	openTimeOf := func(
		ctx SpecContext,
		source channel.Channel,
		keys ...channel.Key,
	) *framer.Writer {
		GinkgoHelper()
		return MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           keys,
			TimeOf:         source.Key(),
			Start:          at(0),
			ControlSubject: testSubject,
		}))
	}

	DescribeTable("Should refuse a write that the source has no samples for, and "+
		"store none of it", func(
		ctx SpecContext,
		times []telem.TimeStamp,
		message string,
	) {
		sw, _, source := openSource(ctx)
		data := create(ctx, telem.Float64T)
		w := openTimeOf(ctx, source, data.Key())
		fr := frame.NewUnary(data.Key(), telem.NewSeriesV[float64](1, 2))
		if times != nil {
			fr = fr.Append(w.Clocks()[data.Key()], telem.NewSeriesV(times...))
		}
		// The writer does not wait for a write, so its Close returns the refusal.
		MustSucceed(w.Write(fr))
		Expect(channelSvc.NameErrors(ctx, w.Close(), nil)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(HavePrefix(fmt.Sprintf("channel %q: ", data.Name))),
			MatchError(ContainSubstring(fmt.Sprintf(message, source.Name))),
		))
		Expect(sw.Close()).To(Succeed())
		Expect(stored(ctx, data.Key())).To(BeZero())
	},
		Entry("at the second time", []telem.TimeStamp{at(0), at(1)},
			"channel %q: has no stored sample at "+at(1).String()),
		Entry("with no time", nil,
			`has no time in the write. Add the "time" of each sample, as you read it `+
				"from the time_of channel: channel %q"),
	)

	It("Should store each value at the stamp that its write names", func(
		ctx SpecContext,
	) {
		sw, writeStamp, source := openSource(ctx)
		data, text := create(ctx, telem.Float64T), create(ctx, telem.StringT)
		const count = 40
		for i := 1; i < count; i++ {
			writeStamp(i)
		}
		MustCommit(sw)
		w := openTimeOf(ctx, source, data.Key(), text.Key())
		textAt := func(i int) string { return strconv.Itoa(i) + strings.Repeat("x", i%5) }
		// The values leave out two of three samples of the source.
		for i := 0; i < count; i += 3 {
			Expect(w.Write(frame.NewMulti(
				[]channel.Key{w.Clocks()[data.Key()], data.Key(), text.Key()},
				[]telem.Series{
					telem.NewSeriesV(at(i)),
					telem.NewSeriesV(float64(i)),
					telem.NewSeriesV(textAt(i)),
				},
			))).To(BeTrue())
		}
		Expect(w.Close()).To(Succeed())
		Expect(sw.Close()).To(Succeed())
		Expect(stored(ctx, data.Key())).To(Equal(14))
		for i := 0; i < count; i += 3 {
			it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   channel.Keys{data.Key(), text.Key()},
				Bounds: at(i).Range(at(i) + 1),
			}))
			Expect(it.SeekFirst() && it.Next(framer.IteratorAutoSpan)).To(BeTrue())
			fr := it.Value()
			Expect(fr.Get(data.Key()).Series).
				To(ConsistOf(MatchSeriesDataV(float64(i))), "value %d", i)
			Expect(fr.Get(text.Key()).Series).
				To(ConsistOf(MatchSeriesDataV(textAt(i))), "value %d", i)
			Expect(it.Close()).To(Succeed())
		}
	})
})
