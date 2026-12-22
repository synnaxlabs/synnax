// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"fmt"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Each spec writes the value i at i seconds, from 1, to a channel with no index.
var _ = Describe(
	"Check: the last samples of a channel that moves between clocks",
	func() {
		var (
			node     disttestutil.Node
			channels *channel.Service
		)
		BeforeEach(func(ctx SpecContext) {
			node = disttestutil.NewNode(ctx)
			statuses := MustOpen(
				status.OpenService(ctx, status.ServiceConfig{DB: node.DB}),
			)
			groups := channeltestutil.OpenGroups(ctx, node.DB)
			channels = channeltestutil.OpenService(ctx, node, statuses, groups)
		})
		create := func(ctx SpecContext, dt telem.DataType) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: dt,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		seconds := func(first, last int) []telem.TimeStamp {
			out := make([]telem.TimeStamp, 0, last-first+1)
			for i := first; i <= last; i++ {
				out = append(out, telem.TimeStamp(i)*telem.SecondTS)
			}
			return out
		}
		// values returns the samples of dt, float64 or string, from first to last.
		values := func(dt telem.DataType, first, last int) telem.Series {
			floats := make([]float64, 0, last-first+1)
			strings := make([]string, 0, last-first+1)
			for i := first; i <= last; i++ {
				floats = append(floats, float64(i))
				strings = append(strings, strconv.Itoa(i))
			}
			if dt == telem.StringT {
				return telem.NewSeriesV(strings...)
			}
			return telem.NewSeries(floats)
		}
		open := func(
			ctx SpecContext,
			name string,
			start int,
			keys ...channel.Key,
		) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          seconds(start, start)[0],
				Sync:           new(true),
				Authorities:    []control.Authority{10},
				ControlSubject: control.Subject{Name: name, Key: name},
			}))
		}
		write := func(w *writer.Writer, first, last int, ch channel.Channel) {
			GinkgoHelper()
			fr := frame.NewUnary(
				w.Clocks[ch.Key()],
				telem.NewSeries(seconds(first, last)),
			).Append(ch.Key(), values(ch.DataType, first, last))
			Expect(w.Write(fr)).To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
		}
		expectSamples := func(
			data, stamps telem.Series,
			dt telem.DataType,
			first, last int,
		) {
			GinkgoHelper()
			Expect(stamps.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(first, last)))
			Expect(data.DataType).To(Equal(dt))
			Expect(data.Data).To(Equal(values(dt, first, last).Data))
		}
		// expectReads checks both reads of ch, which holds the samples from 1 to last,
		// at each second of ats.
		expectReads := func(
			ctx SpecContext,
			ch channel.Channel,
			last int,
			ats ...int,
		) {
			GinkgoHelper()
			d, t := MustSucceed2(
				calculation.LastSample(ctx, node.Framer, ch, telem.TimeStampMax),
			)
			expectSamples(d, t, ch.DataType, last, last)
			for _, at := range ats {
				By(fmt.Sprintf("reading at second %d", at))
				stamp := telem.TimeStamp(at) * telem.SecondTS
				d, t = MustSucceed2(calculation.LastSample(ctx, node.Framer, ch, stamp))
				if at <= 1 {
					Expect(d.Len()).To(BeZero())
					Expect(t.Len()).To(BeZero())
				} else {
					before := min(at-1, last)
					expectSamples(d, t, ch.DataType, before, before)
				}
				d, t = MustSucceed2(
					calculation.SamplesFrom(
						ctx,
						node.Framer,
						ch,
						stamp,
						telem.TimeStampMax,
					),
				)
				// The read can also return samples from before the one that at needs.
				first := last - int(t.Len()) + 1
				Expect(first).To(BeNumerically("<=", max(1, min(at, last))))
				if at >= last {
					Expect(first).To(Equal(last))
				}
				expectSamples(d, t, ch.DataType, first, last)
			}
		}

		DescribeTable(
			"Should pair each sample with its stamp when two sessions write the "+
				"channel in turn",
			func(ctx SpecContext, dt telem.DataType, turns ...int) {
				ch, other := create(ctx, dt), create(ctx, telem.Float64T)
				// The second session also writes other, so its clock has stamps that
				// the channel has no samples for.
				ws := []*writer.Writer{
					open(ctx, "first", 1, ch.Key()),
					open(ctx, "second", 1, ch.Key(), other.Key()),
				}
				lead := func(w *writer.Writer, auth control.Authority) {
					GinkgoHelper()
					Expect(w.SetAuthority(writer.Config{
						Authorities: []control.Authority{auth},
					})).To(Succeed())
				}
				at, ats := 1, make([]int, 0, 6+4*len(turns))
				ats = append(ats, 0, 1, 2)
				for i, n := range turns {
					w := ws[i%2]
					lead(w, 200)
					write(w, at, at+n-1, ch)
					at += n
					ats = append(ats, at-2, at-1, at, at+1)
					if i%2 == 1 {
						write(w, at, at, other)
					}
					lead(w, 10)
				}
				last := at - 1
				ats = append(ats, max(last-1024, 0), max(last-1023, 0), last/2)
				expectReads(ctx, ch, last, ats...)
				for _, w := range ws {
					Expect(w.Close()).To(Succeed())
				}
				expectReads(ctx, ch, last, ats...)
			},
			Entry("and it comes back", telem.Float64T, 12, 3, 5),
			Entry("one sample at a time", telem.Float64T,
				1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1),
			Entry("in turns of a few samples", telem.Float64T, 2, 4, 4, 10),
			Entry("and a step of the read ends inside of a turn", telem.Float64T,
				1500, 3, 700, 600),
			Entry("and a step of the read ends where a turn does", telem.Float64T,
				900, 1024, 1024),
			Entry("text, which the read takes one at a time", telem.StringT,
				4, 1, 3, 2, 1, 5),
		)

		It(
			"Should give the samples from before a change of the data type on each clock",
			func(ctx SpecContext) {
				ch := create(ctx, telem.Int64T)
				first := open(ctx, "first", 1, ch.Key())
				Expect(first.Write(frame.NewMulti(
					channel.Keys{first.Clocks[ch.Key()], ch.Key()},
					[]telem.Series{
						telem.NewSeries(seconds(1, 8)),
						telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8),
					},
				))).To(BeTrue())
				_, authorized := MustSucceed2(first.Commit())
				Expect(authorized).To(BeTrue())
				Expect(first.Close()).To(Succeed())
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).
						ChangeDataType(ctx, ch.Key(), telem.Float64T)
				})).To(Succeed())
				ch.DataType = telem.Float64T
				second := open(ctx, "second", 9, ch.Key())
				write(second, 9, 20, ch)
				expectReads(ctx, ch, 20, 1, 4, 8, 9, 10, 20)
				Expect(second.Close()).To(Succeed())
			},
		)
	},
)
