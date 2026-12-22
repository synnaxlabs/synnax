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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// frameEncoder is the frame encoder that the specs read with.
var frameEncoder = framer.NewFrameEncoder(errors.NewCodec())

// readBounds spans every timestamp the specs write.
var readBounds = telem.TimeRange{Start: 0, End: telem.SecondTS * 100}

// splitRanges reads the samples at 1, 2, 6, and 7 s of samples written each second from
// 1 s. Its middle range holds no samples.
var splitRanges = []telem.TimeRange{
	telem.NewRangeSeconds(1, 3),
	{Start: 3500 * telem.MillisecondTS, End: 3900 * telem.MillisecondTS},
	telem.NewRangeSeconds(6, 8),
}

// createIndexed creates an index channel and one channel of each given data type
// indexed by it.
func createIndexed(
	ctx SpecContext,
	dataTypes ...telem.DataType,
) (svcchannel.Channel, []svcchannel.Channel) {
	GinkgoHelper()
	index := svcchannel.Channel{
		Name:     UniqueChannelName(),
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &index)
	})).To(Succeed())
	channels := make([]svcchannel.Channel, len(dataTypes))
	for i, dt := range dataTypes {
		channels[i] = svcchannel.Channel{
			Name:       UniqueChannelName(),
			DataType:   dt,
			LocalIndex: index.LocalKey,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &channels[i])
		})).To(Succeed())
	}
	return index, channels
}

// write commits timestamps to index and one series to each of the given channels.
func write(
	ctx SpecContext,
	index svcchannel.Channel,
	timestamps telem.Series,
	channels []svcchannel.Channel,
	series ...telem.Series,
) {
	GinkgoHelper()
	keys := append(
		svcchannel.Keys{index.Key()},
		svcchannel.KeysFromChannels(channels)...,
	)
	series = append([]telem.Series{timestamps}, series...)
	w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
		Start:          timestamps.ValueAt[telem.TimeStamp](0),
		Keys:           keys,
		ControlSubject: testSubject,
	}))
	Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
}

// writeSeconds commits a stamp at each of seconds to index, and the value of each
// second as a float32 to the one channel of channels.
func writeSeconds(
	ctx SpecContext,
	index svcchannel.Channel,
	channels []svcchannel.Channel,
	seconds ...telem.TimeStamp,
) {
	GinkgoHelper()
	values := make([]float32, len(seconds))
	for i, s := range seconds {
		values[i] = float32(s)
	}
	write(
		ctx,
		index,
		telem.NewSeriesSecondsTSV(seconds...),
		channels,
		telem.NewSeriesV(values...),
	)
}

// writeData commits series to the data channel ch, starting at start. The index of ch
// must already hold a timestamp for each sample.
func writeData(
	ctx SpecContext,
	ch svcchannel.Channel,
	start telem.TimeStamp,
	series telem.Series,
) {
	GinkgoHelper()
	w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
		Start:          start,
		Keys:           svcchannel.Keys{ch.Key()},
		ControlSubject: testSubject,
	}))
	Expect(w.Write(frame.NewUnary(ch.Key(), series))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
}

// read returns a response over every sample in the given channels, indexed by index.
func read(
	_ SpecContext,
	index svcchannel.Channel,
	channels ...svcchannel.Channel,
) framer.ReadResponse {
	return response(channels, []svcchannel.Channel{index}, svcframer.IteratorConfig{})
}

// response returns a response over every sample in channels and indexes. Its iterators
// take their chunk size and reduction from cfg.
func response(
	channels, indexes []svcchannel.Channel,
	cfg svcframer.IteratorConfig,
) framer.ReadResponse {
	return framer.ReadResponse{
		Channels:   channels,
		Indexes:    indexes,
		TimeRanges: []telem.TimeRange{readBounds},
		Reduction:  cfg.Reduction,
		OpenIterator: func(
			ctx context.Context,
			keys svcchannel.Keys,
			bounds telem.TimeRange,
			untimed svcchannel.Keys,
			contiguous bool,
		) (*svcframer.Iterator, error) {
			cfg.Keys, cfg.Bounds, cfg.UntimedKeys = keys, bounds, untimed
			cfg.Contiguous = contiguous
			return framerSvc.OpenIterator(ctx, cfg)
		},
		Name: func(_ context.Context, err error) error { return err },
	}
}

