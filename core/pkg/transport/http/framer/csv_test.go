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
			index, channels := createIndexed(ctx, telem.Float32T, telem.Int64T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2, 3),
				channels,
				telem.NewSeriesV[float32](1.5, 2.25, 3),
				telem.NewSeriesV[int64](10, 20, 30),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n1000000000,1.5,10\n2000000000,2.25,20\n3000000000,3,30\n",
				channels[0].Name,
				channels[1].Name,
			)))
		})

		It("Should pair each channel with the time of its own clock", func(
			ctx SpecContext,
		) {
			first, a := createIndexed(ctx, telem.Float32T)
			second, b := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				first,
				telem.NewSeriesSecondsTSV(1, 3),
				a,
				telem.NewSeriesV[float32](10, 30),
			)
			write(
				ctx,
				second,
				telem.NewSeriesSecondsTSV(2, 4),
				b,
				telem.NewSeriesV[float32](20, 40),
			)
			res := response(
				append(slices.Clone(a), b...),
				[]svcchannel.Channel{first, second},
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
			index, channels := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2),
				channels,
				telem.NewSeriesV[float32](1, 2),
			)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(3, 4),
				channels,
				telem.NewSeriesV[float32](3, 4),
			)
			res := response(
				channels,
				[]svcchannel.Channel{index},
				svcframer.IteratorConfig{ChunkSize: 3},
			)
			res.Latest = 3
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n2000000000,2\n3000000000,3\n4000000000,4\n",
				channels[0].Name,
			)))
		})

		It("Should encode the oldest rows of an earliest read", func(ctx SpecContext) {
			index, channels := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4),
				channels,
				telem.NewSeriesV[float32](1, 2, 3, 4),
			)
			res := response(
				channels,
				[]svcchannel.Channel{index},
				svcframer.IteratorConfig{ChunkSize: 2},
			)
			res.Earliest = 2
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n1000000000,1\n2000000000,2\n",
				channels[0].Name,
			)))
		})

		It("Should leave empty the cells of a channel that lags a latest read", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			write(ctx, index, telem.NewSeriesSecondsTSV(1, 2, 3, 4), nil)
			writeData(
				ctx,
				channels[0],
				telem.SecondTS,
				telem.NewSeriesV[float32](1, 2, 3),
			)
			res := response(
				channels,
				[]svcchannel.Channel{index},
				svcframer.IteratorConfig{ChunkSize: 2},
			)
			res.Latest = 2
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n3000000000,3\n4000000000,\n",
				channels[0].Name,
			)))
		})

		It("Should take the newest rows of every index together in a latest read", func(
			ctx SpecContext,
		) {
			firstIndex, first := createIndexed(ctx, telem.Float32T)
			secondIndex, second := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				firstIndex,
				telem.NewSeriesSecondsTSV(1, 2, 3),
				first,
				telem.NewSeriesV[float32](1, 2, 3),
			)
			write(
				ctx,
				secondIndex,
				telem.NewSeriesSecondsTSV(5, 6),
				second,
				telem.NewSeriesV[float32](5, 6),
			)
			res := response(
				append(first, second...),
				[]svcchannel.Channel{firstIndex, secondIndex},
				svcframer.IteratorConfig{ChunkSize: 3},
			)
			res.Latest = 3
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(csvRows(b)).To(Equal([]string{
				"3000000000,3,",
				"5000000000,,5",
				"6000000000,,6",
			}))
		})

		DescribeTable(
			"Should leave out a write that lands after the read finds its rows",
			func(
				ctx SpecContext,
				latest, earliest uint32,
				stamp float64,
				rows []string,
			) {
				firstIndex, first := createIndexed(ctx, telem.Float32T)
				secondIndex, second := createIndexed(ctx, telem.Float32T)
				write(
					ctx,
					firstIndex,
					telem.NewSeriesSecondsTSV(1, 2, 3),
					first,
					telem.NewSeriesV[float32](1, 2, 3),
				)
				write(
					ctx,
					secondIndex,
					telem.NewSeriesSecondsTSV(5, 6),
					second,
					telem.NewSeriesV[float32](5, 6),
				)
				res := response(
					append(first, second...),
					[]svcchannel.Channel{firstIndex, secondIndex},
					svcframer.IteratorConfig{ChunkSize: int64(max(latest, earliest))},
				)
				res.Latest, res.Earliest = latest, earliest
				open, written := res.OpenIterator, false
				res.OpenIterator = func(
					iterCtx context.Context,
					keys svcchannel.Keys,
					bounds telem.TimeRange,
					untimed svcchannel.Keys,
				) (*svcframer.Iterator, error) {
					if len(untimed) > 0 && !written {
						written = true
						write(
							ctx,
							firstIndex,
							telem.NewSeriesV(
								telem.TimeStamp(stamp*float64(telem.Second)),
							),
							first,
							telem.NewSeriesV(float32(stamp)),
						)
					}
					return open(iterCtx, keys, bounds, untimed)
				}
				b := MustSucceed(encode(ctx, csvEncoder, res))
				Expect(written).To(BeTrue())
				Expect(csvRows(b)).To(Equal(rows))
			},
			Entry("in a latest read", uint32(3), uint32(0), 4.0, []string{
				"3000000000,3,",
				"5000000000,,5",
				"6000000000,,6",
			}),
			Entry(
				"in a latest read whose rows hold no stamp of the index",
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
			index, channels := createIndexed(ctx, telem.Float32T)
			res := read(ctx, index, channels...)
			res.Latest = 2
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n",
				channels[0].Name,
			)))
		})

		It("Should quote a value holding a comma", func(ctx SpecContext) {
			index, channels := createIndexed(ctx, telem.StringT)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2),
				channels,
				telem.NewSeriesV("ok", "a,b"),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n1000000000,ok\n2000000000,\"a,b\"\n",
				channels[0].Name,
			)))
		})

		It("Should double the quotes inside a quoted value", func(ctx SpecContext) {
			index, channels := createIndexed(ctx, telem.StringT, telem.Int64T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2),
				channels,
				telem.NewSeriesV(`say "hi"`, "line\nbreak"),
				telem.NewSeriesV[int64](7, 8),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n1000000000,\"say \"\"hi\"\"\",7\n2000000000,\"line\nbreak\",8\n",
				channels[0].Name,
				channels[1].Name,
			)))
		})

		It("Should keep a spreadsheet from reading text as a formula", func(
			ctx SpecContext,
		) {
			json := telem.NewSeriesV(`-1`, `"=x"`, "\t1", `{}`, "\r[]", `-2e3`)
			json.DataType = telem.JSONT
			index, channels := createIndexed(
				ctx,
				telem.StringT,
				telem.JSONT,
				telem.Int64T,
			)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6),
				channels,
				telem.NewSeriesV("=1+1", "+x", "-12.5", "@a", "\tx", "-5 V"),
				json,
				telem.NewSeriesV[int64](-1, -2, -3, -4, -5, -6),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s,%s\n"+
					"1000000000,\"'=1+1\",-1,-1\n"+
					"2000000000,\"'+x\",\"\"\"=x\"\"\",-2\n"+
					"3000000000,-12.5,\"'\t1\",-3\n"+
					"4000000000,\"'@a\",{},-4\n"+
					"5000000000,\"'\tx\",\"'\r[]\",-5\n"+
					"6000000000,\"'-5 V\",-2e3,-6\n",
				channels[0].Name,
				channels[1].Name,
				channels[2].Name,
			)))
		})

		It("Should guard text whose leading ' characters hide formula text", func(
			ctx SpecContext,
		) {
			bytesSeries := telem.NewSeriesV("\xf8\x00\x75", "a")
			bytesSeries.DataType = telem.BytesT
			index, channels := createIndexed(ctx, telem.StringT, telem.BytesT)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2),
				channels,
				telem.NewSeriesV("'-flow", "'-12.5"),
				bytesSeries,
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n"+
					"1000000000,\"''-flow\",\"'+AB1\"\n"+
					"2000000000,'-12.5,YQ==\n",
				channels[0].Name,
				channels[1].Name,
			)))
		})

		It("Should keep a spreadsheet from reading a channel name as a formula", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T, telem.Float32T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1),
				channels,
				telem.NewSeriesV[float32](1),
				telem.NewSeriesV[float32](2),
			)
			channels[0].Name = "=HYPERLINK(1)"
			channels[1].Name = "-1"
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).To(Equal("time,\"'=HYPERLINK(1)\",-1\n1000000000,1,2\n"))
		})

		It("Should quote an empty value to tell it apart from a missing one", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.StringT, telem.BytesT)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1),
				channels,
				telem.NewSeriesV(""),
				telem.NewSeriesV([]byte{}),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n1000000000,\"\",\"\"\n",
				channels[0].Name,
				channels[1].Name,
			)))
		})

		It("Should write a UUID in canonical form and bytes as base64", func(
			ctx SpecContext,
		) {
			id := uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")
			index, channels := createIndexed(ctx, telem.UUIDT, telem.BytesT)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1),
				channels,
				telem.NewSeriesV(id),
				telem.NewSeriesV([]byte{0, 255}),
			)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n1000000000,%s,AP8=\n",
				channels[0].Name,
				channels[1].Name,
				id,
			)))
		})

		It("Should leave a group's cells empty at a timestamp it has no sample for",
			func(ctx SpecContext) {
				firstIndex, first := createIndexed(ctx, telem.Float32T)
				secondIndex, second := createIndexed(ctx, telem.Float32T)
				write(
					ctx,
					firstIndex,
					telem.NewSeriesSecondsTSV(1, 3),
					first,
					telem.NewSeriesV[float32](1, 2),
				)
				write(
					ctx,
					secondIndex,
					telem.NewSeriesSecondsTSV(2),
					second,
					telem.NewSeriesV[float32](3),
				)
				channels := append(first, second...)
				indexes := []svcchannel.Channel{firstIndex, secondIndex}
				b := MustSucceed(
					encode(
						ctx,
						csvEncoder,
						response(channels, indexes, svcframer.IteratorConfig{}),
					),
				)
				Expect(string(b)).To(Equal(fmt.Sprintf(
					"time,%s,%s\n"+
						"1000000000,1,\n"+
						"2000000000,,3\n"+
						"3000000000,2,\n",
					first[0].Name,
					second[0].Name,
				)))
			},
		)

		It("Should fail a read that leaves out the index of a channel", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1),
				channels,
				telem.NewSeriesV[float32](1),
			)
			Expect(
				encode(
					ctx,
					csvEncoder,
					response(channels, nil, svcframer.IteratorConfig{}),
				),
			).Error().
				To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(channels[0].Name)),
				))
		})

		It("Should fail a limited read before the first byte", func(ctx SpecContext) {
			index, channels := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4),
				channels,
				telem.NewSeriesV[float32](1, 2, 3, 4),
			)
			res := response(
				channels,
				[]svcchannel.Channel{index},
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

		It("Should read each column through its own iterator", func(ctx SpecContext) {
			firstIndex, first := createIndexed(ctx, telem.Float32T)
			secondIndex, second := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				firstIndex,
				telem.NewSeriesSecondsTSV(1, 2),
				first,
				telem.NewSeriesV[float32](1, 2),
			)
			write(
				ctx,
				secondIndex,
				telem.NewSeriesSecondsTSV(10, 11),
				second,
				telem.NewSeriesV[float32](10, 11),
			)
			res := response(
				append(first, second...),
				[]svcchannel.Channel{firstIndex, secondIndex},
				svcframer.IteratorConfig{ChunkSize: 1},
			)
			var opened []svcchannel.Keys
			open := res.OpenIterator
			res.OpenIterator = func(
				ctx context.Context,
				keys svcchannel.Keys,
				bounds telem.TimeRange,
				untimed svcchannel.Keys,
			) (*svcframer.Iterator, error) {
				opened = append(opened, keys)
				return open(ctx, keys, bounds, untimed)
			}
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(opened).To(ConsistOf(
				svcchannel.Keys{firstIndex.Key()},
				svcchannel.Keys{first[0].Key()},
				svcchannel.Keys{secondIndex.Key()},
				svcchannel.Keys{second[0].Key()},
			))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n"+
					"1000000000,1,\n"+
					"2000000000,2,\n"+
					"10000000000,,10\n"+
					"11000000000,,11\n",
				first[0].Name,
				second[0].Name,
			)))
		})

		It("Should order the rows of groups that advance at different rates", func(
			ctx SpecContext,
		) {
			rates := [][]float64{
				{1, 2, 3, 4, 5, 6},
				{1.5, 3.5, 5.5},
				{0.5, 6.5},
			}
			channels := make([]svcchannel.Channel, 0, len(rates))
			indexes := make([]svcchannel.Channel, 0, len(rates))
			for _, seconds := range rates {
				index, group := createIndexed(ctx, telem.Float32T)
				timestamps := make([]telem.TimeStamp, len(seconds))
				values := make([]float32, len(seconds))
				for i, s := range seconds {
					timestamps[i] = telem.TimeStamp(s * float64(telem.Second))
					values[i] = float32(s)
				}
				write(
					ctx,
					index,
					telem.NewSeriesV(timestamps...),
					group,
					telem.NewSeriesV(values...),
				)
				channels = append(channels, group...)
				indexes = append(indexes, index)
			}
			b := MustSucceed(
				encode(
					ctx,
					csvEncoder,
					response(channels, indexes, svcframer.IteratorConfig{ChunkSize: 2}),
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

		It("Should leave a cell empty where its channel has no sample", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T, telem.StringT)
			write(ctx, index, telem.NewSeriesSecondsTSV(1, 2, 3, 4), nil)
			writeData(
				ctx,
				channels[0],
				telem.SecondTS*3,
				telem.NewSeriesV[float32](1.5, 2.5),
			)
			writeData(ctx, channels[1], telem.SecondTS, telem.NewSeriesV("a", "b"))
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s,%s\n"+
					"1000000000,,a\n"+
					"2000000000,,b\n"+
					"3000000000,1.5,\n"+
					"4000000000,2.5,\n",
				channels[0].Name,
				channels[1].Name,
			)))
		})

		It("Should hold a channel's samples until its index reaches them", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			write(ctx, index, telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6), nil)
			writeData(ctx, channels[0], telem.SecondTS, telem.NewSeriesV[float32](1, 2))
			writeData(
				ctx,
				channels[0],
				telem.SecondTS*5,
				telem.NewSeriesV[float32](5, 6),
			)
			b := MustSucceed(
				encode(
					ctx,
					csvEncoder,
					response(
						channels,
						[]svcchannel.Channel{index},
						svcframer.IteratorConfig{ChunkSize: 2},
					),
				),
			)
			Expect(csvRows(b)).To(Equal([]string{
				"1000000000,1",
				"2000000000,2",
				"3000000000,",
				"4000000000,",
				"5000000000,5",
				"6000000000,6",
			}))
		})

		It("Should pair a channel's samples with each index domain that holds them",
			func(ctx SpecContext) {
				index, channels := createIndexed(ctx, telem.Float32T)
				write(ctx, index, telem.NewSeriesSecondsTSV(1, 2, 3), nil)
				write(ctx, index, telem.NewSeriesSecondsTSV(10, 11, 12), nil)
				writeData(
					ctx,
					channels[0],
					telem.SecondTS*2,
					telem.NewSeriesV[float32](2, 3),
				)
				writeData(
					ctx,
					channels[0],
					telem.SecondTS*10,
					telem.NewSeriesV[float32](10, 11),
				)
				b := MustSucceed(
					encode(ctx, csvEncoder, read(ctx, index, channels...)),
				)
				Expect(csvRows(b)).To(Equal([]string{
					"1000000000,",
					"2000000000,2",
					"3000000000,3",
					"10000000000,10",
					"11000000000,11",
					"12000000000,",
				}))
			},
		)

		Context("On the pointer log layout", func() {
			onPointerLog()

			It(
				"Should not pair a backfill of the index with the samples of a later write",
				func(ctx SpecContext) {
					index, channels := createIndexed(ctx, telem.Float32T)
					write(
						ctx,
						index,
						telem.NewSeriesSecondsTSV(10, 11),
						channels,
						telem.NewSeriesV[float32](10, 11),
					)
					write(ctx, index, telem.NewSeriesSecondsTSV(1, 2), nil)
					b := MustSucceed(
						encode(ctx, csvEncoder, read(ctx, index, channels...)),
					)
					Expect(csvRows(b)).To(Equal([]string{
						"1000000000,",
						"2000000000,",
						"10000000000,10",
						"11000000000,11",
					}))
				},
			)
		})

		It("Should give its key to a data channel named time", func(ctx SpecContext) {
			index, channels := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1),
				channels,
				telem.NewSeriesV[float32](1),
			)
			channels[0].Name = "time"
			b := MustSucceed(encode(ctx, csvEncoder, response(
				channels,
				[]svcchannel.Channel{index},
				svcframer.IteratorConfig{},
			)))
			Expect(string(b)).To(Equal(
				fmt.Sprintf("time,time (%s)\n1000000000,1\n", channels[0].Key()),
			))
		})

		It("Should take the oldest rows of every index together in an earliest read",
			func(ctx SpecContext) {
				firstIndex, first := createIndexed(ctx, telem.Float32T)
				secondIndex, second := createIndexed(ctx, telem.Float32T)
				write(
					ctx,
					firstIndex,
					telem.NewSeriesSecondsTSV(1, 3),
					first,
					telem.NewSeriesV[float32](1, 3),
				)
				write(
					ctx,
					secondIndex,
					telem.NewSeriesSecondsTSV(2, 4),
					second,
					telem.NewSeriesV[float32](2, 4),
				)
				res := response(
					append(first, second...),
					[]svcchannel.Channel{firstIndex, secondIndex},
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

		It("Should pair each group's samples with its own index", func(
			ctx SpecContext,
		) {
			firstIndex, first := createIndexed(ctx, telem.Float32T)
			secondIndex, second := createIndexed(ctx, telem.Float32T)
			write(ctx, firstIndex, telem.NewSeriesSecondsTSV(1, 3, 5), nil)
			write(ctx, secondIndex, telem.NewSeriesSecondsTSV(2, 4, 6), nil)
			writeData(ctx, first[0], telem.SecondTS*3, telem.NewSeriesV[float32](3, 5))
			writeData(ctx, second[0], telem.SecondTS*2, telem.NewSeriesV[float32](2))
			channels := append(first, second...)
			indexes := []svcchannel.Channel{firstIndex, secondIndex}
			b := MustSucceed(
				encode(
					ctx,
					csvEncoder,
					response(channels, indexes, svcframer.IteratorConfig{ChunkSize: 1}),
				),
			)
			Expect(csvRows(b)).To(Equal([]string{
				"1000000000,,",
				"2000000000,,2",
				"3000000000,3,",
				"4000000000,,",
				"5000000000,5,",
				"6000000000,,",
			}))
		})

		It("Should pair a downsampled channel's samples with its index", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			write(ctx, index, telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6), nil)
			writeData(
				ctx,
				channels[0],
				telem.SecondTS*2,
				telem.NewSeriesV[float32](2, 3, 4, 5, 6),
			)
			b := MustSucceed(
				encode(
					ctx,
					csvEncoder,
					response(
						channels,
						[]svcchannel.Channel{index},
						svcframer.IteratorConfig{
							Reduction: telem.Reduction{
								Variant: telem.StrideReduction{Factor: 2},
							},
						},
					),
				),
			)
			Expect(csvRows(b)).To(Equal([]string{
				"1000000000,",
				"3000000000,3",
				"5000000000,5",
			}))
		})

		It(
			"Should pair a calculated channel's samples with the time of its clock",
			func(
				ctx SpecContext,
			) {
				index, channels := createIndexed(ctx, telem.Float32T)
				write(ctx, index, telem.NewSeriesSecondsTSV(1, 2, 3, 4), nil)
				writeData(
					ctx,
					channels[0],
					telem.SecondTS*3,
					telem.NewSeriesV[float32](3, 4),
				)
				calculated := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: "return " + channels[0].Name + " * 2",
				}))
				b := MustSucceed(encode(
					ctx,
					csvEncoder,
					response(
						[]svcchannel.Channel{calculated},
						nil,
						svcframer.IteratorConfig{},
					),
				))
				Expect(csvRows(b)).To(Equal([]string{"3000000000,6", "4000000000,8"}))
			},
		)

		It(
			"Should write the newest rows of a latest read of a calculated channel",
			func(
				ctx SpecContext,
			) {
				index, channels := createIndexed(ctx, telem.Float32T)
				write(
					ctx,
					index,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4),
					channels,
					telem.NewSeriesV[float32](1, 2, 3, 4),
				)
				calculated := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: "return " + channels[0].Name + " * 2",
				}))
				res := response(
					[]svcchannel.Channel{calculated},
					nil,
					svcframer.IteratorConfig{ChunkSize: 2},
				)
				res.Latest = 2
				Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, res)))).
					To(Equal([]string{"3000000000,6", "4000000000,8"}))
			},
		)

		It("Should refuse a calculated channel that the read reads untimed", func(
			ctx SpecContext,
		) {
			_, channels := createIndexed(ctx, telem.Float32T)
			calculated := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: "return " + channels[0].Name + " * 2",
			}))
			res := response(
				[]svcchannel.Channel{calculated},
				nil,
				svcframer.IteratorConfig{},
			)
			res.UntimedKeys = svcchannel.Keys{calculated.Key()}
			Expect(encode(ctx, csvEncoder, res)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("has no index in the read")),
			))
		})

		It("Should return an error when a channel's samples are on another clock", func(
			ctx SpecContext,
		) {
			index, _ := createIndexed(ctx)
			write(ctx, index, telem.NewSeriesSecondsTSV(1, 2, 3), nil)
			write(ctx, index, telem.NewSeriesSecondsTSV(10, 11, 12), nil)
			otherIndex, channels := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				otherIndex,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
				nil,
			)
			writeData(
				ctx,
				channels[0],
				telem.SecondTS*6,
				telem.NewSeriesV[float32](6, 7, 8),
			)
			misindexed := channels[0]
			misindexed.LocalIndex = index.LocalKey
			Expect(
				encode(
					ctx,
					csvEncoder,
					response(
						[]svcchannel.Channel{misindexed},
						[]svcchannel.Channel{index},
						svcframer.IteratorConfig{},
					),
				),
			).Error().
				To(MatchError(fmt.Sprintf(
					"[api.Read] channel %s has samples that do not pair with the time of "+
						"its index channel %s",
					misindexed.Name,
					index.Name,
				)))
		})

		It("Should write each sample in the data type of its series", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Int16T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2),
				channels,
				telem.NewSeriesV[int16](-1, 300),
			)
			// The record declares a type that no stored sample has.
			declared := channels[0]
			declared.DataType = telem.Float64T
			Expect(csvRows(MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, declared)),
			))).To(Equal([]string{"1000000000,-1", "2000000000,300"}))
		})

		It("Should write a large read in bounded pieces", func(ctx SpecContext) {
			const samples = 20_000
			index, channels := createIndexed(ctx, telem.Int64T)
			timestamps := make([]telem.TimeStamp, samples)
			values := make([]int64, samples)
			for i := range samples {
				timestamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
				values[i] = int64(i)
			}
			write(
				ctx,
				index,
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
						[]svcchannel.Channel{index},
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
			index, channels := createIndexed(ctx, telem.Int64T)
			timestamps := make([]telem.TimeStamp, samples)
			values := make([]int64, samples)
			for i := range samples {
				timestamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
				values[i] = int64(i)
			}
			write(
				ctx,
				index,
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
					[]svcchannel.Channel{index},
					svcframer.IteratorConfig{ChunkSize: 1000},
				),
			)).To(MatchError(context.Canceled))
			Expect(w.writes).To(Equal(1))
		})

		It("Should write one header and the rows of each time range in order", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			write(
				ctx,
				index,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
				channels,
				telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
			)
			res := read(ctx, index, channels...)
			res.TimeRanges = splitRanges
			b := MustSucceed(encode(ctx, csvEncoder, res))
			Expect(string(b)).To(Equal(fmt.Sprintf(
				"time,%s\n1000000000,1\n2000000000,2\n6000000000,6\n7000000000,7\n",
				channels[0].Name,
			)))
		})

		It("Should merge the rows of two indexes across time ranges", func(
			ctx SpecContext,
		) {
			fastIndex, fast := createIndexed(ctx, telem.Int64T)
			slowIndex, slow := createIndexed(ctx, telem.Int64T)
			write(
				ctx,
				fastIndex,
				telem.NewSeriesSecondsTSV(1, 2, 6, 7),
				fast,
				telem.NewSeriesV[int64](1, 2, 6, 7),
			)
			write(
				ctx,
				slowIndex,
				telem.NewSeriesSecondsTSV(2, 7),
				slow,
				telem.NewSeriesV[int64](20, 70),
			)
			res := response(
				slices.Concat(fast, slow),
				[]svcchannel.Channel{fastIndex, slowIndex},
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
			index, channels := createIndexed(ctx, telem.Float32T)
			b := MustSucceed(
				encode(ctx, csvEncoder, read(ctx, index, channels...)),
			)
			Expect(string(b)).
				To(Equal(fmt.Sprintf("time,%s\n", channels[0].Name)))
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
