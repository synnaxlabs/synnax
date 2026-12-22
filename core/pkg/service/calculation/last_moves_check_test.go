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
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	stljoin "github.com/synnaxlabs/arc/stl/join"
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
		// expectParts checks that parts hold the samples of dt from first to last, each
		// in a part on the clock that wrote it, and returns first. A zero first stands
		// for the first sample that parts hold.
		expectParts := func(
			parts []stljoin.Part,
			dt telem.DataType,
			first, last int,
			clockOf func(second int) channel.Key,
		) int {
			GinkgoHelper()
			var (
				stamps []telem.TimeStamp
				data   []byte
			)
			for _, p := range parts {
				Expect(p.Data.Len()).To(BeNumerically(">", 0))
				Expect(p.Time.Len()).To(Equal(p.Data.Len()))
				Expect(p.Data.DataType).To(Equal(dt))
				Expect(p.Time.Alignment).To(Equal(p.Data.Alignment))
				Expect(p.Time.Clock).To(Equal(p.Data.Clock))
				for _, stamp := range p.Time.Unmarshal[telem.TimeStamp]() {
					second := int(stamp / telem.SecondTS)
					Expect(channel.Key(p.Data.Clock)).To(
						Equal(
							clockOf(second),
						), "the clock of the sample at %d s", second,
					)
					stamps = append(stamps, stamp)
				}
				data = slices.Concat(data, p.Data.Data)
			}
			if first == 0 {
				first = last - len(stamps) + 1
			}
			Expect(stamps).To(Equal(seconds(first, last)))
			Expect(data).To(Equal(values(dt, first, last).Data))
			return first
		}
		// expectReads checks both reads of ch, which holds the samples from 1 to last,
		// at each second of ats, for a join with a primary and for one with none.
		expectReads := func(
			ctx SpecContext,
			ch channel.Channel,
			last int,
			clockOf func(second int) channel.Key,
			ats ...int,
		) {
			GinkgoHelper()
			// before is the last sample before the end of the read.
			expectBefore := func(end telem.TimeStamp, before, n int) {
				GinkgoHelper()
				parts := MustSucceed(
					calculation.SamplesBefore(ctx, node.Framer, ch, end, int64(n)),
				)
				if before < 1 {
					Expect(parts).To(BeEmpty())
					return
				}
				first := expectParts(parts, ch.DataType, 0, before, clockOf)
				Expect(first).To(BeNumerically("<=", max(1, before-n+1)))
				if n == 1 {
					Expect(first).To(Equal(before))
				}
			}
			for _, n := range []int{1, join.LookBack} {
				expectBefore(telem.TimeStampMax, last, n)
				for _, at := range ats {
					By(fmt.Sprintf("reading %d samples at second %d", n, at))
					stamp := telem.TimeStamp(at) * telem.SecondTS
					expectBefore(stamp, min(at-1, last), n)
					// The read can also return samples from before those that at needs.
					first := expectParts(MustSucceed(
						calculation.SamplesFrom(
							ctx,
							node.Framer,
							ch,
							stamp,
							telem.TimeStampMax,
							int64(n),
						),
					), ch.DataType, 0, last, clockOf)
					Expect(first).To(BeNumerically("<=", max(1, min(at, last)-n+1)))
					if at >= last && n == 1 {
						Expect(first).To(Equal(last))
					}
				}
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
				var (
					at, ats = 1, append(make([]int, 0, 6+4*len(turns)), 0, 1, 2)
					// ends holds the last second of each turn.
					ends = make([]int, 0, len(turns))
				)
				clockOf := func(second int) channel.Key {
					turn, _ := slices.BinarySearch(ends, second)
					return ws[turn%2].Clocks[ch.Key()]
				}
				for i, n := range turns {
					w := ws[i%2]
					lead(w, 200)
					write(w, at, at+n-1, ch)
					at += n
					ends = append(ends, at-1)
					ats = append(ats, at-2, at-1, at, at+1)
					if i%2 == 1 {
						write(w, at, at, other)
					}
					lead(w, 10)
				}
				last := at - 1
				ats = append(ats, max(last-1024, 0), max(last-1023, 0), last/2)
				expectReads(ctx, ch, last, clockOf, ats...)
				for _, w := range ws {
					Expect(w.Close()).To(Succeed())
				}
				expectReads(ctx, ch, last, clockOf, ats...)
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
				later := open(ctx, "second", 9, ch.Key())
				write(later, 9, 20, ch)
				clockOf := func(second int) channel.Key {
					if second <= 8 {
						return first.Clocks[ch.Key()]
					}
					return later.Clocks[ch.Key()]
				}
				expectReads(ctx, ch, 20, clockOf, 1, 4, 8, 9, 10, 20)
				Expect(later.Close()).To(Succeed())
			},
		)
	},
)