// splitRecords splits a read body into the payloads of its data records and the
// payload of its terminator, failing if the body ends without one.
func splitRecords(body []byte) (data [][]byte, terminator []byte) {
	GinkgoHelper()
	for len(body) > 0 {
		Expect(len(body)).To(BeNumerically(">=", 5))
		size := int(telem.ByteOrder.Uint32(body[1:5]))
		kind, payload := body[0], body[5:5+size]
		body = body[5+size:]
		if kind == 1 {
			Expect(body).To(BeEmpty())
			return data, payload
		}
		data = append(data, payload)
	}
	Fail("body ended without a terminator record")
	return data, terminator
}

// encodeSamples encodes res as frames and returns the samples of ch in every record, in
// order.
func encodeSamples(
	ctx context.Context,
	res framer.ReadResponse,
	ch svcchannel.Channel,
) []byte {
	GinkgoHelper()
	data, terminator := splitRecords(
		MustSucceed(encode(ctx, frameEncoder, res)),
	)
	Expect(terminator).To(BeEmpty())
	c := codec.NewStatic(svcchannel.Keys{ch.Key()}, []telem.DataType{ch.DataType})
	samples := make([][]byte, len(data))
	for i, record := range data {
		samples[i] = DataOf(MustSucceed(c.Decode(record)).Get(ch.Key()))
	}
	return slices.Concat(samples...)
}

// failFirstWriter fails its first write and buffers every write after it.
type failFirstWriter struct {
	bytes.Buffer
	failed bool
}

var errFirstWrite = errors.New("first write failed")

func (w *failFirstWriter) Write(p []byte) (int, error) {
	if !w.failed {
		w.failed = true
		return 0, errFirstWrite
	}
	return w.Buffer.Write(p)
}

