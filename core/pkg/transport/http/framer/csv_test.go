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
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// csvEncoder is the encoder that the specs write with.
var csvEncoder = framer.NewCSVEncoder()

// writeSizes records the size of every write it receives.
type writeSizes []int

// Write implements io.Writer.
func (w *writeSizes) Write(p []byte) (int, error) {
	*w = append(*w, len(p))
	return len(p), nil
}

// cancelingWriter ends its context at its first write.
type cancelingWriter struct {
	cancel context.CancelFunc
	writes int
}

// Write implements io.Writer.
func (w *cancelingWriter) Write(p []byte) (int, error) {
	w.cancel()
	w.writes++
	return len(p), nil
}

// csvRows returns the rows of a CSV body that follow its header.
func csvRows(body []byte) []string {
	return strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")[1:]
}

var _ = Describe("CSV", func() {
	Describe("NewCSVEncoder", func() {
		It("Should emit the CSV media type", func(ctx SpecContext) {
			Expect(csvEncoder.ContentType()).To(Equal("text/csv"))
		})

		It("Should write a header and a row per sample", func(ctx SpecContext) {
			channels := createChannels(ctx, telem.Float32T, telem.Int64T)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 2, 3),
				channels,
				telem.NewSeriesV[float32](1.5, 2.25, 3),
				telem.NewSeriesV[int64](10, 20, 30),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n1000000000,1.5,10\n2000000000,2.25,20\n3000000000,3,30\n",
				channels[0].Handle,
				channels[1].Handle,
			)))
		})

		It("Should pair each channel with the time of its own clock", func(
			ctx SpecContext,
		) {
			a := createChannels(ctx, telem.Float32T)
			b := createChannels(ctx, telem.Float32T)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 3),
				a,
				telem.NewSeriesV[float32](10, 30),
			)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(2, 4),
				b,
				telem.NewSeriesV[float32](20, 40),
			)
			res := response(
				append(slices.Clone(a), b...),
				svcframer.IteratorConfig{},
			)
			Expect(
				csvRows(MustSucceed(encode(ctx, csvEncoder, res))),
			).To(Equal(
				[]string{
					"1000000000,10,",
					"2000000000,,20",
					"3000000000,30,",
					"4000000000,,40",
				},
			))
		})

		It("Should encode the newest rows of a latest read", func(ctx SpecContext) {
			channels := createChannels(ctx, telem.Float32T)
			writeSeconds(ctx, channels, 1, 2)
			writeSeconds(ctx, channels, 3, 4)
			res := response(
				channels,
				svcframer.IteratorConfig{ChunkSize: 3},
			)
			res.Latest = 3
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n2000000000,2\n3000000000,3\n4000000000,4\n",
				channels[0].Handle,
			)))
		})

		It("Should encode the oldest rows of an earliest read", func(ctx SpecContext) {
			channels := createChannels(ctx, telem.Float32T)
			writeSeconds(ctx, channels, 1, 2, 3, 4)
			res := response(
				channels,
				svcframer.IteratorConfig{ChunkSize: 2},
			)
			res.Earliest = 2
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n1000000000,1\n2000000000,2\n",
				channels[0].Handle,
			)))
		})

		It("Should leave empty the cells of a channel that lags a latest read", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.Float32T, telem.Float32T)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 2, 3),
				channels,
				telem.NewSeriesV[float32](1, 2, 3),
				telem.NewSeriesV[float32](10, 20, 30),
			)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(4),
				channels[1:],
				telem.NewSeriesV[float32](40),
			)
			res := response(channels, svcframer.IteratorConfig{ChunkSize: 2})
			res.Latest = 2
			Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, res)))).
				To(Equal([]string{"3000000000,3,30", "4000000000,,40"}))
		})

		It(
			"Should take the newest rows of every channel together in a latest read",
			func(
				ctx SpecContext,
			) {
				first := createChannels(ctx, telem.Float32T)
				second := createChannels(ctx, telem.Float32T)
				writeSeconds(ctx, first, 1, 2, 3)
				writeSeconds(ctx, second, 5, 6)
				res := response(
					append(first, second...),
					svcframer.IteratorConfig{ChunkSize: 3},
				)
				res.Latest = 3
				b := MustSucceed(encode(ctx, csvEncoder, res))
				Expect(csvRows(b)).To(Equal([]string{
					"3000000000,3,",
					"5000000000,,5",
					"6000000000,,6",
				}))
			},
		)

		DescribeTable(
			"Should leave out a write that lands after the read finds its rows",
			func(
				ctx SpecContext,
				latest, earliest uint32,
				stamp float64,
				rows []string,
			) {
				first := createChannels(ctx, telem.Float32T)
				second := createChannels(ctx, telem.Float32T)
				writeSeconds(ctx, first, 1, 2, 3)
				writeSeconds(ctx, second, 5, 6)
				res := response(
					append(first, second...),
					svcframer.IteratorConfig{ChunkSize: int64(max(latest, earliest))},
				)
				res.Latest, res.Earliest = latest, earliest
				open, opened := res.OpenIterator, 0
				res.OpenIterator = func(
					iterCtx context.Context,
					keys svcchannel.Keys,
					bounds telem.TimeRange,
					contiguous bool,
				) (*svcframer.Iterator, error) {
					// The read opens each channel once to find its rows.
					if opened++; opened == 3 {
						write(
							ctx,
							telem.NewSeriesV(
								telem.TimeStamp(stamp*float64(telem.Second)),
							),
							first,
							telem.NewSeriesV(float32(stamp)),
						)
					}
					return open(iterCtx, keys, bounds, contiguous)
				}
				b := MustSucceed(encode(ctx, csvEncoder, res))
				Expect(opened).To(BeNumerically(">=", 3))
				Expect(csvRows(b)).To(Equal(rows))
			},
			Entry("in a latest read", uint32(3), uint32(0), 4.0, []string{
				"3000000000,3,",
				"5000000000,,5",
				"6000000000,,6",
			}),
			Entry(
				"in a latest read whose rows hold no stamp of the channel",
				uint32(2), uint32(0), 5.5,
				[]string{"5000000000,,5", "6000000000,,6"},
			),
			Entry("in an earliest read", uint32(0), uint32(5), 4.0, []string{
				"1000000000,1,",
				"2000000000,2,",
				"3000000000,3,",
				"5000000000,,5",
				"6000000000,,6",
			}),
		)

		It("Should encode only a header for a latest read with no data", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.Float32T)
			res := read(ctx, channels...)
			res.Latest = 2
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n",
				channels[0].Handle,
			)))
		})

		It("Should quote a value holding a comma", func(ctx SpecContext) {
			channels := createChannels(ctx, telem.StringT)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 2),
				channels,
				telem.NewSeriesV("ok", "a,b"),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n1000000000,ok\n2000000000,\"a,b\"\n",
				channels[0].Handle,
			)))
		})

		It("Should double the quotes inside a quoted value", func(ctx SpecContext) {
			channels := createChannels(ctx, telem.StringT, telem.Int64T)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 2),
				channels,
				telem.NewSeriesV(`say "hi"`, "line\nbreak"),
				telem.NewSeriesV[int64](7, 8),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n1000000000,\"say \"\"hi\"\"\",7\n2000000000,\"line\nbreak\",8\n",
				channels[0].Handle,
				channels[1].Handle,
			)))
		})

		It("Should keep a spreadsheet from reading text as a formula", func(
			ctx SpecContext,
		) {
			json := telem.NewSeriesV(`-1`, `"=x"`, "\t1", `{}`, "\r[]", `-2e3`)
			json.DataType = telem.JSONT
			channels := createChannels(
				ctx,
				telem.StringT,
				telem.JSONT,
				telem.Int64T,
			)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6),
				channels,
				telem.NewSeriesV("=1+1", "+x", "-12.5", "@a", "\tx", "-5 V"),
				json,
				telem.NewSeriesV[int64](-1, -2, -3, -4, -5, -6),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s,%s\n"+
					"1000000000,\"'=1+1\",-1,-1\n"+
					"2000000000,\"'+x\",\"\"\"=x\"\"\",-2\n"+
					"3000000000,-12.5,\"'\t1\",-3\n"+
					"4000000000,\"'@a\",{},-4\n"+
					"5000000000,\"'\tx\",\"'\r[]\",-5\n"+
					"6000000000,\"'-5 V\",-2e3,-6\n",
				channels[0].Handle,
				channels[1].Handle,
				channels[2].Handle,
			)))
		})

		It("Should guard text whose leading ' characters hide formula text", func(
			ctx SpecContext,
		) {
			bytesSeries := telem.NewSeriesV("\xf8\x00\x75", "a")
			bytesSeries.DataType = telem.BytesT
			channels := createChannels(ctx, telem.StringT, telem.BytesT)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 2),
				channels,
				telem.NewSeriesV("'-flow", "'-12.5"),
				bytesSeries,
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n"+
					"1000000000,\"''-flow\",\"'+AB1\"\n"+
					"2000000000,'-12.5,YQ==\n",
				channels[0].Handle,
				channels[1].Handle,
			)))
		})

		It("Should keep a spreadsheet from reading a channel name as a formula", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.Float32T, telem.Float32T)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1),
				channels,
				telem.NewSeriesV[float32](1),
				telem.NewSeriesV[float32](2),
			)
			channels[0].Handle = "=HYPERLINK(1)"
			channels[1].Handle = "-1"
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, channels...)),
			)
			Expect(string(b)).To(Equal("time,\"'=HYPERLINK(1)\",-1\n1000000000,1,2\n"))
		})

		It("Should quote an empty value to tell it apart from a missing one", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.StringT, telem.BytesT)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1),
				channels,
				telem.NewSeriesV(""),
				telem.NewSeriesV([]byte{}),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n1000000000,\"\",\"\"\n",
				channels[0].Handle,
				channels[1].Handle,
			)))
		})

		It("Should write a UUID in canonical form and bytes as base64", func(
			ctx SpecContext,
		) {
			id := uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")
			channels := createChannels(ctx, telem.UUIDT, telem.BytesT)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1),
				channels,
				telem.NewSeriesV(id),
				telem.NewSeriesV([]byte{0, 255}),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n1000000000,%s,AP8=\n",
				channels[0].Handle,
				channels[1].Handle,
				id,
			)))
		})

		It("Should leave a channel's cell empty at a stamp it has no sample for",
			func(ctx SpecContext) {
				first := createChannels(ctx, telem.Float32T)
				second := createChannels(ctx, telem.Float32T)
				write(
					ctx,
					telem.NewSeriesSecondsTSV(1, 3),
					first,
					telem.NewSeriesV[float32](1, 2),
				)
				write(
					ctx,
					telem.NewSeriesSecondsTSV(2),
					second,
					telem.NewSeriesV[float32](3),
				)
				channels := append(first, second...)
				b := MustSucceed(
					encode(
						ctx,
						csvEncoder,
						response(channels, svcframer.IteratorConfig{}),
					),
				)
				Expect(string(b)).To(Equal(fmt.Sprintf(
					"time,%s,%s\n"+
						"1000000000,1,\n"+
						"2000000000,,3\n"+
						"3000000000,2,\n",
					first[0].Handle,
					second[0].Handle,
				)))
			},
		)

		It("Should fail a read of a channel with no time before the first byte", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.Float32T, telem.Float32T)
			res := read(ctx, channels...)
			res.UntimedKeys = svcchannel.Keys{channels[1].Key()}
			var buf bytes.Buffer
			Expect(csvEncoder.EncodeStream(ctx, &buf, res)).To(And(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("needs the time of channel "+channels[1].Handle),
				),
			))
			Expect(buf.Len()).To(BeZero())
		})

		DescribeTable("Should return an error when the read gives samples with no time",
			func(ctx SpecContext, latest uint32) {
				channels := createChannels(ctx, telem.Float32T)
				writeSeconds(ctx, channels, 1, 2)
				res := response(channels, svcframer.IteratorConfig{
					ChunkSize:   int64(latest),
					UntimedKeys: svcchannel.KeysFromChannels(channels),
				})
				res.Latest = latest
				Expect(encode(ctx, csvEncoder, res)).Error().To(MatchError(
					"[api.Read] channel " + channels[0].Handle +
						" has samples with no time",
				))
			},
			Entry("in a whole read", uint32(0)),
			Entry("in a latest read", uint32(1)),
		)

		It("Should fail a limited read before the first byte", func(ctx SpecContext) {
			channels := createChannels(ctx, telem.Float32T)
			writeSeconds(ctx, channels, 1, 2, 3, 4)
			res := response(
				channels,
				svcframer.IteratorConfig{
					Reduction: telem.Reduction{
						Variant: telem.LimitReduction{
							Aggregation: telem.AggregationDecimate,
							PointLimit:  2,
						},
					},
				},
			)
			var buf bytes.Buffer
			Expect(csvEncoder.EncodeStream(ctx, &buf, res)).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot take a limit reduction")),
			))
			Expect(buf.Len()).To(BeZero())
		})

		It("Should fail a read of a video channel before the first byte", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.Float32T, telem.VideoT)
			var buf bytes.Buffer
			Expect(csvEncoder.EncodeStream(ctx, &buf, read(ctx, channels...))).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot hold video: remove channel "+channels[1].Handle,
				)),
			))
			Expect(buf.Len()).To(BeZero())
		})

		It("Should read each column through its own iterator", func(ctx SpecContext) {
			first := createChannels(ctx, telem.Float32T)
			second := createChannels(ctx, telem.Float32T)
			writeSeconds(ctx, first, 1, 2)
			writeSeconds(ctx, second, 10, 11)
			res := response(
				append(first, second...),
				svcframer.IteratorConfig{ChunkSize: 1},
			)
			var opened []svcchannel.Keys
			open := res.OpenIterator
			res.OpenIterator = func(
				ctx context.Context,
				keys svcchannel.Keys,
				bounds telem.TimeRange,
				contiguous bool,
			) (*svcframer.Iterator, error) {
				opened = append(opened, keys)
				return open(ctx, keys, bounds, contiguous)
			}
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(opened).To(ConsistOf(
				svcchannel.Keys{first[0].Key()},
				svcchannel.Keys{second[0].Key()},
			))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n"+
					"1000000000,1,\n"+
					"2000000000,2,\n"+
					"10000000000,,10\n"+
					"11000000000,,11\n",
				first[0].Handle,
				second[0].Handle,
			)))
		})

		It("Should order the rows of channels that advance at different rates", func(
			ctx SpecContext,
		) {
			rates := [][]float64{
				{1, 2, 3, 4, 5, 6},
				{1.5, 3.5, 5.5},
				{0.5, 6.5},
			}
			channels := make([]svcchannel.Channel, 0, len(rates))
			for _, seconds := range rates {
				group := createChannels(ctx, telem.Float32T)
				timestamps := make([]telem.TimeStamp, len(seconds))
				values := make([]float32, len(seconds))
				for i, s := range seconds {
					timestamps[i] = telem.TimeStamp(s * float64(telem.Second))
					values[i] = float32(s)
				}
				write(
					ctx,
					telem.NewSeriesV(timestamps...),
					group,
					telem.NewSeriesV(values...),
				)
				channels = append(channels, group...)
			}
			b := MustSucceed(
				encode(
					ctx,
					csvEncoder,
					response(channels, svcframer.IteratorConfig{ChunkSize: 2}),
				),
			)
			Expect(csvRows(b)).To(Equal([]string{
				"500000000,,,0.5",
				"1000000000,1,,",
				"1500000000,,1.5,",
				"2000000000,2,,",
				"3000000000,3,,",
				"3500000000,,3.5,",
				"4000000000,4,,",
				"5000000000,5,,",
				"5500000000,,5.5,",
				"6000000000,6,,",
				"6500000000,,,6.5",
			}))
		})

		It(
			"Should leave a cell empty before and after the samples of its channel",
			func(
				ctx SpecContext,
			) {
				channels := createChannels(ctx, telem.Float32T, telem.StringT)
				write(
					ctx,
					telem.NewSeriesSecondsTSV(3, 4),
					channels[:1],
					telem.NewSeriesV[float32](1.5, 2.5),
				)
				write(
					ctx,
					telem.NewSeriesSecondsTSV(1, 2),
					channels[1:],
					telem.NewSeriesV("a", "b"),
				)
				Expect(csvRows(MustSucceed(
					encode(ctx, csvEncoder, read(ctx, channels...)),
				))).To(Equal([]string{
					"1000000000,,a",
					"2000000000,,b",
					"3000000000,1.5,",
					"4000000000,2.5,",
				}))
			},
		)

		It("Should hold a channel's samples until the rows reach them", func(
			ctx SpecContext,
		) {
			first := createChannels(ctx, telem.Float32T)
			second := createChannels(ctx, telem.Float32T)
			writeSeconds(ctx, first, 1, 2)
			writeSeconds(ctx, first, 5, 6)
			writeSeconds(ctx, second, 1, 2, 3, 4, 5, 6)
			Expect(csvRows(MustSucceed(encode(
				ctx,
				csvEncoder,
				response(
					append(first, second...),
					svcframer.IteratorConfig{ChunkSize: 2},
				),
			)))).To(Equal([]string{
				"1000000000,1,1",
				"2000000000,2,2",
				"3000000000,,3",
				"4000000000,,4",
				"5000000000,5,5",
				"6000000000,6,6",
			}))
		})

		It(
			"Should pair the samples of two channels by stamp across their stretches",
			func(
				ctx SpecContext,
			) {
				first := createChannels(ctx, telem.Float32T)
				second := createChannels(ctx, telem.Float32T)
				writeSeconds(ctx, first, 2, 3)
				writeSeconds(ctx, first, 10, 11)
				writeSeconds(ctx, second, 1, 2, 3)
				writeSeconds(ctx, second, 10, 11, 12)
				Expect(csvRows(MustSucceed(encode(
					ctx,
					csvEncoder,
					read(ctx, append(first, second...)...),
				)))).To(Equal([]string{
					"1000000000,,1",
					"2000000000,2,2",
					"3000000000,3,3",
					"10000000000,10,10",
					"11000000000,11,11",
					"12000000000,,12",
				}))
			},
		)

		It("Should give a backfill lines of its own, before the older samples", func(
			ctx SpecContext,
		) {
			first := createChannels(ctx, telem.Float32T)
			second := createChannels(ctx, telem.Float32T)
			writeSeconds(ctx, first, 10, 11)
			writeSeconds(ctx, second, 10, 11)
			writeSeconds(ctx, first, 1, 2)
			Expect(csvRows(MustSucceed(encode(
				ctx,
				csvEncoder,
				read(ctx, append(first, second...)...),
			)))).To(Equal([]string{
				"1000000000,1,",
				"2000000000,2,",
				"10000000000,10,10",
				"11000000000,11,11",
			}))
		})

		It("Should give its key to a data channel named time", func(ctx SpecContext) {
			channels := createChannels(ctx, telem.Float32T)
			writeSeconds(ctx, channels, 1)
			channels[0].Handle = "time"
			b := MustSucceed(encode(ctx, csvEncoder, response(
				channels,
				svcframer.IteratorConfig{},
			)))
			Expect(string(b)).To(Equal(
				fmt.Sprintf("time,time (%s)\n1000000000,1\n", channels[0].Key()),
			))
		})

		It("Should name each channel by its path, and add its key to a path two share",
			func(ctx SpecContext) {
				channels := createChannels(
					ctx,
					telem.Float32T,
					telem.Float32T,
					telem.Float32T,
				)
				res := read(ctx, channels...)
				res.Paths = func(context.Context) (map[svcchannel.Key]string, error) {
					return map[svcchannel.Key]string{
						channels[0].Key(): "stand_a.pt_01",
						channels[1].Key(): "stand_b.pt_01",
						channels[2].Key(): "stand_b.pt_01",
					}, nil
				}
				Expect(string(MustSucceed(encode(ctx, csvEncoder, res)))).To(Equal(
					fmt.Sprintf(
						"time,stand_a.pt_01,stand_b.pt_01 (%s),stand_b.pt_01 (%s)\n",
						channels[1].Key(),
						channels[2].Key(),
					),
				))
			},
		)

		It("Should fail before the first byte when the paths cannot be read", func(
			ctx SpecContext,
		) {
			res := read(ctx, createChannels(ctx, telem.Float32T)...)
			errPaths := errors.New("no paths")
			res.Paths = func(context.Context) (map[svcchannel.Key]string, error) {
				return nil, errPaths
			}
			var buf bytes.Buffer
			Expect(csvEncoder.EncodeStream(ctx, &buf, res)).To(MatchError(errPaths))
			Expect(buf.Len()).To(BeZero())
		})

		It("Should take the oldest rows of every channel together in an earliest read",
			func(ctx SpecContext) {
				first := createChannels(ctx, telem.Float32T)
				second := createChannels(ctx, telem.Float32T)
				writeSeconds(ctx, first, 1, 3)
				writeSeconds(ctx, second, 2, 4)
				res := response(
					append(first, second...),
					svcframer.IteratorConfig{ChunkSize: 3},
				)
				res.Earliest = 3
				b := MustSucceed(encode(ctx, csvEncoder, res))
				Expect(csvRows(b)).To(Equal([]string{
					"1000000000,1,",
					"2000000000,,2",
					"3000000000,3,",
				}))
			},
		)

		It("Should pair the samples of two channels of a session under a stride", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.Float32T, telem.Int64T)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6),
				channels,
				telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6),
				telem.NewSeriesV[int64](10, 20, 30, 40, 50, 60),
			)
			Expect(csvRows(MustSucceed(encode(
				ctx,
				csvEncoder,
				response(channels, svcframer.IteratorConfig{
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: 2},
					},
				}),
			)))).To(Equal([]string{
				"1000000000,1,10",
				"3000000000,3,30",
				"5000000000,5,50",
			}))
		})

		It(
			"Should pair a calculated channel's samples with the time of its clock",
			func(
				ctx SpecContext,
			) {
				channels := createChannels(ctx, telem.Float32T)
				writeSeconds(ctx, channels, 3, 4)
				calculated := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: "return " + channels[0].Handle + " * 2",
				}))
				b := MustSucceed(encode(
					ctx,
					csvEncoder,
					response(
						[]svcchannel.Channel{calculated},
						svcframer.IteratorConfig{},
					),
				))
				Expect(csvRows(b)).To(Equal([]string{"3000000000,6", "4000000000,8"}))
			},
		)

		It("Should write one line a stamp for a calculation and its time", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.Float32T)
			writeSeconds(ctx, channels, 1, 2, 3)
			calculated := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     UniqueChannelName(),
				Expression: "return " + channels[0].Handle + " * 2",
			}))
			stamps := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     UniqueChannelName(),
				Expression: "return time.of(" + calculated.Handle + ")",
			}))
			Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, response(
				[]svcchannel.Channel{calculated, stamps},
				svcframer.IteratorConfig{},
			))))).To(Equal([]string{
				"1000000000,2,1000000000",
				"2000000000,4,2000000000",
				"3000000000,6,3000000000",
			}))
		})

		It(
			"Should write the newest rows of a latest read of a calculated channel",
			func(
				ctx SpecContext,
			) {
				channels := createChannels(ctx, telem.Float32T)
				writeSeconds(ctx, channels, 1, 2, 3, 4)
				calculated := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: "return " + channels[0].Handle + " * 2",
				}))
				res := response(
					[]svcchannel.Channel{calculated},
					svcframer.IteratorConfig{ChunkSize: 2},
				)
				res.Latest = 2
				Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, res)))).
					To(Equal([]string{"3000000000,6", "4000000000,8"}))
			},
		)

		It("Should write each sample in the data type of its series", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.Int16T)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 2),
				channels,
				telem.NewSeriesV[int16](-1, 300),
			)
			// The record declares a type that no stored sample has.
			declared := channels[0]
			declared.DataType = telem.Float64T
			Expect(csvRows(MustSucceed(
				encode(ctx, csvEncoder, read(ctx, declared)),
			))).To(Equal([]string{"1000000000,-1", "2000000000,300"}))
		})

		It("Should write a large read in bounded pieces", func(ctx SpecContext) {
			const samples = 20_000
			channels := createChannels(ctx, telem.Int64T)
			timestamps := make([]telem.TimeStamp, samples)
			values := make([]int64, samples)
			for i := range samples {
				timestamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
				values[i] = int64(i)
			}
			write(
				ctx,
				telem.NewSeriesV(timestamps...),
				channels,
				telem.NewSeriesV(values...),
			)
			var w writeSizes
			Expect(
				csvEncoder.EncodeStream(
					ctx,
					&w,
					response(
						channels,
						svcframer.IteratorConfig{ChunkSize: 1000},
					),
				),
			).To(Succeed())
			Expect(len(w)).To(BeNumerically(">", 2))
			Expect(w).To(HaveEach(BeNumerically("<", 70<<10)))
		})

		It("Should stop the body and close its iterators when ctx ends", func(
			ctx SpecContext,
		) {
			const samples = 20_000
			channels := createChannels(ctx, telem.Int64T)
			timestamps := make([]telem.TimeStamp, samples)
			values := make([]int64, samples)
			for i := range samples {
				timestamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
				values[i] = int64(i)
			}
			write(
				ctx,
				telem.NewSeriesV(timestamps...),
				channels,
				telem.NewSeriesV(values...),
			)
			encodeCtx, cancel := context.WithCancel(ctx)
			w := &cancelingWriter{cancel: cancel}
			Expect(csvEncoder.EncodeStream(
				encodeCtx,
				w,
				response(
					channels,
					svcframer.IteratorConfig{ChunkSize: 1000},
				),
			)).To(MatchError(context.Canceled))
			Expect(w.writes).To(Equal(1))
		})

		It("Should write one header and the rows of each time range in order", func(
			ctx SpecContext,
		) {
			channels := createChannels(ctx, telem.Float32T)
			writeSeconds(ctx, channels, 1, 2, 3, 4, 5, 6, 7, 8)
			res := read(ctx, channels...)
			res.TimeRanges = splitRanges
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n1000000000,1\n2000000000,2\n6000000000,6\n7000000000,7\n",
				channels[0].Handle,
			)))
		})

		It("Should merge the rows of two channels across time ranges", func(
			ctx SpecContext,
		) {
			fast := createChannels(ctx, telem.Int64T)
			slow := createChannels(ctx, telem.Int64T)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(1, 2, 6, 7),
				fast,
				telem.NewSeriesV[int64](1, 2, 6, 7),
			)
			write(
				ctx,
				telem.NewSeriesSecondsTSV(2, 7),
				slow,
				telem.NewSeriesV[int64](20, 70),
			)
			res := response(
				slices.Concat(fast, slow),
				svcframer.IteratorConfig{},
			)
			res.TimeRanges = splitRanges
			Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, res)))).
				To(Equal([]string{
					"1000000000,1,",
					"2000000000,2,20",
					"6000000000,6,",
					"7000000000,7,70",
				}))
		})

		It("Should write only a header for a read with no data", func(ctx SpecContext) {
			channels := createChannels(ctx, telem.Float32T)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, channels...)),
			)
			Expect(string(b)).
				To(Equal(fmt.Sprintf("time,%s\n", channels[0].Handle)))
		})

		It("Should return an error when the value is not a read response", func(
			ctx SpecContext,
		) {
			var buf bytes.Buffer
			Expect(csvEncoder.EncodeStream(ctx, &buf, 42)).
				To(MatchError(ContainSubstring("cannot encode a value of type int")))
		})
	})
})
