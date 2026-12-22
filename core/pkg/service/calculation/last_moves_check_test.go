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
		values := func(first, last int) []float64 {
			out := make([]float64, 0, last-first+1)
			for i := first; i <= last; i++ {
				out = append(out, float64(i))
			}
			return out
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
		write := func(w *writer.Writer, first, last int, keys ...channel.Key) {
			GinkgoHelper()
			fr := frame.NewUnary(
				w.Clocks()[keys[0]],
				telem.NewSeries(seconds(first, last)),
			)
			for _, key := range keys {
				fr = fr.Append(key, telem.NewSeries(values(first, last)))
			}
			Expect(w.Write(fr)).To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
		}
		expectLast := func(
			ctx SpecContext,
			ch channel.Channel,
			end telem.TimeStamp,
			first, last int,
		) {
			GinkgoHelper()
			d, t := MustSucceed2(calculation.LastSamples(ctx, node.Framer, ch, end))
			Expect(d.DataType).To(Equal(telem.Float64T))
			Expect(d.Unmarshal[float64]()).To(Equal(values(first, last)))
			Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(first, last)))
		}

		DescribeTable(
			"Should pair each sample with its stamp when two sessions write the "+
				"channel in turn",
			func(ctx SpecContext, end telem.TimeStamp, first, last int, turns ...int) {
				ch, other := create(ctx, telem.Float64T), create(ctx, telem.Float64T)
				// The second session also writes other, so its clock has stamps that
				// the
				// channel has no samples for.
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
				at := 1
				for i, n := range turns {
					w := ws[i%2]
					lead(w, 200)
					write(w, at, at+n-1, ch.Key())
					at += n
					if i%2 == 1 {
						write(w, at, at, other.Key())
					}
					lead(w, 10)
				}
				expectLast(ctx, ch, end, first, last)
				for _, w := range ws {
					Expect(w.Close()).To(Succeed())
				}
				expectLast(ctx, ch, end, first, last)
			},
			Entry("and it comes back inside of the last 17", telem.TimeStampMax,
				4, 20, 12, 3, 5),
			Entry("one sample at a time", telem.TimeStampMax,
				4, 20, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1),
			Entry(
				"and the first of the 17 is inside of an older turn",
				telem.TimeStampMax,
				4,
				20,
				2,
				4,
				4,
				10,
			),
			Entry("and the end is inside of an older turn", 13*telem.SecondTS,
				1, 12, 5, 4, 6, 5),
			Entry("and they wrote fewer than 17", telem.TimeStampMax,
				1, 6, 2, 1, 3),
		)

		It(
			"Should give the samples from before a change of the data type on each clock",
			func(ctx SpecContext) {
				ch := create(ctx, telem.Int64T)
				first := open(ctx, "first", 1, ch.Key())
				Expect(first.Write(frame.NewMulti(
					channel.Keys{first.Clocks()[ch.Key()], ch.Key()},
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
				write(second, 9, 20, ch.Key())
				expectLast(ctx, ch, telem.TimeStampMax, 4, 20)
				Expect(second.Close()).To(Succeed())
			},
		)
	},
)
