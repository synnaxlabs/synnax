// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/pb"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func jsonBase(name string) icd.JSONBaseField {
	return icd.JSONBaseField{Key: uuid.New(), Name: name, Scale: 1, Pointer: "/" + name}
}

// states returns states that link a new enumeration with one word, text.
func states(text string) *icd.States {
	return &icd.States{
		Enumeration: uuid.New(),
		Words:       []icd.Word{{Text: text, Entry: "e"}},
	}
}

func jsonMessage(match icd.JSONMatchVariant) icd.ICD {
	return icd.ICD{
		Key:  uuid.New(),
		Name: "Rig",
		Messages: []icd.Message{{
			Key:     uuid.New(),
			Name:    "Status",
			Replies: []icd.MessageKey{},
			Payload: icd.Payload{Variant: icd.JSONPayload{
				Match: &icd.JSONMatch{Variant: match},
				Fields: []icd.JSONField{{Variant: icd.JSONJSONField{
					JSONBaseField: jsonBase("raw"),
				}}},
			}},
		}},
	}
}

var _ = Describe("Translator", func() {
	It("Should round trip an ICD with every payload and field variant", func() {
		mode := uuid.New()
		status := uuid.New()
		ic := icd.ICD{
			Key:  uuid.New(),
			Name: "Rig",
			Messages: []icd.Message{
				{
					Key:       uuid.New(),
					Name:      "Engine",
					CycleTime: new(100 * telem.Millisecond),
					Replies:   []icd.MessageKey{status},
					ReplyTime: new(250 * telem.Millisecond),
					Payload: icd.Payload{Variant: icd.BinaryPayload{
						Length: new(uint16(8)),
						Identifier: &icd.Identifier{Variant: icd.CANIdentifier{
							ID:              0x100,
							Extended:        true,
							Fd:              true,
							BitrateSwitched: true,
							Mask:            new(uint32(0x7FF)),
							Transport: icd.Transport{
								Variant: icd.FastPacketTransport{},
							},
						}},
						Fields: []icd.BinaryField{
							{Variant: icd.UnsignedBinaryField{
								Key:       mode,
								Name:      "mode",
								Scale:     1,
								BitLength: 4,
								ByteOrder: icd.ByteOrderLittleEndian,
								Default:   new(payload.Unsigned(1)),
							}},
							{Variant: icd.IntegerBinaryField{
								Key:             uuid.New(),
								Name:            "rpm",
								Scale:           0.25,
								Offset:          -40,
								Units:           "rpm",
								Min:             new(0.0),
								Max:             new(8000.0),
								StartBit:        15,
								BitLength:       16,
								ByteOrder:       icd.ByteOrderBigEndian,
								Multiplexor:     &mode,
								MultiplexValues: []int32{1, 3},
								Default:         new(payload.Integer(-5)),
							}},
						},
					}},
				},
				{
					Key:     uuid.New(),
					Name:    "Line",
					Replies: []icd.MessageKey{},
					Payload: icd.Payload{Variant: icd.TextPayload{
						Delimiter: ";",
						Prefix:    "$GP",
						Fields: []icd.TextField{
							{Variant: icd.DelimitedTextField{
								Key:      uuid.New(),
								Name:     "speed",
								Scale:    1,
								Units:    "m/s",
								Position: 2,
								Default:  new(payload.Float(0.5)),
							}},
							{Variant: icd.TaggedTextField{
								Key:   uuid.New(),
								Name:  "heading",
								Scale: 1,
								Tag:   "HDG=",
							}},
						},
					}},
				},
				{
					Key:     status,
					Name:    "Status",
					Replies: []icd.MessageKey{},
					Payload: icd.Payload{Variant: icd.JSONPayload{
						Match: &icd.JSONMatch{Variant: icd.StringJSONMatch{
							JSONBaseMatch: icd.JSONBaseMatch{Pointer: "/kind"},
							Value:         "status",
						}},
						Fields: []icd.JSONField{
							{Variant: icd.FloatJSONField{
								JSONBaseField: jsonBase("float"),
								States:        states("HIGH"),
								Default:       new(payload.Float(math.Inf(1))),
							}},
							{Variant: icd.IntegerJSONField{
								JSONBaseField: jsonBase("integer"),
								States:        states("MIN"),
								Default:       new(payload.Integer(math.MinInt64)),
							}},
							{Variant: icd.UnsignedJSONField{
								JSONBaseField: jsonBase("unsigned"),
								States:        states("MAX"),
								Default:       new(payload.Unsigned(math.MaxUint64)),
							}},
							{Variant: icd.StringJSONField{
								JSONBaseField: jsonBase("string"),
								EnumValues: []payload.StringEntry{
									{Label: "on", Value: "ON"},
								},
								Default: new("OFF"),
							}},
							{Variant: icd.BooleanJSONField{
								JSONBaseField: jsonBase("boolean"),
								States:        states("yes"),
								Default:       new(false),
							}},
							{Variant: icd.TimestampJSONField{
								JSONBaseField: jsonBase("timestamp"),
								TimeFormat:    payload.TimeFormatUnixMs,
								Default: &icd.TimestampDefault{
									Variant: icd.ConstantTimestampDefault{
										Value: telem.TimeStamp(1700000000000000000),
									},
								},
							}},
							{Variant: icd.JSONJSONField{
								JSONBaseField: jsonBase("json"),
								Default:       new(`{"id":9007199254740993}`),
							}},
							{Variant: icd.UUIDJSONField{
								JSONBaseField: jsonBase("uuid"),
								Default: &icd.UUIDDefault{
									Variant: icd.RandomUUIDDefault{},
								},
							}},
							{Variant: icd.BytesJSONField{
								JSONBaseField: jsonBase("bytes"),
								Default:       new("AQI="),
							}},
						},
					}},
				},
			},
		}
		translated := MustSucceed(pb.ICDToPB(ic))
		Expect(pb.ICDFromPB(translated)).To(Equal(ic))
	})

	DescribeTable(
		"Should round trip the framing of an ICD",
		func(f icd.FramingVariant) {
			ic := icd.ICD{
				Key:      uuid.New(),
				Name:     "Rig",
				Messages: []icd.Message{},
				Framing:  &icd.Framing{Variant: f},
			}
			translated := MustSucceed(pb.ICDToPB(ic))
			Expect(pb.ICDFromPB(translated)).To(Equal(ic))
		},
		Entry("with a delimiter", icd.DelimitedFraming{Delimiter: "\r\n"}),
		Entry("of a fixed length", icd.FixedFraming{Length: 12}),
		Entry("with a sync sequence and a checksum", icd.SyncFraming{
			Sync:             []byte{0xAA, 0x55},
			LengthOffset:     2,
			LengthSize:       icd.LengthSizeTwo,
			ByteOrder:        icd.ByteOrderBigEndian,
			LengthAdjustment: -1,
			Checksum: &icd.Checksum{
				Algorithm: icd.ChecksumAlgorithmCrc16Modbus,
				ByteOrder: icd.ByteOrderBigEndian,
			},
			MaxLength: 256,
		}),
		Entry("with a sync sequence and no checksum", icd.SyncFraming{
			Sync:       []byte{0x7E},
			LengthSize: icd.LengthSizeFour,
			ByteOrder:  icd.ByteOrderLittleEndian,
			MaxLength:  65536,
		}),
		Entry("with COBS", icd.CobsFraming{}),
		Entry("with SLIP", icd.SlipFraming{}),
	)

	DescribeTable("Should round trip a JSON match", func(match icd.JSONMatchVariant) {
		ic := jsonMessage(match)
		translated := MustSucceed(pb.ICDToPB(ic))
		Expect(pb.ICDFromPB(translated)).To(Equal(ic))
	},
		Entry("of a float", icd.FloatJSONMatch{Value: payload.Float(2.5)}),
		Entry("of an integer", icd.IntegerJSONMatch{Value: -1}),
		Entry("of an unsigned integer", icd.UnsignedJSONMatch{Value: 1}),
		Entry("of a boolean", icd.BooleanJSONMatch{Value: true}),
	)

	It("Should round trip a field identifier", func() {
		id := icd.Identifier{Variant: icd.FieldIdentifier{
			Field: uuid.New(),
			Value: icd.RawValue{Variant: icd.IntegerRawValue{Value: -2}},
		}}
		translated := MustSucceed(pb.IdentifierToPB(id))
		Expect(pb.IdentifierFromPB(translated)).To(Equal(id))
	})

	DescribeTable(
		"Should round trip a filter",
		func(w icd.Where) {
			translated := MustSucceed(pb.WhereToPB(w))
			Expect(pb.WhereFromPB(translated)).To(Equal(w))
		},
		Entry("with no clauses", icd.Where{}),
		Entry("of one key", icd.Where{Key: &filter.Set[icd.Key]{Eq: new(uuid.New())}}),
		Entry("of several keys", icd.Where{
			Key: &filter.Set[icd.Key]{In: []icd.Key{uuid.New(), uuid.New()}},
		}),
		Entry("of no keys", icd.Where{Key: &filter.Set[icd.Key]{In: []icd.Key{}}}),
		Entry("of nested clauses", icd.Where{
			And: []icd.Where{
				{Key: &filter.Set[icd.Key]{Eq: new(uuid.New())}},
				{Not: &icd.Where{Key: &filter.Set[icd.Key]{In: []icd.Key{uuid.New()}}}},
			},
			Or: []icd.Where{{Key: &filter.Set[icd.Key]{Eq: new(uuid.New())}}},
		}),
		Entry(
			"of empty clause lists",
			icd.Where{And: []icd.Where{}, Or: []icd.Where{}},
		),
	)

	It("Should keep an absent key set apart from an empty one", func() {
		absent := MustSucceed(pb.UuidSetToPB(filter.Set[icd.Key]{}))
		Expect(absent.In).To(BeNil())
		Expect(MustSucceed(pb.UuidSetFromPB(absent)).In).To(BeNil())
		empty := MustSucceed(pb.UuidSetToPB(filter.Set[icd.Key]{In: []icd.Key{}}))
		Expect(empty.In).ToNot(BeNil())
		Expect(MustSucceed(pb.UuidSetFromPB(empty)).In).To(BeEmpty())
		Expect(MustSucceed(pb.UuidSetFromPB(empty)).In).ToNot(BeNil())
	})

	DescribeTable(
		"Should reject a key that is not a UUID",
		func(check func()) { check() },
		Entry("in a key set", func() {
			Expect(pb.UuidSetFromPB(&pb.UuidSet{
				In: &pb.UuidList{Values: []string{"rig"}},
			})).Error().To(MatchError("invalid uuid"))
		}),
		Entry("in a filter", func() {
			Expect(pb.WhereFromPB(&pb.Where{Key: &pb.UuidSet{Eq: new("rig")}})).
				Error().To(MatchError("invalid uuid"))
		}),
	)

	It("Should reject a message key that is not a UUID", func() {
		Expect(pb.MessageFromPB(&pb.Message{Key: "engine"})).Error().
			To(MatchError("invalid uuid"))
	})
})
