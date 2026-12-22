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
	"math"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// part is a stretch of samples in one writer session: from start, every step.
type part struct {
	start, step telem.TimeSpan
	count       int
}

// input is a channel whose value is its time in seconds.
type input []part

func (i input) stamps() []telem.TimeStamp {
	var out []telem.TimeStamp
	for _, p := range i {
		for n := range p.count {
			out = append(out, telem.TimeStamp(p.start+telem.TimeSpan(n)*p.step))
		}
	}
	return out
}

func toSeconds(
	ts telem.TimeStamp,
) float64 {
	return float64(ts) / float64(telem.SecondTS)
}

// held returns the value at or before ts, and false before the first sample.
func held(stamps []telem.TimeStamp, ts telem.TimeStamp) (float64, bool) {
	n, ok := slices.BinarySearch(stamps, ts)
	if !ok {
		n--
	}
	if n < 0 {
		return 0, false
	}
	return toSeconds(stamps[n]), true
}

var _ = Describe("Check: stored joins of two indexes", func() {
	create := func(
		ctx SpecContext, in input, perWrite int,
	) svcchannel.Channel {
		GinkgoHelper()
		index, channels := createIndexed(ctx, telem.Float64T)
		for _, p := range in {
			keys := svcchannel.Keys{index.Key(), channels[0].Key()}
			stamps := input{p}.stamps()
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start: stamps[0], Keys: keys,
			}))
			for c := range slices.Chunk(stamps, perWrite) {
				values := make([]float64, len(c))
				for i, ts := range c {
					values[i] = toSeconds(ts)
				}
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries(slices.Clone(c)), telem.NewSeries(values),
				}))).To(BeTrue())
			}
			Expect(w.Close()).To(Succeed())
		}
		return channels[0]
	}
	// verdict compares the samples of a read with the values by hand.
	verdict := func(
		got []telem.TimeStamp, values []float64, a, b []telem.TimeStamp,
		bounds telem.TimeRange,
	) (string, int) {
		within := func(all []telem.TimeStamp) []telem.TimeStamp {
			return slices.DeleteFunc(slices.Clone(all), func(ts telem.TimeStamp) bool {
				return ts < bounds.Start || ts >= bounds.End
			})
		}
		wrong, worst, example, foreign := 0, 0.0, "", 0
		for i, v := range values {
			x, okX := held(a, got[i])
			y, okY := held(b, got[i])
			_, inA := slices.BinarySearch(a, got[i])
			_, inB := slices.BinarySearch(b, got[i])
			if !inA && !inB {
				foreign++
			}
			off := math.Abs(v - x - y)
			if okX && okY && off < 1e-6 {
				continue
			}
			wrong++
			if off >= worst {
				worst, example = off, fmt.Sprintf(
					"at %.3f s %g for %g", toSeconds(got[i]), v, x+y,
				)
				if !okX || !okY {
					example = fmt.Sprintf(
						"at %.3f s %g before an input starts", toSeconds(got[i]), v,
					)
				}
			}
		}
		unique := len(slices.Compact(slices.Sorted(slices.Values(got))))
		return fmt.Sprintf(
			"%d values (inputs %d and %d), %d WRONG, worst %.3g (%s); stamps: %d of no input, %d twice, sorted %v",
			len(values),
			len(within(a)),
			len(within(b)),
			wrong,
			worst,
			example,
			foreign,
			len(got)-unique,
			slices.IsSorted(got),
		), wrong
	}

	DescribeTable("joins", func(ctx SpecContext, first, second input) {
		total := 0
		a, b := first.stamps(), second.stamps()
		for _, perWrite := range []int{1 << 20, 1} {
			chA := create(ctx, first, perWrite)
			chB := create(ctx, second, perWrite)
			calc := svcchannel.Channel{
				Name: UniqueChannelName(), DataType: telem.Float64T,
				Expression: "return " + chA.Name + " + " + chB.Name,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &calc)
			})).To(Succeed())
			calcIndex := svcchannel.Channel{
				Name:        calc.Name + "_time",
				LocalKey:    calc.LocalIndex,
				Leaseholder: calc.Leaseholder,
				DataType:    telem.TimestampT,
				IsIndex:     true,
			}
			for _, bounds := range []telem.TimeRange{
				{Start: 0, End: 100 * telem.SecondTS},
				{Start: 30 * telem.SecondTS, End: 50 * telem.SecondTS},
			} {
				note := func(reader, text string, wrong int) {
					total += wrong
					fmt.Fprintf(GinkgoWriter, "DUMP %s one-write %v from %v s: %s\n",
						reader, perWrite > 1, bounds.Start/telem.SecondTS, text)
				}
				iter := MustSucceed(
					framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
						Keys: svcchannel.Keys{
							calc.Key(),
							calc.Index(),
							chA.Key(),
							chB.Key(),
						},
						Bounds: bounds,
					}),
				)
				var (
					stamps     []telem.TimeStamp
					values     []float64
					rawA, rawB []float64
				)
				floats := func(fr svcframer.Frame, key svcchannel.Key, to *[]float64) {
					for _, s := range fr.Get(key).Series {
						*to = append(*to, s.Unmarshal[float64]()...)
					}
				}
				if iter.SeekFirst() {
					for iter.Next(svcframer.IteratorAutoSpan) {
						fr := iter.Value()
						for _, s := range fr.Get(calc.Index()).Series {
							stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
						}
						floats(fr, calc.Key(), &values)
						floats(fr, chA.Key(), &rawA)
						floats(fr, chB.Key(), &rawB)
					}
				}
				Expect(iter.Close()).To(Succeed())
				Expect(stamps).To(HaveLen(len(values)))
				text, wrong := verdict(stamps, values, a, b, bounds)
				note("iterator", text, wrong)
				if bounds.Start == 0 {
					fmt.Fprintf(GinkgoWriter, "DUMP inputs stored right: %v %v\n",
						len(rawA) == len(a), len(rawB) == len(b))
				}
				res := response(
					[]svcchannel.Channel{calc},
					[]svcchannel.Channel{calcIndex},
					svcframer.IteratorConfig{},
				)
				res.Bounds = bounds
				body, err := framer.NewCSVEncoder(ctx).Encode(res)
				if err != nil {
					fmt.Fprintln(GinkgoWriter, "DUMP csv error", err)
					continue
				}
				stamps, values = nil, nil
				for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
					cells := strings.Split(strings.TrimSpace(line), ",")
					ts, err := strconv.ParseInt(cells[0], 10, 64)
					if err != nil || len(cells) < 2 {
						continue
					}
					v, err := strconv.ParseFloat(cells[1], 64)
					if err != nil {
						continue
					}
					stamps, values = append(
						stamps,
						telem.TimeStamp(ts),
					), append(
						values,
						v,
					)
				}
				text, wrong = verdict(stamps, values, a, b, bounds)
				note("csv", text, wrong)
			}
		}
		Expect(total).To(BeZero())
	},
		Entry(
			"CASE control: the same stamps on two indexes",
			input{
				{telem.Second, telem.Second, 60},
			},
			input{{telem.Second, telem.Second, 60}},
		),
		Entry("CASE start: 100 Hz each, starts 5 ms apart",
			input{{telem.Second, 10 * telem.Millisecond, 6000}},
			input{{telem.Second + 5*telem.Millisecond, 10 * telem.Millisecond, 6000}}),
		Entry("CASE start 1 Hz: 1 Hz each, starts 5 ms apart",
			input{{telem.Second, telem.Second, 60}},
			input{{telem.Second + 5*telem.Millisecond, telem.Second, 60}}),
		Entry("CASE rates: 10 Hz + 50 Hz, one start",
			input{{telem.Second, 100 * telem.Millisecond, 600}},
			input{{telem.Second, 20 * telem.Millisecond, 3000}}),
		Entry("CASE rates: 50 Hz + 10 Hz, starts 5 ms apart",
			input{{telem.Second, 20 * telem.Millisecond, 3000}},
			input{{telem.Second + 5*telem.Millisecond, 100 * telem.Millisecond, 600}}),
		Entry("CASE late: 1 Hz each, the second starts 20 s later",
			input{{telem.Second, telem.Second, 60}},
			input{{21 * telem.Second, telem.Second, 40}}),
		Entry(
			"CASE gap: 1 Hz each, the second stopped from 21 s to 30 s",
			input{{telem.Second, telem.Second, 60}},
			input{
				{telem.Second, telem.Second, 20},
				{31 * telem.Second, telem.Second, 30},
			},
		),
		Entry("CASE early end: 1 Hz each, the second ends at 40 s",
			input{{telem.Second, telem.Second, 60}},
			input{{telem.Second, telem.Second, 40}}),
	)

	It("CONTROLS: one channel, and two channels of one index", func(ctx SpecContext) {
		index, channels := createIndexed(ctx, telem.Float64T, telem.Float64T)
		keys := svcchannel.Keys{index.Key(), channels[0].Key(), channels[1].Key()}
		stamps := input{{telem.Second, 100 * telem.Millisecond, 591}}.stamps()
		for _, half := range [][]telem.TimeStamp{stamps[:300], stamps[300:]} {
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start: half[0], Keys: keys,
			}))
			for c := range slices.Chunk(half, 7) {
				one, two := make([]float64, len(c)), make([]float64, len(c))
				for i, ts := range c {
					one[i], two[i] = toSeconds(ts), 1000*toSeconds(ts)
				}
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries(slices.Clone(c)),
					telem.NewSeries(one), telem.NewSeries(two),
				}))).To(BeTrue())
			}
			Expect(w.Close()).To(Succeed())
		}
		for name, form := range map[string]struct {
			expression string
			factor     float64
		}{
			"one channel":       {"return " + channels[0].Name + " * 2", 2},
			"two, of one index": {"return " + channels[0].Name + " + " + channels[1].Name, 1001},
		} {
			calc := svcchannel.Channel{
				Name: UniqueChannelName(), DataType: telem.Float64T,
				Expression: form.expression,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &calc)
			})).To(Succeed())
			for _, chunk := range []int64{0, 50} {
				iter := MustSucceed(
					framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
						Keys:   svcchannel.Keys{calc.Key(), calc.Index()},
						Bounds: readBounds, ChunkSize: chunk,
					}),
				)
				var got []telem.TimeStamp
				var values []float64
				Expect(iter.SeekFirst()).To(BeTrue())
				for iter.Next(svcframer.IteratorAutoSpan) {
					for _, s := range iter.Value().Get(calc.Index()).Series {
						got = append(got, s.Unmarshal[telem.TimeStamp]()...)
					}
					for _, s := range iter.Value().Get(calc.Key()).Series {
						values = append(values, s.Unmarshal[float64]()...)
					}
				}
				Expect(iter.Close()).To(Succeed())
				Expect(got).To(Equal(stamps))
				wrong := 0
				for i, v := range values {
					if math.Abs(v-form.factor*toSeconds(stamps[i])) > 1e-6 {
						wrong++
					}
				}
				fmt.Fprintf(
					GinkgoWriter,
					"DUMP control, %s, chunk %d: %d values, %d WRONG, stamps right\n",
					name,
					chunk,
					len(values),
					wrong,
				)
				Expect(wrong).To(BeZero())
			}
		}
	})
})
