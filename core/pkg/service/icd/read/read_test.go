// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read_test

import (
	"context"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func jsonField(name, pointer string, v icd.JSONFieldVariant) icd.JSONField {
	f := icd.JSONField{Variant: v}
	f.SetBase(
		icd.JSONBaseField{Key: uuid.New(), Name: name, Scale: 1, Pointer: pointer},
	)
	return f
}

func jsonMessage(name string, fields ...icd.JSONField) icd.Message {
	return icd.Message{
		Key:     uuid.New(),
		Name:    name,
		Payload: icd.Payload{Variant: icd.JSONPayload{Fields: fields}},
	}
}

var (
	ts = jsonField(
		"ts",
		"/ts",
		icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixSec},
	)
	// sent is a second timestamp field.
	sent = jsonField(
		"sent",
		"/sent",
		icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixSec},
	)
	temp  = jsonField("temp", "/temp", icd.FloatJSONField{})
	state = jsonField("state", "/state", icd.StringJSONField{})
	raw   = jsonField("raw", "", icd.BytesJSONField{})
	// flat is a float field with a zero scale.
	flat = icd.JSONField{Variant: icd.FloatJSONField{JSONBaseField: icd.JSONBaseField{
		Key: uuid.New(), Name: "flat", Pointer: "/flat",
	}}}
	// ticks is a scaled integer field.
	ticks = icd.JSONField{
		Variant: icd.IntegerJSONField{JSONBaseField: icd.JSONBaseField{
			Key: uuid.New(), Name: "ticks", Pointer: "/ticks", Scale: 2,
		}},
	}
	stamp = telem.SecondTS
	// defaulted is a timestamp field that takes a default.
	defaulted = jsonField("ts", "/ts", icd.TimestampJSONField{
		TimeFormat: payload.TimeFormatUnixSec,
		Default: &icd.TimestampDefault{
			Variant: icd.ConstantTimestampDefault{Value: stamp},
		},
	})
	status  = jsonMessage("Status", ts, temp, state, raw, flat, ticks, sent)
	stamped = jsonMessage("Stamped", defaulted)
	frame   = icd.Message{
		Key:  uuid.New(),
		Name: "Frame",
		Payload: icd.Payload{Variant: icd.BinaryPayload{Fields: []icd.BinaryField{
			count, level, wide,
		}}},
	}
	count = icd.BinaryField{Variant: icd.UnsignedBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "count", Scale: 1},
			BitLength: 8,
		},
	}}
	// level is a scaled binary field, which decodes only into a float channel.
	level = icd.BinaryField{Variant: icd.FloatBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "level", Scale: 2},
			StartBit:  8,
			BitLength: 32,
		},
	}}
	wide = icd.BinaryField{Variant: icd.IntegerBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "wide", Scale: 1},
			StartBit:  40,
			BitLength: 16,
		},
	}}
	volts = icd.TextField{Variant: icd.DelimitedTextField{
		TextBaseField: icd.TextBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "volts", Scale: 1},
		},
	}}
	line = icd.Message{
		Key:  uuid.New(),
		Name: "Line",
		Payload: icd.Payload{Variant: icd.TextPayload{
			Delimiter: ",",
			Fields:    []icd.TextField{volts},
		}},
	}
	plant = icd.ICD{
		Key:      uuid.New(),
		Name:     "Plant",
		Messages: []icd.Message{status, stamped, frame, line},
	}
)

const (
	timeKey  channel.Key = 1
	valueKey channel.Key = 2
	stampKey channel.Key = 3
	levelKey channel.Key = 4
	// pressureKey is a data channel on clockKey, an index channel other than timeKey.
	pressureKey channel.Key = 5
	clockKey    channel.Key = 6
	totalKey    channel.Key = 7
	smallKey    channel.Key = 8
	// atKey is a timestamp data channel on timeKey.
	atKey channel.Key = 9
	// massKey and volumeKey are stored channels with no index channel.
	massKey   channel.Key = 10
	volumeKey channel.Key = 11
	// flowKey and dutyKey are virtual channels with no index channel.
	flowKey channel.Key = 12
	dutyKey channel.Key = 13
)

// held holds the channels that the channel lookup of the specs finds.
var held = map[channel.Key]icdv0.Channel{
	timeKey: {
		Name:     "time",
		DataType: telem.TimestampT,
		Index:    true,
		IndexKey: timeKey,
	},
	valueKey:    {Name: "value", DataType: telem.Float64T, IndexKey: timeKey},
	stampKey:    {Name: "stamp", DataType: telem.TimestampT, Virtual: true},
	massKey:     {Name: "mass", DataType: telem.Float64T},
	volumeKey:   {Name: "volume", DataType: telem.Float64T},
	flowKey:     {Name: "flow", DataType: telem.Float64T, Virtual: true},
	dutyKey:     {Name: "duty", DataType: telem.Float64T, Virtual: true},
	levelKey:    {Name: "level", DataType: telem.Float64T, IndexKey: timeKey},
	pressureKey: {Name: "pressure", DataType: telem.Float64T, IndexKey: clockKey},
	clockKey: {
		Name:     "clock",
		DataType: telem.TimestampT,
		Index:    true,
		IndexKey: clockKey,
	},
	atKey:    {Name: "at", DataType: telem.TimestampT, IndexKey: timeKey},
	totalKey: {Name: "total", DataType: telem.Int64T, IndexKey: timeKey},
	smallKey: {Name: "small", DataType: telem.Int8T, IndexKey: timeKey},
}

func bind(f icd.JSONField, key channel.Key) icd.ReadBinding {
	return icd.ReadBinding{Field: f.Base().Key, Channel: key}
}

// framed returns rd as a read that splits a byte stream with the framing of its ICD.
func framed(rd read.Read) read.Read {
	rd.Framed = true
	return rd
}

func readOf(m icd.Message, bindings ...icd.ReadBinding) icd.ReadMessage {
	return icd.ReadMessage{Message: m.Key, Bindings: bindings}
}

// timed returns rm with f as its time field.
func timed(f icd.JSONField, rm icd.ReadMessage) icd.ReadMessage {
	key := f.Base().Key
	rm.Time = &key
	return rm
}

// readAt returns the read of rms of the ICD with key, at reads.i of a config.
func readAt(i int, key icd.Key, rms ...icd.ReadMessage) read.Read {
	return read.Read{Path: []string{"reads", strconv.Itoa(i)}, ICD: key, Messages: rms}
}

