// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Two sessions write turns_in, a channel with an index, in turn: the value i at i
// seconds, from 1 to 40. In a grouped case, the second session writes turns_in in one
// time group with turns_beside, whose index is the clock of the group. turns_slow holds
// 100 times its second at 0.5 s, 10.5 s, 20.5 s, and 30.5 s, on an index of its own.
var _ = Describe(
	"Check: a calculation whose indexed primary input changes writers",
	func() {
		const last = 40
		var (
			node                testutil.Node
			iteratorSvc         *iterator.Service
			channelSvc          *channel.Service
			creator             calctestutil.Creator
			input, slow, beside channel.Channel
		)
		// create creates the channel name with an index of its own.
		create := func(ctx SpecContext, name string) channel.Channel {
			GinkgoHelper()
			index := channel.Channel{
				Name: name + "_time", DataType: telem.TimestampT, IsIndex: true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &index)
			ch := channel.Channel{
				Name: name, DataType: telem.Float32T, LocalIndex: index.LocalKey,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &ch)
			return ch
		}
		open := func(
			ctx SpecContext,
			name string,
			start telem.TimeStamp,
			groups []channel.Keys,
			keys ...channel.Key,
		) *framer.Writer {
			GinkgoHelper()
			return MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          start,
				Sync:           new(true),
				TimeGroups:     groups,
				Authorities:    []control.Authority{10},
				ControlSubject: control.Subject{Name: name, Key: name},
			}))
		}
		// write writes scale times the second to each of data at seconds, whose stamps
		// go to index, and commits.
		write := func(
			w *framer.Writer,
			index channel.Key,
			seconds []float64,
			scale float32,
			data ...channel.Key,
		) {
			GinkgoHelper()
			values := make([]float32, len(seconds))
			for i, s := range seconds {
				values[i] = scale * float32(s)
			}
			fr := frame.NewUnary(index, telem.NewSeries(stampsAt(seconds...)))
			for _, key := range data {
				fr = fr.Append(key, telem.NewSeries(values))
			}
			Expect(w.Write(fr)).To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
		}
		BeforeEach(func(ctx SpecContext) {
			node = testutil.NewNode(ctx)
			iteratorSvc, channelSvc, creator.Calculation = openServices(ctx, node)
			creator.DB, creator.Channel = node.DB, channelSvc
			input, slow = create(ctx, "turns_in"), create(ctx, "turns_slow")
			beside = create(ctx, "turns_beside")
			w := open(ctx, "slow", secs(0.5), nil, slow.Index(), slow.Key())
			write(w, slow.Index(), []float64{0.5, 10.5, 20.5, 30.5}, 100, slow.Key())
			Expect(w.Close()).To(Succeed())
		})
		// turns writes the turns of the two sessions.
		turns := func(ctx SpecContext, grouped bool) {
			GinkgoHelper()
			first := open(ctx, "first", secs(1), nil, input.Index(), input.Key())
			second, index, data := (*framer.Writer)(nil), input.Index(),
				[]channel.Key{input.Key()}
			if grouped {
				index, data = beside.Index(), []channel.Key{beside.Key(), input.Key()}
				second = open(ctx, "second", secs(1), []channel.Keys{data},
					index, beside.Key(), input.Key())
			} else {
				second = open(ctx, "second", secs(1), nil, index, input.Key())
			}
			at := 1.0
			for i, n := range []float64{7, 5, 1, 1, 9, 6, 11} {
				w := first
				if i%2 == 1 {
					w = second
				}
				Expect(w.SetAuthority(framer.WriterConfig{
					Authorities: []control.Authority{200},
				})).To(Succeed())
				if i%2 == 1 {
					write(w, index, span(at, at+n-1), 1, data...)
				} else {
					write(w, input.Index(), span(at, at+n-1), 1, input.Key())
				}
				at += n
				Expect(w.SetAuthority(framer.WriterConfig{
					Authorities: []control.Authority{10},
				})).To(Succeed())
			}
			Expect(at).To(Equal(float64(last + 1)))
			Expect(first.Close()).To(Succeed())
			Expect(second.Close()).To(Succeed())
		}
		// samples returns the value of key at each stamp of fr, in order, and fails
		// when
		// a series of key has no stamps in fr for its alignments.
		samples := func(fr framer.Frame, key channel.Key) ([]telem.TimeStamp, []float32) {
			GinkgoHelper()
			var (
				stamps []telem.TimeStamp
				values []float32
			)
			for _, d := range fr.Get(key).Series {
				if d.Len() == 0 {
					continue
				}
				Expect(d.Clock).ToNot(BeZero())
				bounds, found := d.AlignmentBounds(), false
				for _, t := range fr.Get(channel.Key(d.Clock)).Series {
					held := t.AlignmentBounds()
					if held.Lower > bounds.Lower || bounds.Upper > held.Upper {
						continue
					}
					from := int(bounds.Lower - held.Lower)
					stamps = append(
						stamps,
						t.Unmarshal[telem.TimeStamp]()[from:from+int(d.Len())]...,
					)
					found = true
					break
				}
				Expect(
					found,
				).To(BeTrue(), "no stamps for %v on clock %d", bounds, d.Clock)
				values = append(values, d.Unmarshal[float32]()...)
			}
			return stamps, values
		}

		DescribeTable(
			"Should give each value of the calculation at the stamp of its input",
			func(
				ctx SpecContext,
				grouped bool,
				chunk int64,
				step telem.TimeSpan,
				alone bool,
			) {
				turns(ctx, grouped)
				double := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "turns_double",
					DataType:   telem.Float32T,
					Expression: "return turns_in * 2",
				}))
				nested := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "turns_nested",
					DataType:   telem.Float32T,
					Expression: "return turns_double + 1",
				}))
				joined := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "turns_joined",
					DataType:   telem.Float32T,
					Expression: "return turns_in + turns_slow",
					Primary:    new(input.Key()),
				}))
				want := map[channel.Key]func(float64) float32{
					double.Key(): func(s float64) float32 { return float32(2 * s) },
					nested.Key(): func(s float64) float32 { return float32(2*s + 1) },
					joined.Key(): func(s float64) float32 {
						held := 10*float64(int((s-0.5)/10)) + 0.5
						return float32(s + 100*held)
					},
				}
				if alone {
					delete(want, double.Key())
					delete(want, nested.Key())
				}
				keys := make(channel.Keys, 0, len(want))
				for key := range want {
					keys = append(keys, key)
				}
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      keys,
					Bounds:    telem.TimeRange{Start: secs(1), End: secs(100)},
					ChunkSize: chunk,
				}))
				stamps := make(map[channel.Key][]telem.TimeStamp)
				values := make(map[channel.Key][]float32)
				Expect(iter.SeekFirst()).To(BeTrue())
				for iter.Next(step) {
					for _, key := range keys {
						t, v := samples(iter.Value(), key)
						stamps[key] = append(stamps[key], t...)
						values[key] = append(values[key], v...)
					}
				}
				Expect(iter.Error()).ToNot(HaveOccurred())
				Expect(iter.Close()).To(Succeed())
				seconds := span(1, last)
				for key, value := range want {
					expected := make([]float32, len(seconds))
					for i, s := range seconds {
						expected[i] = value(s)
					}
					Expect(values[key]).To(Equal(expected), "values of %d", key)
					Expect(stamps[key]).
						To(Equal(stampsAt(seconds...)), "stamps of %d", key)
				}
			},
			Entry("in one step", false, int64(0), telem.TimeSpanMax, false),
			Entry("in chunks", false, int64(4), iterator.AutoSpan, false),
			Entry("in steps of 3 seconds", false, int64(0), 3*telem.Second, false),
			Entry("in one step, with no other calculation", false, int64(0),
				telem.TimeSpanMax, true),
			Entry("in one step, grouped", true, int64(0), telem.TimeSpanMax, false),
			Entry("in chunks, grouped", true, int64(4), iterator.AutoSpan, false),
			Entry("in steps of 3 seconds, grouped", true, int64(0), 3*telem.Second,
				false),
		)
	},
)
