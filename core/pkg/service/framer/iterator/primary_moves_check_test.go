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

// Two sessions write moves_in, a channel with no index, in turn: the value i at i
// seconds, from 1 to 40. The second session also writes moves_beside, so its clock goes
// on past the samples of moves_in. moves_slow holds 100 times its second at 0.5 s, 10.5
// s, 20.5 s, and 30.5 s, on a clock of its own.
var _ = Describe(
	"Check: a calculation whose primary input moves between clocks",
	func() {
		const last = 40
		var (
			node        testutil.Node
			iteratorSvc *iterator.Service
			channelSvc  *channel.Service
			creator     calctestutil.Creator
			input, slow channel.Channel
		)
		open := func(
			ctx SpecContext,
			name string,
			start telem.TimeStamp,
			keys ...channel.Key,
		) *framer.Writer {
			GinkgoHelper()
			return MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          start,
				Sync:           new(true),
				Authorities:    []control.Authority{10},
				ControlSubject: control.Subject{Name: name, Key: name},
			}))
		}
		write := func(
			w *framer.Writer,
			ch channel.Channel,
			seconds []float64,
			scale float32,
		) {
			GinkgoHelper()
			values := make([]float32, len(seconds))
			for i, s := range seconds {
				values[i] = scale * float32(s)
			}
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
				[]telem.Series{
					telem.NewSeries(stampsAt(seconds...)),
					telem.NewSeries(values),
				},
			))).To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
		}
		create := func(ctx SpecContext, name string) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{Name: name, DataType: telem.Float32T}
			channeltestutil.Create(ctx, node.DB, channelSvc, &ch)
			return ch
		}
		BeforeEach(func(ctx SpecContext) {
			node = testutil.NewNode(ctx)
			iteratorSvc, channelSvc, creator.Calculation = openServices(ctx, node)
			creator.DB, creator.Channel = node.DB, channelSvc
			input, slow = create(ctx, "moves_in"), create(ctx, "moves_slow")
			beside := create(ctx, "moves_beside")
			w := open(ctx, "slow", secs(0.5), slow.Key())
			write(w, slow, []float64{0.5, 10.5, 20.5, 30.5}, 100)
			Expect(w.Close()).To(Succeed())
			ws := []*framer.Writer{
				open(ctx, "first", secs(1), input.Key()),
				open(ctx, "second", secs(1), input.Key(), beside.Key()),
			}
			at := 1.0
			for i, n := range []float64{7, 5, 1, 1, 9, 6, 11} {
				w := ws[i%2]
				Expect(w.SetAuthority(framer.WriterConfig{
					Authorities: []control.Authority{200},
				})).To(Succeed())
				write(w, input, span(at, at+n-1), 1)
				at += n
				if i%2 == 1 {
					write(w, beside, []float64{at - 0.5}, 1)
				}
				Expect(w.SetAuthority(framer.WriterConfig{
					Authorities: []control.Authority{10},
				})).To(Succeed())
			}
			Expect(at).To(Equal(float64(last + 1)))
			for _, w := range ws {
				Expect(w.Close()).To(Succeed())
			}
		})
		// samples returns the value of key at each stamp of fr, in order, and fails
		// when a
		// series of key has no stamps in fr for its alignments.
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
				from, to float64,
				chunk int64,
				step telem.TimeSpan,
				beside bool,
			) {
				double := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "moves_double",
					DataType:   telem.Float32T,
					Expression: "return moves_in * 2",
				}))
				nested := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "moves_nested",
					DataType:   telem.Float32T,
					Expression: "return moves_double + 1",
				}))
				joined := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "moves_joined",
					DataType:   telem.Float32T,
					Expression: "return moves_in + moves_slow",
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
				if beside {
					want[input.Key()] = func(s float64) float32 { return float32(s) }
				}
				keys := make(channel.Keys, 0, len(want))
				for key := range want {
					keys = append(keys, key)
				}
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      keys,
					Bounds:    telem.TimeRange{Start: secs(from), End: secs(to)},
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
				seconds := span(from, min(to-1, last))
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
			Entry("in one step", 1.0, 100.0, int64(0), telem.TimeSpanMax, false),
			Entry("in one step beside the input", 1.0, 100.0, int64(0),
				telem.TimeSpanMax, true),
			Entry("in chunks", 1.0, 100.0, int64(4), iterator.AutoSpan, false),
			Entry("in chunks beside the input", 1.0, 100.0, int64(4),
				iterator.AutoSpan, true),
			Entry("in steps of 3 seconds", 1.0, 100.0, int64(0), 3*telem.Second, false),
			Entry(
				"from inside of a turn",
				10.0,
				100.0,
				int64(4),
				iterator.AutoSpan,
				false,
			),
			Entry("over the turns of one sample", 12.0, 16.0, int64(0),
				telem.TimeSpanMax, true),
		)
	},
)