var _ = Describe("Read", func() {
	Describe("NewFrameEncoder", func() {
		It("Should emit the frame media type", func(ctx SpecContext) {
			Expect(frameEncoder.ContentType()).
				To(Equal("application/vnd.synnax.frame"))
		})

		It(
			"Should encode the read and its time as records and an empty terminator",
			func(ctx SpecContext) {
				index, channels := createIndexed(ctx, telem.Float32T)
				writeSeconds(ctx, index, channels, 1, 2, 3)
				b := MustSucceed(
					encode(ctx, frameEncoder, read(ctx, index, channels...)),
				)
				data, terminator := splitRecords(b)
				Expect(terminator).To(BeEmpty())
				Expect(data).To(HaveLen(1))
				c := codec.NewStatic(
					svcchannel.KeysFromChannels(channels),
					[]telem.DataType{telem.Float32T},
				)
				fr := MustSucceed(c.Decode(data[0]))
				Expect(fr.Count()).To(Equal(2))
				values := fr.Get(channels[0].Key()).Series[0]
				Expect(
					values,
				).To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 2, 3)))
				stamps := fr.Get(index.Key()).Series[0]
				Expect(stamps).To(MatchSeriesDataV[telem.TimeStamp](
					telem.SecondTS, 2*telem.SecondTS, 3*telem.SecondTS,
				))
				Expect(stamps.AlignmentBounds()).To(Equal(values.AlignmentBounds()))
			},
		)

		It("Should encode in each record only the time series that a requested "+
			"series of the record names", func(ctx SpecContext) {
			fastIndex, fast := createIndexed(ctx, telem.Float32T)
			slowIndex, slow := createIndexed(ctx, telem.Float32T)
			writeSeconds(ctx, fastIndex, fast, 1, 2, 3, 4)
			write(
				ctx,
				slowIndex,
				telem.NewSeriesSecondsTSV(1, 4),
				slow,
				telem.NewSeriesV[float32](5, 6),
			)
			channels := slices.Concat(fast, slow)
			res := response(
				channels,
				[]svcchannel.Channel{fastIndex, slowIndex},
				svcframer.IteratorConfig{ChunkSize: 2},
			)
			data, terminator := splitRecords(
				MustSucceed(encode(ctx, frameEncoder, res)),
			)
			Expect(terminator).To(BeEmpty())
			Expect(len(data)).To(BeNumerically(">", 1))
			requested := set.New(svcchannel.KeysFromChannels(channels)...)
			c := codec.NewStatic(
				svcchannel.KeysFromChannels(channels),
				[]telem.DataType{telem.Float32T, telem.Float32T},
			)
			var times int
			for _, record := range data {
				fr := MustSucceed(c.Decode(record))
				named := make(set.Set[uint32])
				for key, s := range fr.Entries() {
					if requested.Contains(key) {
						named.Add(s.Clock)
					}
				}
				for key, s := range fr.Entries() {
					if requested.Contains(key) {
						continue
					}
					times++
					Expect(s.Clock).To(Equal(uint32(key)))
					Expect(named.Contains(uint32(key))).To(BeTrue())
				}
			}
			Expect(times).To(BeNumerically(">", 0))
		})

		It("Should encode the alignment multiples of a limited read", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			writeSeconds(ctx, index, channels, 1, 2, 3, 4, 5, 6, 7, 8)
			res := response(channels, nil, svcframer.IteratorConfig{
				Reduction: telem.Reduction{Variant: telem.LimitReduction{
					Aggregation: telem.AggregationMinMax,
					PointLimit:  4,
				}},
			})
			data, terminator := splitRecords(
				MustSucceed(encode(ctx, frameEncoder, res)),
			)
			Expect(terminator).To(BeEmpty())
			Expect(data).To(HaveLen(1))
			c := codec.NewStatic(
				svcchannel.KeysFromChannels(channels),
				[]telem.DataType{telem.Float32T},
			)
			series := MustSucceed(c.Decode(data[0])).Get(channels[0].Key()).Series
			Expect(series).To(HaveLen(1))
			Expect(series[0].AlignmentMultiple).To(BeEquivalentTo(2))
			Expect(series[0]).To(MatchSeriesDataV[float32](1, 4, 5, 8))
		})

		It("Should encode only the newest samples of a latest read", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			writeSeconds(ctx, index, channels, 1, 2, 3, 4)
			res := response(
				channels,
				[]svcchannel.Channel{index},
				svcframer.IteratorConfig{ChunkSize: 2},
			)
			res.Latest = 2
			b := MustSucceed(encode(ctx, frameEncoder, res))
			data, terminator := splitRecords(b)
			Expect(terminator).To(BeEmpty())
			Expect(data).To(HaveLen(1))
			c := codec.NewStatic(
				svcchannel.KeysFromChannels(channels),
				[]telem.DataType{telem.Float32T},
			)
			fr := MustSucceed(c.Decode(data[0]))
			Expect(fr.Get(channels[0].Key()).Series[0]).
				To(MatchWrittenSeries(telem.NewSeriesV[float32](3, 4)))
		})

		It("Should encode only the oldest samples of an earliest read", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			writeSeconds(ctx, index, channels, 1, 2, 3, 4)
			res := response(
				channels,
				[]svcchannel.Channel{index},
				svcframer.IteratorConfig{ChunkSize: 2},
			)
			res.Earliest = 2
			b := MustSucceed(encode(ctx, frameEncoder, res))
			data, terminator := splitRecords(b)
			Expect(terminator).To(BeEmpty())
			Expect(data).To(HaveLen(1))
			c := codec.NewStatic(
				svcchannel.KeysFromChannels(channels),
				[]telem.DataType{telem.Float32T},
			)
			fr := MustSucceed(c.Decode(data[0]))
			Expect(fr.Get(channels[0].Key()).Series[0]).
				To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 2)))
		})

		It("Should encode the samples of each time range in time order", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			writeSeconds(ctx, index, channels, 1, 2, 3, 4, 5, 6, 7, 8)
			res := read(ctx, index, channels...)
			res.TimeRanges = splitRanges
			Expect(encodeSamples(ctx, res, channels[0])).
				To(Equal(telem.NewSeriesV[float32](1, 2, 6, 7).Data))
		})

		It("Should stride each time range by the stored position of its samples", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			writeSeconds(ctx, index, channels, 1, 2, 3, 4, 5, 6, 7, 8, 9)
			res := response(channels, nil, svcframer.IteratorConfig{
				Reduction: telem.Reduction{
					Variant: telem.StrideReduction{Factor: 2},
				},
			})
			res.TimeRanges = []telem.TimeRange{
				telem.NewRangeSeconds(1, 3),
				telem.NewRangeSeconds(4, 6),
			}
			Expect(encodeSamples(ctx, res, channels[0])).
				To(Equal(telem.NewSeriesV[float32](1, 5).Data))
		})

		It(
			"Should encode the newest samples of the last time range that holds any",
			func(
				ctx SpecContext,
			) {
				index, channels := createIndexed(ctx, telem.Float32T)
				writeSeconds(ctx, index, channels, 1, 2, 3, 4)
				res := response(
					channels,
					[]svcchannel.Channel{index},
					svcframer.IteratorConfig{ChunkSize: 2},
				)
				res.TimeRanges = []telem.TimeRange{
					telem.NewRangeSeconds(1, 4),
					telem.NewRangeSeconds(10, 12),
				}
				res.Latest = 2
				Expect(encodeSamples(ctx, res, channels[0])).
					To(Equal(telem.NewSeriesV[float32](2, 3).Data))
			},
		)

		DescribeTable(
			"Should give the alignments that the encoding needs",
			func(ctx SpecContext, enc http.Encoder, requested, want bool) {
				index, channels := createIndexed(ctx, telem.Float32T)
				writeSeconds(ctx, index, channels, 1, 2)
				res := read(ctx, index, channels...)
				res.Contiguous = requested
				var got []bool
				open := res.OpenIterator
				res.OpenIterator = func(
					ctx context.Context,
					keys svcchannel.Keys,
					bounds telem.TimeRange,
					untimed svcchannel.Keys,
					contiguous bool,
				) (*svcframer.Iterator, error) {
					got = append(got, contiguous)
					return open(ctx, keys, bounds, untimed, contiguous)
				}
				MustSucceed(encode(ctx, enc, res))
				Expect(got).ToNot(BeEmpty())
				Expect(got).To(HaveEach(want))
			},
			Entry("in frames", frameEncoder, false, false),
			Entry("in frames that a caller wants contiguous",
				frameEncoder, true, true),
			Entry("in a CSV", csvEncoder, false, true),
			Entry("in a TDMS", framer.NewTDMSEncoder(), false, true),
		)

		It("Should encode a read with no data as a single terminator", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			b := MustSucceed(
				encode(ctx, frameEncoder, read(ctx, index, channels...)),
			)
			data, terminator := splitRecords(b)
			Expect(data).To(BeEmpty())
			Expect(terminator).To(BeEmpty())
		})

		It("Should end the body with the error that stopped the read", func(
			ctx SpecContext,
		) {
			index, channels := createIndexed(ctx, telem.Float32T)
			writeSeconds(ctx, index, channels, 1, 2)
			var w failFirstWriter
			Expect(frameEncoder.EncodeStream(
				ctx,
				&w,
				read(ctx, index, channels...),
			)).To(Succeed())
			data, terminator := splitRecords(w.Bytes())
			Expect(data).To(BeEmpty())
			var pld errors.Payload
			Expect(json.Codec.Decode(terminator, &pld)).To(Succeed())
			Expect(errors.NewCodec().Decode(pld)).To(MatchError(errFirstWrite.Error()))
		})

		DescribeTable("Should end the body with the error of a calculation that fails",
			func(ctx SpecContext, latest uint32) {
				index, channels := createIndexed(ctx, telem.Float32T)
				write(
					ctx,
					index,
					telem.NewSeriesSecondsTSV(1, 2, 3),
					channels,
					telem.NewSeriesV[float32](1, 2, 0),
				)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					Expression: "return f32(100 / i64(" + channels[0].Name + "))",
				}))
				res := response(
					[]svcchannel.Channel{calc},
					nil,
					svcframer.IteratorConfig{ChunkSize: int64(latest)},
				)
				res.Latest = latest
				_, terminator := splitRecords(
					MustSucceed(encode(ctx, frameEncoder, res)),
				)
				var pld errors.Payload
				Expect(json.Codec.Decode(terminator, &pld)).To(Succeed())
				Expect(errors.NewCodec().Decode(pld)).
					To(MatchError(ContainSubstring("integer divide by zero")))
			},
			Entry("in a whole read", uint32(0)),
			Entry("in a latest read", uint32(2)),
		)

		It("Should return an error when the value is not a read response", func(
			ctx SpecContext,
		) {
			var buf bytes.Buffer
			Expect(
				frameEncoder.EncodeStream(ctx, &buf, 42),
			).
				To(MatchError(ContainSubstring("cannot encode a value of type int")))
		})
	})
})
