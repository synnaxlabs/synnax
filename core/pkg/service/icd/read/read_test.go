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
	"fmt"
	"io"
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
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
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
	totalKey channel.Key = 5
	smallKey channel.Key = 6
	nameKey  channel.Key = 7
	liveKey  channel.Key = 8
)

// held holds the channels that the channel lookup of the specs finds.
var held = map[channel.Key]icdv0.Channel{
	timeKey:  {Name: "time", DataType: telem.TimestampT},
	valueKey: {Name: "value", DataType: telem.Float64T},
	stampKey: {Name: "stamp", DataType: telem.TimestampT, Virtual: true},
	liveKey:  {Name: "live", DataType: telem.Float64T, Virtual: true},
	levelKey: {Name: "level", DataType: telem.Float64T},
	totalKey: {Name: "total", DataType: telem.Int64T},
	smallKey: {Name: "small", DataType: telem.Int8T},
	nameKey:  {Name: "name", DataType: telem.StringT},
}

func bind(f icd.JSONField, key channel.Key) icd.ReadBinding {
	return icd.ReadBinding{Field: f.Base().Key, Channel: key}
}

// framed returns rd as a read that splits a byte stream with the framing of its ICD.
func framed(rd read.Read) read.Read {
	rd.Framed = true
	return rd
}

// scaled returns b with a scale.
func scaled(b icd.ReadBinding) icd.ReadBinding {
	b.Scale = new(uuid.New())
	return b
}