var _ = Describe("Read", func() {
	var (
		resolver read.Resolver
		// asked holds the keys of each channel lookup.
		asked [][]channel.Key
	)
	BeforeEach(func() {
		asked = nil
		resolver = read.NewResolver(icdSvc, func(
			_ context.Context,
			_ gorp.Snapshot,
			keys []channel.Key,
		) (map[channel.Key]icdv0.Channel, error) {
			asked = append(asked, keys)
			return held, nil
		})
	})

	// checker returns the Checker of reads, which is given plant, after it reads each
	// of them, and the error of the first read that it refuses.
	checker := func(ctx context.Context, reads ...read.Read) (read.Checker, error) {
		GinkgoHelper()
		c := MustSucceed(resolver.NewChecker(
			ctx, db, reads, nil, map[icd.Key]icd.ICD{plant.Key: plant}, nil,
		))
		for _, rd := range reads {
			if err := c.Read(rd, nil); err != nil {
				return read.Checker{}, err
			}
		}
		return c, nil
	}

	// check checks reads with the Checker of them.
	check := func(ctx context.Context, reads ...read.Read) error {
		GinkgoHelper()
		_, err := checker(ctx, reads...)
		return err
	}

	Describe("Check", func() {
		icds := map[icd.Key]icd.ICD{plant.Key: plant}
		It("Should accept reads whose fields suit their channels", func(
			ctx SpecContext,
		) {
			Expect(resolver.Check(ctx, db, []read.Read{
				readAt(0, plant.Key, readOf(status, bind(temp, valueKey))),
			}, icds, nil, nil)).To(Succeed())
		})

		It("Should let reads that are not framed read one message twice", func(
			ctx SpecContext,
		) {
			Expect(resolver.Check(ctx, db, []read.Read{
				readAt(0, plant.Key, readOf(status, bind(temp, valueKey))),
				readAt(1, plant.Key, readOf(status, bind(temp, pressureKey))),
			}, icds, nil, nil)).To(Succeed())
		})

		It("Should return the error of the first read that it refuses", func(
			ctx SpecContext,
		) {
			Expect(resolver.Check(ctx, db, []read.Read{
				readAt(0, plant.Key, readOf(status, bind(temp, valueKey))),
				readAt(1, plant.Key, readOf(status, bind(state, valueKey))),
				readAt(2, plant.Key, icd.ReadMessage{Message: uuid.New()}),
			}, icds, nil, nil)).To(MatchError(
				"reads.1.messages.0.bindings.0.channel: field state of kind string " +
					"cannot read into channel value of data type float64",
			))
		})

		Describe("A read of a message that the ICD lacks", func() {
			var gone read.Read
			BeforeEach(func() {
				gone = framed(
					readAt(0, plant.Key, icd.ReadMessage{Message: uuid.New()}),
				)
			})

			It("Should go on past the read when keep goes on past it, and leave the "+
				"message out of the checks of the stream", func(ctx SpecContext) {
				Expect(resolver.Check(ctx, db, []read.Read{
					gone,
					framed(readAt(1, plant.Key, readOf(status, bind(temp, valueKey)))),
				}, icds, nil, testutil.KeepAt("reads.0."))).To(Succeed())
			})

			It("Should return the problem of the read when keep does not go on past it",
				func(ctx SpecContext) {
					Expect(resolver.Check(
						ctx,
						db,
						[]read.Read{gone},
						icds,
						nil,
						testutil.KeepAt("reads.1."),
					)).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(
							ContainSubstring(
								"reads.0.messages.0.message: the ICD Plant "+
									"does not have the message",
							),
						),
					))
				},
			)
		})

		Describe("Framed reads that share one stream", func() {
			// cobs is plant under another key, framed with COBS.
			cobs := plant
			cobs.Key = uuid.New()
			cobs.Name = "Cobs"
			cobs.Framing = &icd.Framing{Variant: icd.CobsFraming{}}
			both := map[icd.Key]icd.ICD{plant.Key: plant, cobs.Key: cobs}
			first := framed(readAt(0, plant.Key, readOf(status, bind(temp, valueKey))))

			DescribeTable("Should refuse a problem of the stream unless keep goes on "+
				"past it",
				func(ctx SpecContext, key icd.Key, expected string) {
					second := framed(
						readAt(1, key, readOf(status, bind(temp, pressureKey))),
					)
					reads := []read.Read{first, second}
					Expect(
						resolver.Check(ctx, db, reads, both, nil, nil),
					).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(expected),
					))
					Expect(
						resolver.Check(
							ctx,
							db,
							reads,
							both,
							nil,
							testutil.KeepAt("reads.1."),
						),
					).To(Succeed())
				},
				Entry("an ICD that frames it differently", cobs.Key,
					"reads.1.icd: ICDs Plant and Cobs frame the stream differently"),
				Entry("a message that another read reads", plant.Key,
					"reads.1.messages.0.message: message Status is read twice"),
			)
		})

		It("Should reject two reads that write one index channel", func(
			ctx SpecContext,
		) {
			Expect(resolver.Check(ctx, db, []read.Read{
				readAt(0, plant.Key, readOf(status, bind(temp, valueKey))),
				readAt(1, plant.Key, readOf(status, bind(temp, levelKey))),
			}, icds, nil, nil)).To(MatchError(
				"reads.1.messages.0: channel 1 is also written by reads.0.messages.0",
			))
		})

		// onTwo returns a read of status whose field temp writes a channel on each of
		// the index channels time and clock, after the bindings of extra.
		onTwo := func(extra ...icd.ReadBinding) icd.ReadMessage {
			return readOf(status, append(
				extra, bind(temp, valueKey), bind(temp, pressureKey),
			)...)
		}

		DescribeTable("Should accept and bind each line of the time rule",
			func(ctx SpecContext, rm icd.ReadMessage) {
				rd := readAt(0, plant.Key, rm)
				Expect(resolver.Check(ctx, db, []read.Read{rd}, icds, nil, nil)).
					To(Succeed())
				MustSucceed(MustSucceed(checker(ctx, rd)).Bind(rd))
			},
			Entry("no time field", onTwo()),
			Entry("a time field on an index channel",
				timed(ts, onTwo(bind(ts, timeKey))),
			),
			Entry("a time field on one index channel and a field on the other",
				timed(ts, onTwo(bind(ts, timeKey), bind(sent, clockKey))),
			),
			Entry("a time field on a data channel",
				timed(ts, onTwo(bind(ts, atKey))),
			),
			Entry("a time field that writes no channel", timed(ts, onTwo())),
			Entry("a time field on a data channel and a field on an index channel",
				timed(ts, onTwo(bind(ts, atKey), bind(sent, timeKey))),
			),
			Entry("no time field and a field on an index channel",
				onTwo(bind(sent, timeKey)),
			),
		)

		It("Should reject two fields of a message on one index channel", func(
			ctx SpecContext,
		) {
			rm := timed(ts, readOf(status, bind(ts, timeKey), bind(sent, timeKey)))
			Expect(resolver.Check(
				ctx, db, []read.Read{readAt(0, plant.Key, rm)}, icds, nil, nil,
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("reads.0.messages.0.bindings.1.channel: channel 1 is also "+
					"written by reads.0.messages.0.bindings.0.channel"),
			))
		})
	})

	Describe("Checker", func() {
		Describe("Read", func() {
			It("Should accept a read whose fields suit their channels", func(
				ctx SpecContext,
			) {
				rm := timed(
					ts,
					readOf(status, bind(ts, timeKey), bind(temp, valueKey)),
				)
				Expect(check(ctx, readAt(0, plant.Key, rm))).To(Succeed())
			})

			It("Should accept a read of a message that gains an unbound field", func(
				ctx SpecContext,
			) {
				rpm := jsonField("rpm", "/rpm", icd.FloatJSONField{})
				grown := jsonMessage("Status", ts, temp, state, raw, flat, ticks, rpm)
				grown.Key = status.Key
				next := plant
				next.Messages = []icd.Message{grown, stamped, frame, line}
				rd := readAt(0, plant.Key, timed(
					ts,
					readOf(status, bind(ts, timeKey), bind(temp, valueKey)),
				))
				icds := map[icd.Key]icd.ICD{plant.Key: next}
				c := MustSucceed(
					resolver.NewChecker(ctx, db, []read.Read{rd}, nil, icds, nil),
				)
				Expect(c.Read(rd, nil)).To(Succeed())
			})

			It("Should accept a message with no time field on one index channel", func(
				ctx SpecContext,
			) {
				rm := readOf(status, bind(temp, valueKey), bind(temp, levelKey))
				Expect(check(ctx, readAt(0, plant.Key, rm))).To(Succeed())
			})

			It("Should accept a message whose channels are on two index channels", func(
				ctx SpecContext,
			) {
				rm := readOf(status, bind(temp, valueKey), bind(temp, pressureKey))
				Expect(check(ctx, readAt(0, plant.Key, rm))).To(Succeed())
			})

			It("Should accept a scaled field on a float channel", func(
				ctx SpecContext,
			) {
				rm := readOf(status, bind(ticks, valueKey))
				Expect(check(ctx, readAt(0, plant.Key, rm))).To(Succeed())
			})

			It("Should accept a read of binary messages and a read of text messages",
				func(ctx SpecContext) {
					Expect(check(ctx,
						readAt(0, plant.Key, readOf(
							frame,
							icd.ReadBinding{Field: count.Base().Key, Channel: totalKey},
							icd.ReadBinding{
								Field:    count.Base().Key,
								DataType: new(telem.Uint8T),
							},
							icd.ReadBinding{Field: level.Base().Key, Channel: valueKey},
							icd.ReadBinding{
								Field:    wide.Base().Key,
								DataType: new(telem.Int16T),
							},
						)),
						readAt(1, plant.Key, readOf(line, icd.ReadBinding{
							Field: volts.Base().Key, Channel: levelKey,
						})),
					)).To(Succeed())
				},
			)

			Describe("Multiplexed binary fields", func() {
				field := func(
					name string,
					offset uint16,
					mux *icd.FieldKey,
					values ...int32,
				) icd.BinaryField {
					return icd.BinaryField{Variant: icd.UnsignedBinaryField{
						BinaryBaseField: icd.BinaryBaseField{
							Key:             uuid.New(),
							Name:            name,
							Scale:           1,
							StartBit:        offset * 8,
							BitLength:       8,
							ByteOrder:       icd.ByteOrderLittleEndian,
							Multiplexor:     mux,
							MultiplexValues: values,
						},
					}}
				}
				var (
					mode  = field("mode", 0, nil)
					a     = field("a", 1, new(mode.Base().Key), 0, 2)
					same  = field("same", 2, new(mode.Base().Key), 2, 0)
					b     = field("b", 3, new(mode.Base().Key), 1)
					plain = field("plain", 4, nil)
					// fallback has a default, so each payload holds it.
					fallback = icd.BinaryField{Variant: icd.UnsignedBinaryField{
						BinaryBaseField: field(
							"fallback", 5, new(mode.Base().Key), 1,
						).Base(),
						Default: new(payload.Unsigned(3)),
					}}
					muxed = icd.Message{
						Key:  uuid.New(),
						Name: "Muxed",
						Payload: icd.Payload{Variant: icd.BinaryPayload{
							Fields: []icd.BinaryField{
								mode,
								a,
								same,
								b,
								plain,
								fallback,
							},
						}},
					}
					panel = icd.ICD{
						Key: uuid.New(), Name: "Panel", Messages: []icd.Message{muxed},
					}
				)
				checkMuxed := func(
					ctx context.Context,
					first, second icd.BinaryField,
					firstCh, secondCh channel.Key,
				) error {
					GinkgoHelper()
					rd := readAt(0, panel.Key, readOf(
						muxed,
						icd.ReadBinding{Field: first.Base().Key, Channel: firstCh},
						icd.ReadBinding{Field: second.Base().Key, Channel: secondCh},
					))
					c := MustSucceed(resolver.NewChecker(
						ctx,
						db,
						[]read.Read{rd},
						nil,
						map[icd.Key]icd.ICD{panel.Key: panel},
						nil,
					))
					return c.Read(rd, nil)
				}

				It("Should accept two fields on one index channel that the same "+
					"multiplexor values select", func(ctx SpecContext) {
					Expect(checkMuxed(ctx, a, same, valueKey, levelKey)).To(Succeed())
				})

				It("Should accept fields that different multiplexor values select on "+
					"two index channels", func(ctx SpecContext) {
					Expect(checkMuxed(ctx, a, b, valueKey, pressureKey)).To(Succeed())
				})

				It("Should accept a multiplexed field with a default and a field that "+
					"each payload holds on one index channel", func(ctx SpecContext) {
					Expect(
						checkMuxed(ctx, plain, fallback, valueKey, levelKey),
					).To(Succeed())
				})

				It("Should accept fields that different multiplexor values select on "+
					"two virtual channels", func(ctx SpecContext) {
					Expect(checkMuxed(ctx, a, b, flowKey, dutyKey)).To(Succeed())
				})

				It("Should accept fields that different multiplexor values select on "+
					"two stored channels with no index channel", func(
					ctx SpecContext,
				) {
					Expect(checkMuxed(ctx, a, b, massKey, volumeKey)).To(Succeed())
				})

				DescribeTable("Should reject two fields on one index channel that "+
					"different multiplexor values select",
					func(ctx SpecContext, second icd.BinaryField, name string) {
						Expect(
							checkMuxed(ctx, a, second, valueKey, levelKey),
						).To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError("reads.0.messages.0.bindings.1: fields a and "+
								name+" write to one index channel, but different "+
								"multiplexor values select them"),
						))
					},
					Entry("another value of the same multiplexor", b, "b"),
					Entry("a field that each payload holds", plain, "plain"),
				)
			})

			It("Should reject a read of messages of different formats", func(
				ctx SpecContext,
			) {
				Expect(check(ctx, readAt(0, plant.Key,
					readOf(line, icd.ReadBinding{
						Field: volts.Base().Key, Channel: levelKey,
					}),
					readOf(frame, icd.ReadBinding{
						Field: count.Base().Key, Channel: totalKey,
					}),
				))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("reads.0.messages.1.message: messages Line and Frame "+
						"have different formats"),
				))
			})

			DescribeTable("Should reject a framed read with the path of the problem",
				func(ctx SpecContext, rm icd.ReadMessage, path, msg string) {
					Expect(check(ctx, framed(readAt(0, plant.Key, rm)))).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(path+": "+msg),
					))
				},
				Entry("a scaled binary field into a channel that is not a float",
					readOf(frame, icd.ReadBinding{
						Field: level.Base().Key, Channel: totalKey,
					}),
					"reads.0.messages.0.bindings.0.channel",
					"scaled field level of kind float cannot read into channel total "+
						"of data type int64",
				),
				Entry("a binary field into a data type that its kind does not suit",
					readOf(frame, icd.ReadBinding{
						Field: count.Base().Key, DataType: new(telem.StringT),
					}),
					"reads.0.messages.0.bindings.0.data_type",
					"field count of kind unsigned cannot read into data type string",
				),
				Entry("an empty data type, which a client from 0.62 sends for none",
					readOf(frame, icd.ReadBinding{
						Field: count.Base().Key, DataType: new(telem.DataType("")),
					}),
					"reads.0.messages.0.bindings.0.data_type",
					"field count of kind unsigned cannot read into data type ",
				),
				Entry(
					"an unsigned binary field into a signed type with no bit for "+
						"the sign",
					readOf(frame, icd.ReadBinding{
						Field: count.Base().Key, DataType: new(telem.Int8T),
					}),
					"reads.0.messages.0.bindings.0.data_type",
					"field count of kind 8-bit unsigned cannot read into data type int8",
				),
				Entry("a binary field into a channel narrower than the field",
					readOf(frame, icd.ReadBinding{
						Field: wide.Base().Key, Channel: smallKey,
					}),
					"reads.0.messages.0.bindings.0.channel",
					"field wide of kind 16-bit integer cannot read into channel small "+
						"of data type int8",
				),
				Entry("a text field into a channel that is not a float",
					readOf(line, icd.ReadBinding{
						Field: volts.Base().Key, Channel: totalKey,
					}),
					"reads.0.messages.0.bindings.0.channel",
					"field volts of kind float cannot read into channel total of "+
						"data type int64",
				),
				Entry("a binary time field",
					icd.ReadMessage{
						Message:  frame.Key,
						Time:     new(count.Base().Key),
						Bindings: []icd.ReadBinding{{Field: count.Base().Key}},
					},
					"reads.0.messages.0.time",
					"the time field count must be a timestamp field",
				),
			)

			It("Should accept a binding to a channel that the lookup does not find",
				func(ctx SpecContext) {
					rm := readOf(status, bind(state, 99))
					Expect(check(ctx, readAt(0, plant.Key, rm))).To(Succeed())
				},
			)

			It("Should accept a data type that the field converts to", func(
				ctx SpecContext,
			) {
				rm := readOf(status, icd.ReadBinding{
					Field: temp.Base().Key, DataType: new(telem.Float32T),
				})
				Expect(check(ctx, readAt(0, plant.Key, rm))).To(Succeed())
			})

			DescribeTable("Should reject a read with the path of the problem",
				func(ctx SpecContext, rm icd.ReadMessage, path, msg string) {
					err := check(ctx, readAt(0, plant.Key, rm))
					Expect(err).To(MatchError(validate.ErrValidation))
					Expect(err).To(MatchError(HavePrefix(path + ": ")))
					Expect(err).To(MatchError(ContainSubstring(msg)))
				},
				Entry("a message that the ICD lacks",
					icd.ReadMessage{Message: uuid.New()},
					"reads.0.messages.0.message",
					"the ICD Plant does not have the message",
				),
				Entry("a field that the message lacks",
					readOf(status, icd.ReadBinding{Field: uuid.New()}),
					"reads.0.messages.0.bindings.0.field",
					"does not exist in message Status",
				),
				Entry(
					"a bytes field at the root",
					readOf(status, icd.ReadBinding{Field: raw.Base().Key}),
					"reads.0.messages.0.bindings.0.field",
					"bytes field raw requires a JSON pointer",
				),
				Entry("a field with a zero scale",
					readOf(status, bind(flat, valueKey)),
					"reads.0.messages.0.bindings.0.field",
					"field flat: scale must be non-zero",
				),
				Entry("a data type that the field kind does not suit",
					readOf(status, icd.ReadBinding{
						Field: state.Base().Key, DataType: new(telem.Float64T),
					}),
					"reads.0.messages.0.bindings.0.data_type",
					"field state of kind string cannot read into data type float64",
				),
				Entry("a channel that the field kind does not convert to",
					readOf(status, bind(state, valueKey)),
					"reads.0.messages.0.bindings.0.channel",
					"field state of kind string cannot read into channel value of "+
						"data type float64",
				),
				Entry("a scaled field with an integer data type",
					readOf(status, icd.ReadBinding{
						Field: ticks.Base().Key, DataType: new(telem.Int64T),
					}),
					"reads.0.messages.0.bindings.0.data_type",
					"scaled field ticks of kind integer cannot read into data type "+
						"int64",
				),
				Entry(
					"a scaled field on an integer channel",
					readOf(status, bind(ticks, totalKey)),
					"reads.0.messages.0.bindings.0.channel",
					"scaled field ticks of kind integer cannot read into channel total "+
						"of data type int64",
				),
				Entry("a time field that is not a timestamp",
					timed(temp, readOf(status, bind(temp, valueKey))),
					"reads.0.messages.0.time",
					"the time field temp must be a timestamp field",
				),
				Entry("a time field with a constant default",
					timed(defaulted, readOf(stamped, bind(defaulted, stampKey))),
					"reads.0.messages.0.time",
					"the time field ts cannot take a constant default",
				),
				Entry("an unbound time field with a constant default",
					timed(defaulted, readOf(stamped)),
					"reads.0.messages.0.time",
					"the time field ts cannot take a constant default",
				),
				Entry("a time field that names no field",
					timed(jsonField("gone", "/gone", icd.TimestampJSONField{}),
						readOf(status, bind(temp, valueKey))),
					"reads.0.messages.0.time", "does not exist in message Status",
				),
				Entry("a field with a constant default on an index channel",
					readOf(stamped, bind(defaulted, timeKey)),
					"reads.0.messages.0.bindings.0.channel",
					"field ts writes to an index channel, so it cannot take a "+
						"constant default",
				),
				Entry("a field that is not a timestamp on an index channel",
					readOf(status, bind(temp, timeKey)),
					"reads.0.messages.0.bindings.0.channel",
					"field temp of kind float cannot read into channel time of data "+
						"type timestamp",
				),
			)

			It("Should reject a channel that an earlier read writes", func(
				ctx SpecContext,
			) {
				rm := readOf(status, bind(temp, valueKey))
				Expect(check(
					ctx, readAt(0, plant.Key, rm), readAt(1, plant.Key, rm),
				)).To(MatchError(
					"reads.1.messages.0.bindings.0.channel: channel 2 is also " +
						"written by reads.0.messages.0.bindings.0.channel",
				))
			})
		})

		Describe("Check", func() {
			// cobs is plant under another key, framed with COBS.
			cobs := plant
			cobs.Key = uuid.New()
			cobs.Name = "Cobs"
			cobs.Framing = &icd.Framing{Variant: icd.CobsFraming{}}

			// checkAll checks reads with a new Checker that holds plant and cobs.
			checkAll := func(
				ctx context.Context,
				keep func(error) bool,
				reads []read.Read,
			) error {
				GinkgoHelper()
				icds := map[icd.Key]icd.ICD{plant.Key: plant, cobs.Key: cobs}
				c := MustSucceed(resolver.NewChecker(ctx, db, reads, nil, icds, nil))
				return c.Check(reads, keep)
			}
			first := readAt(0, plant.Key, readOf(status, bind(temp, valueKey)))

			It("Should accept reads whose fields suit their channels", func(
				ctx SpecContext,
			) {
				Expect(checkAll(ctx, nil, []read.Read{
					first,
					readAt(1, plant.Key, readOf(status, bind(temp, pressureKey))),
				})).To(Succeed())
			})

			It("Should claim the index channel of each read", func(ctx SpecContext) {
				reads := []read.Read{first}
				c := MustSucceed(resolver.NewChecker(
					ctx,
					db,
					reads,
					[]channel.Key{levelKey},
					map[icd.Key]icd.ICD{plant.Key: plant},
					nil,
				))
				Expect(c.Check(reads, nil)).To(Succeed())
				Expect(c.ClaimIndex(levelKey, []string{"a"}, []string{"a", "x"})).
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError("a.x: channel 1 is also written by "+
							"reads.0.messages.0"),
					))
			})

			DescribeTable("Should refuse a problem of the second read unless keep "+
				"goes on past it",
				func(ctx SpecContext, second read.Read, expected string) {
					reads := []read.Read{first, second}
					if second.Framed {
						reads[0] = framed(first)
					}
					Expect(checkAll(ctx, nil, reads)).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(expected),
					))
					Expect(checkAll(ctx, testutil.KeepAt("reads.1."), reads)).
						To(Succeed())
				},
				Entry("a field that its channel cannot take",
					readAt(1, plant.Key, readOf(status, bind(state, pressureKey))),
					"reads.1.messages.0.bindings.0.channel: field state of kind "+
						"string cannot read into channel pressure of data type float64",
				),
				Entry("an index channel that the first read writes",
					readAt(1, plant.Key, readOf(status, bind(temp, levelKey))),
					"reads.1.messages.0: channel 1 is also written by "+
						"reads.0.messages.0",
				),
				Entry(
					"an ICD that frames the stream differently",
					framed(
						readAt(1, cobs.Key, readOf(status, bind(temp, pressureKey))),
					),
					"reads.1.icd: ICDs Plant and Cobs frame the stream differently",
				),
				Entry(
					"a message of the stream that the first read reads",
					framed(
						readAt(1, plant.Key, readOf(status, bind(temp, pressureKey))),
					),
					"reads.1.messages.0.message: message Status is read twice",
				),
				Entry("a message of another format on the stream",
					framed(readAt(1, plant.Key, readOf(line, icd.ReadBinding{
						Field: volts.Base().Key, Channel: pressureKey,
					}))),
					"reads.1.messages.0.message: messages Status and Line have "+
						"different formats",
				),
			)
		})

		Describe("Bind", func() {
			// bindAll binds reads with the Checker of them, which accepts each of them
			// first, and returns the error of the first that it refuses.
			bindAll := func(ctx context.Context, reads ...read.Read) error {
				GinkgoHelper()
				c := MustSucceed(checker(ctx, reads...))
				for _, rd := range reads {
					if _, err := c.Bind(rd); err != nil {
						return err
					}
				}
				return nil
			}

			It("Should return the Source of the read", func(ctx SpecContext) {
				rd := readAt(0, plant.Key, timed(
					ts,
					readOf(status, bind(ts, timeKey), bind(temp, valueKey)),
				))
				c := MustSucceed(checker(ctx, rd))
				Expect(
					MustSucceed(c.Bind(rd)).Groups(),
				).To(Equal([]read.Group{{
					Message:   "Status",
					Index:     timeKey,
					Stamped:   true,
					Channels:  channel.Keys{valueKey},
					DataTypes: []telem.DataType{telem.Float64T},
				}}))
			})

			missing := uuid.New()

			DescribeTable("Should refuse a read with the path of the problem",
				func(ctx SpecContext, rd read.Read, msg string) {
					c := MustSucceed(checker(ctx, rd))
					Expect(c.Bind(rd)).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(msg),
					))
				},
				Entry("an ICD that does not exist",
					readAt(0, missing, readOf(status, bind(temp, valueKey))),
					"reads.0.icd: ICD "+missing.String()+" does not exist",
				),
				Entry("a read of no messages",
					read.Read{
						Path: []string{"reads", "0"},
						ICD:  plant.Key,
						Name: `topic "plant/status"`,
					},
					`reads.0: topic "plant/status": reads no messages`,
				),
				Entry("a read of no messages with no name",
					read.Read{Path: []string{"reads", "0"}, ICD: plant.Key},
					"reads.0: reads no messages",
				),
				Entry("a message that binds no fields",
					readAt(0, plant.Key, readOf(status)),
					`reads.0.messages.0: the task reads no fields of message "Status"`,
				),
				Entry("a binding with no channel",
					readAt(0, plant.Key, readOf(status, bind(temp, 0))),
					"reads.0.messages.0.bindings.0.channel: field temp has no channel",
				),
				Entry("a channel that does not exist",
					readAt(0, plant.Key, readOf(status, bind(temp, 99))),
					"reads.0.messages.0.bindings.0.channel: channel 99 does not exist",
				),
				Entry("two messages that the decoder cannot tell apart",
					readAt(
						0,
						plant.Key,
						readOf(status, bind(temp, valueKey)),
						readOf(status, bind(ts, stampKey)),
					),
					"reads.0: messages Status and Status both have no match rule: "+
						"validation error",
				),
			)

			It("Should take an index channel that the time field binds", func(
				ctx SpecContext,
			) {
				rm := timed(
					ts,
					readOf(status, bind(ts, timeKey), bind(temp, valueKey)),
				)
				Expect(bindAll(ctx, readAt(0, plant.Key, rm))).To(Succeed())
			})

			It("Should take an index channel of two bound channels once", func(
				ctx SpecContext,
			) {
				rm := readOf(status, bind(temp, valueKey), bind(temp, levelKey))
				Expect(bindAll(ctx, readAt(0, plant.Key, rm))).To(Succeed())
			})

			It("Should reject a message that writes the index channel of another", func(
				ctx SpecContext,
			) {
				rd := readAt(
					0,
					plant.Key,
					timed(
						ts,
						readOf(status, bind(ts, timeKey), bind(temp, valueKey)),
					),
					readOf(status, bind(temp, levelKey)),
				)
				Expect(bindAll(ctx, rd)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("reads.0.messages.1: channel 1 is also written by "+
						"reads.0.messages.0.bindings.0.channel"),
				))
			})

			DescribeTable("Should reject two messages that write one index channel",
				func(ctx SpecContext, first icd.ReadMessage, other string) {
					Expect(bindAll(
						ctx,
						readAt(0, plant.Key, first),
						readAt(1, plant.Key, readOf(status, bind(temp, levelKey))),
					)).To(MatchError(
						"reads.1.messages.0: channel 1 is also written by " + other,
					))
				},
				Entry("when neither has a time field",
					readOf(status, bind(temp, valueKey)),
					"reads.0.messages.0",
				),
				Entry(
					"when the other binds its time field to it",
					timed(
						ts,
						readOf(status, bind(ts, timeKey), bind(temp, valueKey)),
					),
					"reads.0.messages.0.bindings.0.channel",
				),
				Entry("when the other writes it among two index channels",
					readOf(status, bind(temp, pressureKey), bind(temp, valueKey)),
					"reads.0.messages.0",
				),
			)
		})

		Describe("Tag", func() {
			// takes is the check of a tag that takes floats.
			takes := func(dt telem.DataType) bool { return dt == telem.Float64T }

			It("Should take a channel that can take the values of the tag", func(
				ctx SpecContext,
			) {
				tags := []channel.Key{valueKey}
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
				Expect(c.Tag(valueKey, []string{"a", "channel"}, takes)).To(Succeed())
				Expect(c.Tag(valueKey, []string{"b", "channel"}, takes)).To(MatchError(
					"b.channel: channel 2 is also written by a.channel",
				))
			})

			It("Should take a channel that the lookup does not find", func(
				ctx SpecContext,
			) {
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, nil, nil, nil))
				Expect(c.Tag(99, []string{"a", "channel"}, takes)).To(Succeed())
			})

			It("Should reject an index channel", func(ctx SpecContext) {
				tags := []channel.Key{timeKey}
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
				err := c.Tag(timeKey, []string{"a", "channel"}, takes)
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).To(MatchError(
					"a.channel: channel time is an index channel",
				))
			})

			It("Should reject a channel that cannot take the values of the tag", func(
				ctx SpecContext,
			) {
				tags := []channel.Key{totalKey}
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
				err := c.Tag(totalKey, []string{"a", "channel"}, takes)
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).To(MatchError(
					"a.channel: channel total of data type int64 cannot take the " +
						"values of a tag",
				))
			})

			It("Should reject a channel that another binding or tag writes", func(
				ctx SpecContext,
			) {
				rd := readAt(0, plant.Key, readOf(status, bind(temp, valueKey)))
				c := MustSucceed(checker(ctx, rd))
				Expect(c.Tag(valueKey, []string{"tag"}, takes)).To(MatchError(
					"tag: channel 2 is also written by " +
						"reads.0.messages.0.bindings.0.channel",
				))
			})
		})

		Describe("BindTag", func() {
			takes := func(telem.DataType) bool { return true }

			It("Should return the channel of the tag", func(ctx SpecContext) {
				tags := []channel.Key{valueKey}
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
				Expect(c.Tag(valueKey, []string{"a", "channel"}, takes)).To(Succeed())
				Expect(c.BindTag(valueKey, []string{"a", "channel"})).
					To(Equal(held[valueKey]))
			})

			It("Should reject a tag whose index channel another tag writes", func(
				ctx SpecContext,
			) {
				tags := []channel.Key{valueKey, levelKey}
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
				Expect(c.Tag(valueKey, []string{"a", "channel"}, takes)).To(Succeed())
				Expect(c.Tag(levelKey, []string{"b", "channel"}, takes)).To(Succeed())
				MustSucceed(c.BindTag(valueKey, []string{"a", "channel"}))
				Expect(c.BindTag(levelKey, []string{"b", "channel"})).Error().
					To(MatchError("b.channel: channel 1 is also written by a.channel"))
			})

			It("Should reject a channel that does not exist", func(ctx SpecContext) {
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, nil, nil, nil))
				Expect(c.BindTag(99, []string{"a", "channel"})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("a.channel: channel 99 does not exist"),
				))
			})
		})

		Describe("Channel", func() {
			It("Should return a channel that the lookup finds", func(ctx SpecContext) {
				tags := []channel.Key{valueKey}
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
				ch, ok := c.Channel(valueKey)
				Expect(ok).To(BeTrue())
				Expect(ch).To(Equal(held[valueKey]))
			})

			It("Should return false for a channel that the lookup does not find",
				func(ctx SpecContext) {
					c := MustSucceed(resolver.NewChecker(ctx, db, nil, nil, nil, nil))
					_, ok := c.Channel(99)
					Expect(ok).To(BeFalse())
				},
			)
		})

		Describe("ClaimIndex", func() {
			It("Should let tags that share a prefix share one index channel", func(
				ctx SpecContext,
			) {
				tags := []channel.Key{valueKey, levelKey}
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
				prefix := []string{"a"}
				Expect(c.ClaimIndex(valueKey, prefix, []string{"a", "x"})).To(Succeed())
				Expect(c.ClaimIndex(levelKey, prefix, []string{"a", "y"})).To(Succeed())
			})

			It("Should reject a tag whose index channel a tag of another prefix "+
				"writes", func(ctx SpecContext) {
				tags := []channel.Key{valueKey, levelKey}
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
				Expect(c.ClaimIndex(valueKey, []string{"a"}, []string{"a", "x"})).
					To(Succeed())
				Expect(c.ClaimIndex(levelKey, []string{"b"}, []string{"b", "y"})).
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError("b.y: channel 1 is also written by a"),
					))
			})

			It("Should reject a tag whose index channel a message binding writes", func(
				ctx SpecContext,
			) {
				rm := timed(ts, readOf(status, bind(ts, timeKey), bind(temp, valueKey)))
				c := MustSucceed(checker(ctx, readAt(0, plant.Key, rm)))
				Expect(c.ClaimIndex(levelKey, []string{"a"}, []string{"a", "x"})).
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError("a.x: channel 1 is also written by "+
							"reads.0.messages.0.bindings.0.channel"),
					))
			})

			It("Should do nothing for a channel that the lookup does not find", func(
				ctx SpecContext,
			) {
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, nil, nil, nil))
				Expect(c.ClaimIndex(99, []string{"a"}, []string{"a", "x"})).
					To(Succeed())
			})

			It("Should do nothing for a channel with no index channel", func(
				ctx SpecContext,
			) {
				tags := []channel.Key{stampKey}
				c := MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
				Expect(c.ClaimIndex(stampKey, []string{"a"}, []string{"a", "x"})).
					To(Succeed())
			})
		})
	})

	Describe("NewChecker", func() {
		It("Should look up the channel of each tag with the channels of reads", func(
			ctx SpecContext,
		) {
			rd := readAt(0, plant.Key, readOf(status, bind(temp, valueKey)))
			Expect(resolver.NewChecker(
				ctx, db, []read.Read{rd}, []channel.Key{levelKey, valueKey}, nil, nil,
			)).Error().ToNot(HaveOccurred())
			Expect(asked).To(HaveExactElements(ConsistOf(levelKey, valueKey)))
		})

		It("Should name the read in the error of a message that the ICD lacks",
			func(ctx SpecContext) {
				rd := readAt(0, plant.Key, icd.ReadMessage{Message: uuid.New()})
				rd.Name = `topic "plant/x"`
				Expect(check(ctx, rd)).To(MatchError(
					`reads.0.messages.0.message: topic "plant/x": the ICD Plant does ` +
						"not have the message",
				))
			},
		)

		It("Should retrieve an ICD that the given ICDs lack", func(ctx SpecContext) {
			stored := icd.ICD{Name: "Stored", Messages: []icd.Message{status}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &stored)
			})).To(Succeed())
			Expect(check(ctx, readAt(
				0, stored.Key, icd.ReadMessage{Message: uuid.New()},
			))).To(MatchError(
				ContainSubstring("the ICD Stored does not have the message"),
			))
		})

		It("Should skip a read whose ICD does not exist", func(ctx SpecContext) {
			Expect(check(ctx, readAt(
				0, uuid.New(), icd.ReadMessage{Message: uuid.New()},
			))).To(Succeed())
		})

		It("Should look up each channel that a binding names once", func(
			ctx SpecContext,
		) {
			Expect(check(
				ctx,
				readAt(0, plant.Key, readOf(status, bind(temp, valueKey))),
				readAt(1, plant.Key, readOf(
					stamped,
					bind(defaulted, stampKey),
					icd.ReadBinding{Field: defaulted.Base().Key},
				)),
				readAt(2, uuid.New(), readOf(status, bind(temp, valueKey))),
			)).To(Succeed())
			Expect(asked).To(HaveExactElements(ConsistOf(valueKey, stampKey)))
		})

		Describe("Enumerations that a write has yet to create", func() {
			pending := enumeration.Enumeration{
				Key:     uuid.New(),
				Name:    "Mode",
				Entries: []enumeration.Entry{{Key: "on", Value: 1, Name: "On"}},
			}
			mode := jsonField("mode", "/mode", icd.FloatJSONField{States: &icd.States{
				Enumeration: pending.Key,
				Words:       []icd.Word{{Text: "ON", Entry: "on"}},
			}})
			msg := jsonMessage("Mode", mode)
			ic := icd.ICD{
				Key:      uuid.New(),
				Name:     "Pending",
				Messages: []icd.Message{msg},
			}
			rd := readAt(0, ic.Key, readOf(msg, bind(mode, valueKey)))
			// bindWith binds rd with the Checker that holds ic and enumerations.
			bindWith := func(
				ctx context.Context,
				enumerations []enumeration.Enumeration,
			) error {
				GinkgoHelper()
				c := MustSucceed(resolver.NewChecker(
					ctx,
					db,
					[]read.Read{rd},
					nil,
					map[icd.Key]icd.ICD{ic.Key: ic},
					enumerations,
				))
				Expect(c.Read(rd, nil)).To(Succeed())
				_, err := c.Bind(rd)
				return err
			}

			It("Should hold an enumeration that a field links", func(ctx SpecContext) {
				Expect(bindWith(ctx, []enumeration.Enumeration{pending})).To(Succeed())
			})

			It("Should refuse a field whose enumeration it does not hold", func(
				ctx SpecContext,
			) {
				Expect(bindWith(ctx, nil)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"enumeration "+pending.Key.String()+" does not exist",
					)),
				))
			})
		})

		It("Should return the error of the channel lookup", func(ctx SpecContext) {
			resolver = read.NewResolver(icdSvc, func(
				context.Context,
				gorp.Snapshot,
				[]channel.Key,
			) (map[channel.Key]icdv0.Channel, error) {
				return nil, errors.New("no channels")
			})
			rd := readAt(0, plant.Key, readOf(status, bind(temp, valueKey)))
			Expect(
				resolver.NewChecker(ctx, db, []read.Read{rd}, nil, nil, nil),
			).Error().To(MatchError("no channels"))
		})
	})

	Describe("Hash", func() {
		var ic icd.ICD
		BeforeEach(func(ctx SpecContext) {
			ic = icd.ICD{Name: "Plant", Messages: []icd.Message{status, stamped}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
		})
		sum := func(ctx context.Context, reads ...read.Read) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(resolver.Hash(ctx, db, &h, reads)).To(Succeed())
			return h.Sum()
		}
		// setPointer sets the pointer of f, a field of m, to pointer.
		setPointer := func(
			ctx context.Context,
			m icd.Message,
			f icd.JSONField,
			pointer string,
		) {
			GinkgoHelper()
			path := []string{
				"messages", m.Key.String(),
				"payload", "fields", f.Base().Key.String(),
				"pointer",
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Apply(ctx, ic.Key, icd.NewSetAction(
					icd.SetPayload{Path: path, Value: pointer},
				))
			})).To(Succeed())
		}

		It("Should give the same sum for the same reads", func(ctx SpecContext) {
			rd := readAt(0, ic.Key, readOf(status, bind(temp, valueKey)))
			Expect(sum(ctx, rd)).To(Equal(sum(ctx, rd)))
		})

		It("Should change when the payload of a read message changes", func(
			ctx SpecContext,
		) {
			rd := readAt(0, ic.Key, readOf(status, bind(temp, valueKey)))
			before := sum(ctx, rd)
			setPointer(ctx, status, temp, "/temperature")
			Expect(sum(ctx, rd)).ToNot(Equal(before))
		})

		It("Should not change when a message that no read reads changes", func(
			ctx SpecContext,
		) {
			rd := readAt(0, ic.Key, readOf(status, bind(temp, valueKey)))
			before := sum(ctx, rd)
			setPointer(ctx, stamped, defaulted, "/stamp")
			Expect(sum(ctx, rd)).To(Equal(before))
		})

		// reframed creates a copy of ic, under a new key, that frames with framing.
		reframed := func(ctx context.Context, framing icd.Framing) icd.Key {
			GinkgoHelper()
			other := ic
			other.Key = uuid.New()
			other.Framing = &framing
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			return other.Key
		}

		It("Should cover the framing of the ICD of a framed read", func(
			ctx SpecContext,
		) {
			rm := readOf(status, bind(temp, valueKey))
			cobs := reframed(ctx, icd.Framing{Variant: icd.CobsFraming{}})
			Expect(sum(ctx, framed(readAt(0, cobs, rm)))).
				ToNot(Equal(sum(ctx, framed(readAt(0, ic.Key, rm)))))
		})

		It("Should not cover the framing of the ICD of a read", func(
			ctx SpecContext,
		) {
			rm := readOf(status, bind(temp, valueKey))
			cobs := reframed(ctx, icd.Framing{Variant: icd.CobsFraming{}})
			Expect(sum(ctx, readAt(0, cobs, rm))).
				To(Equal(sum(ctx, readAt(0, ic.Key, rm))))
		})

		It("Should mark a read of a message that the ICD lacks", func(
			ctx SpecContext,
		) {
			lacked := readAt(0, ic.Key, icd.ReadMessage{Message: uuid.New()})
			Expect(sum(ctx, lacked)).ToNot(Equal(sum(ctx, readAt(0, ic.Key))))
		})

		It("Should fail for an ICD that does not exist", func(ctx SpecContext) {
			h := content.NewHash()
			Expect(resolver.Hash(ctx, db, &h, []read.Read{readAt(0, uuid.New())})).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("HashChannels", func() {
		sum := func(ctx context.Context, reads ...read.Read) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(resolver.HashChannels(ctx, db, &h, reads)).To(Succeed())
			return h.Sum()
		}

		It("Should look up the channel of each binding, in order", func(
			ctx SpecContext,
		) {
			sum(ctx, readAt(
				0,
				plant.Key,
				readOf(status, bind(temp, valueKey), bind(ts, timeKey)),
			))
			Expect(asked).To(Equal([][]channel.Key{{valueKey, timeKey}}))
		})

		It("Should change when a binding names a channel of another data type", func(
			ctx SpecContext,
		) {
			Expect(
				sum(ctx, readAt(0, plant.Key, readOf(status, bind(temp, valueKey)))),
			).
				ToNot(Equal(
					sum(
						ctx,
						readAt(0, plant.Key, readOf(status, bind(temp, totalKey))),
					),
				))
		})

		It("Should skip a binding of a channel that a client has yet to create",
			func(ctx SpecContext) {
				Expect(sum(ctx, readAt(0, plant.Key, readOf(status, bind(temp, 0))))).
					To(Equal(sum(ctx)))
				Expect(asked).To(BeEmpty())
			},
		)
	})
})