// saving returns b with its raw readings saved to the channel with key.
func saving(b icd.ReadBinding, key channel.Key) icd.ReadBinding {
	b.Raw = &scale.RawReadings{Channel: key}
	return b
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

// errStoreRead is the error of each read of an unreadable snapshot.
var errStoreRead = errors.New("the store cannot read")

// unreadable is a snapshot whose store fails each read.
type unreadable struct{ gorp.Snapshot }

func (unreadable) Get([]byte, ...any) ([]byte, io.Closer, error) {
	return nil, nil, errStoreRead
}

func (unreadable) OpenIterator(kv.IteratorOptions) (kv.Iterator, error) {
	return nil, errStoreRead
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

	// tagAt returns a tag with no scale, at path of a config, whose values key takes.
	tagAt := func(path string, key channel.Key) read.Tag {
		return read.Tag{Path: []string{path}, Name: "tag " + path, Channel: key}
	}

	// scaledTag returns tagAt with a new scale of slope 125.
	scaledTag := func(ctx context.Context, path string, key channel.Key) read.Tag {
		GinkgoHelper()
		tag := tagAt(path, key)
		tag.Scale = new(MustSucceed(scaletestutil.Create(ctx, db, scales, "")))
		return tag
	}

	// tagChecker returns a Checker of tags.
	tagChecker := func(ctx context.Context, tags ...read.Tag) read.Checker {
		GinkgoHelper()
		return MustSucceed(resolver.NewChecker(ctx, db, nil, tags, nil, nil))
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
				readAt(1, plant.Key, readOf(status, bind(temp, levelKey))),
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

		DescribeTable("Should name a field that is gone when it shares a channel",
			func(ctx SpecContext, gone icd.ReadMessage, name string) {
				Expect(resolver.Check(ctx, db, []read.Read{
					readAt(0, plant.Key, gone),
					readAt(1, plant.Key, readOf(status, bind(temp, valueKey))),
				}, icds, nil, testutil.KeepAt("reads.0."))).To(MatchError(
					"reads.1.messages.0.bindings.0.channel: " + name +
						" and field temp of message Status both use channel value. " +
						"Give each its own channel.",
				))
			},
			Entry("from its message", icd.ReadMessage{
				Message:  status.Key,
				Bindings: []icd.ReadBinding{{Field: uuid.New(), Channel: valueKey}},
			}, "a field that message Status does not have"),
			Entry("with its message", icd.ReadMessage{
				Message:  uuid.New(),
				Bindings: []icd.ReadBinding{{Field: uuid.New(), Channel: valueKey}},
			}, "a field of a message that the ICD Plant does not have"),
		)

		It("Should refuse a used channel in a read whose message is gone", func(
			ctx SpecContext,
		) {
			gone := readAt(1, plant.Key, icd.ReadMessage{
				Message:  uuid.New(),
				Bindings: []icd.ReadBinding{{Field: uuid.New(), Channel: valueKey}},
			})
			gone.Name = "topic plant/x"
			Expect(resolver.Check(ctx, db, []read.Read{
				readAt(0, plant.Key, readOf(status, bind(temp, valueKey))),
				gone,
			}, icds, nil, testutil.KeepAt("reads.1.messages.0.message"))).To(MatchError(
				"reads.1.messages.0.bindings.0.channel: field temp of message Status " +
					"and a field of a message that the ICD Plant does not have " +
					"(topic plant/x) both use channel value. Give each its own channel.",
			))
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
						readAt(1, key, readOf(status, bind(temp, levelKey))),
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

		DescribeTable("Should accept and bind each line of the time rule",
			func(ctx SpecContext, rm icd.ReadMessage) {
				rd := readAt(0, plant.Key, rm)
				Expect(resolver.Check(ctx, db, []read.Read{rd}, icds, nil, nil)).
					To(Succeed())
				MustSucceed(MustSucceed(checker(ctx, rd)).Bind(rd))
			},
			Entry("no time field", readOf(status, bind(temp, valueKey))),
			Entry("a time field on a stored channel",
				timed(ts, readOf(status, bind(ts, timeKey), bind(temp, valueKey))),
			),
			Entry("a time field that writes no channel",
				timed(ts, readOf(status, bind(temp, valueKey))),
			),
			Entry("a timestamp field that is not the time field",
				readOf(status, bind(ts, timeKey), bind(temp, valueKey)),
			),
		)

		It("Should reject two fields of a message on one channel", func(
			ctx SpecContext,
		) {
			rm := timed(ts, readOf(status, bind(ts, timeKey), bind(sent, timeKey)))
			Expect(resolver.Check(
				ctx, db, []read.Read{readAt(0, plant.Key, rm)}, icds, nil, nil,
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"reads.0.messages.0.bindings.1.channel: field ts of message "+
						"Status and field sent of message Status both use channel time. "+
						"Give each its own channel.",
				),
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

			It("Should accept a field on two channels", func(
				ctx SpecContext,
			) {
				rm := readOf(status, bind(temp, valueKey), bind(temp, levelKey))
				Expect(check(ctx, readAt(0, plant.Key, rm))).To(Succeed())
			})

			It("Should accept a scaled field on a float channel", func(
				ctx SpecContext,
			) {
				rm := readOf(status, bind(ticks, valueKey))
				Expect(check(ctx, readAt(0, plant.Key, rm))).To(Succeed())
			})

			DescribeTable("Should accept a field read through a scale",
				func(ctx SpecContext, f icd.JSONField, key channel.Key) {
					rm := readOf(status, scaled(bind(f, key)))
					Expect(check(ctx, readAt(0, plant.Key, rm))).To(Succeed())
				},
				Entry("on a float channel", temp, valueKey),
				Entry("on an integer channel", temp, totalKey),
				Entry("with a scale of its own on an integer channel", ticks, totalKey),
			)

			It("Should ignore the data type of a binding that holds a channel", func(
				ctx SpecContext,
			) {
				b := scaled(bind(ticks, valueKey))
				b.DataType = new(telem.Int64T)
				Expect(check(ctx, readAt(0, plant.Key, readOf(status, b)))).
					To(Succeed())
			})

			DescribeTable("Should accept a field that saves its raw readings",
				func(ctx SpecContext, b icd.ReadBinding) {
					Expect(check(ctx, readAt(0, plant.Key, readOf(status, b)))).
						To(Succeed())
				},
				Entry("to a float channel", saving(bind(temp, valueKey), levelKey)),
				Entry("to a channel that a client has yet to create",
					saving(bind(temp, valueKey), 0),
				),
				Entry("from a field read through a scale into an integer channel",
					saving(scaled(bind(temp, totalKey)), levelKey),
				),
			)

			DescribeTable(
				"Should reject a channel that cannot take raw readings",
				func(ctx SpecContext, b icd.ReadBinding, msg string) {
					Expect(check(ctx, readAt(0, plant.Key, readOf(status, b)))).
						To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(
								"reads.0.messages.0.bindings.0.raw.channel: "+msg,
							),
						))
				},
				Entry("a channel that does not hold numbers",
					saving(bind(state, nameKey), nameKey),
					"channel name of data type string cannot take raw readings",
				),
				Entry("a channel that the field does not suit",
					saving(scaled(bind(temp, valueKey)), totalKey),
					"field temp of kind float cannot read into channel total of data "+
						"type int64",
				),
				Entry("a stored channel when the channel of the field is virtual",
					saving(bind(temp, liveKey), valueKey),
					"channel value stores its samples, but channel live is virtual, "+
						"so its raw readings have no time",
				),
				Entry(
					"the channel of the field",
					saving(bind(temp, valueKey), valueKey),
					"field temp of message Status and raw readings of field temp of "+
						"message Status both use channel value. Give each its own "+
						"channel.",
				),
			)

			It("Should reject the channel of the raw readings of another field", func(
				ctx SpecContext,
			) {
				Expect(check(ctx, readAt(0, plant.Key, readOf(
					status,
					saving(bind(temp, valueKey), levelKey),
					bind(ticks, levelKey),
				)))).To(MatchError(
					"reads.0.messages.0.bindings.1.channel: raw readings of field temp " +
						"of message Status and field ticks of message Status both use " +
						"channel level. Give each its own channel.",
				))
			})

			DescribeTable(
				"Should let only fields share a virtual channel, and only when "+
					"the read allows it",
				func(ctx SpecContext, shared bool, expected OmegaMatcher, bs ...icd.ReadBinding) {
					rd := readAt(0, plant.Key, readOf(status, bs...))
					rd.VirtualShared = shared
					Expect(check(ctx, rd)).To(expected)
				},
				Entry("two fields", true, Succeed(),
					bind(temp, liveKey), scaled(bind(ticks, liveKey))),
				Entry("two fields of a read that does not share", false,
					MatchError(ContainSubstring("both use channel live")),
					bind(temp, liveKey), scaled(bind(ticks, liveKey))),
				Entry("two fields on a stored channel", true,
					MatchError(ContainSubstring("both use channel value")),
					bind(temp, valueKey), bind(ticks, valueKey)),
				Entry("a field and its raw readings", true,
					MatchError(ContainSubstring("both use channel live")),
					saving(scaled(bind(temp, liveKey)), liveKey)),
				Entry("the raw readings of a field and a later field", true,
					MatchError(ContainSubstring("both use channel live")),
					saving(bind(temp, valueKey), liveKey), bind(ticks, liveKey)),
			)

			It("Should name a field that reads into one channel twice", func(
				ctx SpecContext,
			) {
				Expect(check(ctx, readAt(0, plant.Key, readOf(
					status, bind(temp, valueKey), bind(temp, valueKey),
				)))).To(MatchError(
					"reads.0.messages.0.bindings.1.channel: Two entries for field temp " +
						"of message Status use channel value. Give each its own channel.",
				))
			})

			It("Should name the ICD of each read when there are several", func(
				ctx SpecContext,
			) {
				other := plant
				other.Key, other.Name = uuid.New(), "Pump"
				both := map[icd.Key]icd.ICD{plant.Key: plant, other.Key: other}
				Expect(resolver.Check(ctx, db, []read.Read{
					readAt(0, plant.Key, readOf(status, bind(temp, valueKey))),
					readAt(1, other.Key, readOf(status, bind(temp, valueKey))),
				}, both, nil, nil)).To(MatchError(
					"reads.1.messages.0.bindings.0.channel: field temp of message " +
						"Status of ICD Plant and field temp of message Status of ICD " +
						"Pump both use channel value. Give each its own channel.",
				))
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

			It("Should accept fields that different multiplexor values select", func(
				ctx SpecContext,
			) {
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
				mode := field("mode", 0, nil)
				a := field("a", 1, new(mode.Base().Key), 0)
				b := field("b", 2, new(mode.Base().Key), 1)
				muxed := icd.Message{
					Key:  uuid.New(),
					Name: "Muxed",
					Payload: icd.Payload{Variant: icd.BinaryPayload{
						Fields: []icd.BinaryField{mode, a, b},
					}},
				}
				panel := icd.ICD{
					Key: uuid.New(), Name: "Panel", Messages: []icd.Message{muxed},
				}
				rd := readAt(0, panel.Key, readOf(
					muxed,
					icd.ReadBinding{Field: a.Base().Key, Channel: valueKey},
					icd.ReadBinding{Field: b.Base().Key, Channel: levelKey},
				))
				c := MustSucceed(resolver.NewChecker(
					ctx,
					db,
					[]read.Read{rd},
					nil,
					map[icd.Key]icd.ICD{panel.Key: panel},
					nil,
				))
				Expect(c.Read(rd, nil)).To(Succeed())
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
				Entry("a field that is enabled and disabled",
					func() icd.ReadMessage {
						b := icd.ReadBinding{Field: temp.Base().Key}
						rm := readOf(status, b)
						rm.DisabledBindings = []icd.ReadBinding{b}
						return rm
					}(),
					"reads.0.messages.0.disabled_bindings.0.field",
					"is enabled and disabled at the same time",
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
				Entry("a field that holds no number read through a scale",
					readOf(status, scaled(bind(state, valueKey))),
					"reads.0.messages.0.bindings.0.channel",
					"field state of kind string cannot take a scale",
				),
				Entry("a field read through a scale into a channel of no numbers",
					readOf(status, scaled(bind(temp, timeKey))),
					"reads.0.messages.0.bindings.0.channel",
					"field temp with a scale cannot read into channel time of data "+
						"type timestamp",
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
				Entry("a field that is not a timestamp on a timestamp channel",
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
					"reads.1.messages.0.bindings.0.channel: Two entries for field temp " +
						"of message Status use channel value. Give each its own channel.",
				))
			})
		})

		Describe("Bind", func() {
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
					Stamped:   true,
					Channels:  channel.Keys{timeKey, valueKey},
					DataTypes: []telem.DataType{telem.TimestampT, telem.Float64T},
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
		})

		Describe("Tag", func() {
			// takes is the check of a tag that takes floats.
			takes := func(dt telem.DataType) bool { return dt == telem.Float64T }

			It("Should take a channel that can take the values of the tag", func(
				ctx SpecContext,
			) {
				c := tagChecker(ctx, tagAt("a", valueKey))
				Expect(c.Tag(tagAt("a", valueKey), takes)).To(Succeed())
				Expect(c.Tag(tagAt("b", valueKey), takes)).To(MatchError(
					"b.channel: tag a and tag b both use channel value. Give each its " +
						"own channel.",
				))
			})

			It("Should take a channel that the lookup does not find once", func(
				ctx SpecContext,
			) {
				c := tagChecker(ctx)
				Expect(c.Tag(tagAt("a", 99), takes)).To(Succeed())
				Expect(c.Tag(tagAt("b", 99), takes)).To(MatchError(
					"b.channel: tag a and tag b both use a channel that does not " +
						"exist. Give each its own channel.",
				))
			})

			It("Should reject a channel that cannot take the values of the tag", func(
				ctx SpecContext,
			) {
				tag := tagAt("a", totalKey)
				err := tagChecker(ctx, tag).Tag(tag, takes)
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).To(MatchError(
					"a.channel: channel total of data type int64 cannot take the " +
						"values of a tag",
				))
			})

			It("Should reject a scaled tag on a channel that holds no numbers", func(
				ctx SpecContext,
			) {
				tag := scaledTag(ctx, "a", nameKey)
				err := tagChecker(ctx, tag).
					Tag(tag, func(telem.DataType) bool { return true })
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).To(MatchError(
					"a.channel: channel name of data type string cannot take scaled " +
						"values",
				))
			})

			DescribeTable("The channel of the raw readings",
				func(ctx SpecContext, key, rawKey channel.Key, msg string) {
					tag := tagAt("a", key)
					tag.Raw = &scale.RawReadings{Channel: rawKey}
					err := tagChecker(ctx, tag).
						Tag(tag, func(telem.DataType) bool { return true })
					if msg == "" {
						Expect(err).ToNot(HaveOccurred())
						return
					}
					Expect(err).To(SatisfyAll(
						MatchError(validate.ErrValidation), MatchError(msg),
					))
				},
				Entry("Should be able to hold numbers", valueKey, levelKey, ""),
				Entry("Should be able to be one that a client has yet to create",
					valueKey, channel.Key(0), "",
				),
				Entry("Should not hold text", valueKey, nameKey,
					"a.raw.channel: channel name of data type string cannot take raw "+
						"readings",
				),
				Entry("Should not belong to a tag that holds text", nameKey, valueKey,
					"a.raw.channel: channel name of data type string has no raw "+
						"readings, because it does not hold numbers",
				),
				Entry("Should not be the channel of the tag", valueKey, valueKey,
					"a.raw.channel: tag a and raw readings of tag a both use channel "+
						"value. Give each its own channel.",
				),
				Entry("Should be virtual when the channel of the tag is",
					liveKey, valueKey,
					"a.raw.channel: channel value stores its samples, but channel "+
						"live is virtual, so its raw readings have no time",
				),
			)

			It("Should reject a channel that another binding or tag writes", func(
				ctx SpecContext,
			) {
				rd := readAt(0, plant.Key, readOf(status, bind(temp, valueKey)))
				c := MustSucceed(checker(ctx, rd))
				Expect(c.Tag(tagAt("tag", valueKey), takes)).To(MatchError(
					"tag.channel: field temp of message Status and tag tag both use " +
						"channel value. Give each its own channel.",
				))
			})
		})

		Describe("BindTag", func() {
			It("Should return the channel of a tag with no scale", func(
				ctx SpecContext,
			) {
				tag := tagAt("a", valueKey)
				Expect(tagChecker(ctx, tag).BindTag(tag)).
					To(Equal(read.BoundTag{Channel: held[valueKey]}))
			})

			It("Should return the channel of the raw readings of a tag", func(
				ctx SpecContext,
			) {
				tag := tagAt("a", valueKey)
				tag.Raw = &scale.RawReadings{Channel: levelKey}
				Expect(tagChecker(ctx, tag).BindTag(tag)).To(Equal(read.BoundTag{
					Channel: held[valueKey], Raw: new(held[levelKey]),
				}))
			})

			DescribeTable("Should reject raw readings with no channel to take them",
				func(ctx SpecContext, key channel.Key, msg string) {
					tag := tagAt("a", valueKey)
					tag.Raw = &scale.RawReadings{Channel: key}
					Expect(tagChecker(ctx, tag).BindTag(tag)).Error().To(SatisfyAll(
						MatchError(validate.ErrValidation), MatchError(msg),
					))
				},
				Entry("a channel that a client has yet to create", channel.Key(0),
					"a.raw.channel: the tag saves its raw readings, but has no "+
						"channel for them",
				),
				Entry("a channel that does not exist", channel.Key(99),
					"a.raw.channel: channel 99 does not exist",
				),
			)

			It("Should return the converter of a scaled tag", func(ctx SpecContext) {
				tag := scaledTag(ctx, "a", totalKey)
				c := tagChecker(ctx, tag)
				bound := MustSucceed(c.BindTag(tag))
				Expect(bound.Channel).To(Equal(held[totalKey]))
				Expect(bound.Converter.Convert(telem.NewSeriesV(0.5).Data)).
					To(Equal(telem.NewSeriesV[int64](62).Data))
				message, _ := c.Scaler().Warning()
				Expect(message).To(Equal("Scaled values lose their fraction"))
			})

			It("Should reject a channel that does not exist", func(ctx SpecContext) {
				Expect(tagChecker(ctx).BindTag(tagAt("a", 99))).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("a.channel: channel 99 does not exist"),
				))
			})

			It("Should reject a scale that does not exist", func(ctx SpecContext) {
				tag := tagAt("a", valueKey)
				tag.Scale = new(uuid.New())
				Expect(tagChecker(ctx, tag).BindTag(tag)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(fmt.Sprintf(
						"a.scale: scale %s of channel value does not exist", tag.Scale,
					)),
				))
			})
		})
	})

	Describe("NewChecker", func() {
		It("Should look up the channel of each tag with the channels of reads", func(
			ctx SpecContext,
		) {
			rd := readAt(0, plant.Key, readOf(status, bind(temp, valueKey)))
			Expect(resolver.NewChecker(
				ctx,
				db,
				[]read.Read{rd},
				[]read.Tag{{Channel: levelKey}, {Channel: valueKey}},
				nil,
				nil,
			)).Error().ToNot(HaveOccurred())
			Expect(asked).To(HaveExactElements(ConsistOf(levelKey, valueKey)))
		})

		It("Should look up the channels of the raw readings", func(ctx SpecContext) {
			rd := readAt(0, plant.Key, readOf(
				status,
				saving(bind(temp, valueKey), levelKey),
				saving(bind(flat, totalKey), 0),
			))
			raw := scale.RawReadings{Channel: smallKey}
			Expect(resolver.NewChecker(
				ctx, db, []read.Read{rd}, []read.Tag{{Raw: &raw}}, nil, nil,
			)).Error().ToNot(HaveOccurred())
			Expect(asked).To(HaveExactElements(
				ConsistOf(valueKey, levelKey, totalKey, smallKey),
			))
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

		It("Should return the error of a failed ICD read", func(ctx SpecContext) {
			rd := readAt(0, uuid.New(), readOf(status))
			Expect(resolver.NewChecker(
				ctx, unreadable{Snapshot: db}, []read.Read{rd}, nil, nil, nil,
			)).Error().To(MatchError(errStoreRead))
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
			other.Key, other.Handle, other.Name = uuid.New(), "", "Framed plant"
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

		It("Should cover the scale of a binding", func(ctx SpecContext) {
			key := MustSucceed(scaletestutil.Create(ctx, db, scales, "V"))
			b := bind(temp, valueKey)
			plain := sum(ctx, readAt(0, ic.Key, readOf(status, b)))
			b.Scale = &key
			rd := readAt(0, ic.Key, readOf(status, b))
			before := sum(ctx, rd)
			Expect(before).ToNot(Equal(plain))
			Expect(scaletestutil.Set(ctx, db, scales, key, 250, "curve", "slope")).
				To(Succeed())
			Expect(sum(ctx, rd)).ToNot(Equal(before))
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

		It("Should look up the channel of the raw readings after its own", func(
			ctx SpecContext,
		) {
			sum(ctx, readAt(0, plant.Key, readOf(
				status, saving(bind(temp, valueKey), levelKey), bind(ts, timeKey),
			)))
			Expect(asked).To(Equal([][]channel.Key{{valueKey, levelKey, timeKey}}))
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
