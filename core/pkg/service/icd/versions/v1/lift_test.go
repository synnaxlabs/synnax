// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	enumerationv1 "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icd "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// variantOf returns the variant of f, which must be a T.
func variantOf[T icd.JSONFieldVariant](f icd.JSONField) T {
	GinkgoHelper()
	v, ok := f.Variant.(T)
	return MustBeOK(v, ok)
}

// liftedFields returns the fields of the JSON message msg.
func liftedFields(msg icd.Message) []icd.JSONField {
	GinkgoHelper()
	p, ok := msg.Payload.Variant.(icd.JSONPayload)
	return MustBeOK(p, ok).Fields
}

// valueChannel returns a channel field at /value and path targets.0.channel that sends
// channel 7 as a number.
func valueChannel() icd.InlineChannelField {
	return icd.InlineChannelField{
		Path:     "targets.0.channel",
		Pointer:  "/value",
		JSONType: payload.JSONTypeNumber,
		Channel:  7,
		Name:     "valve_cmd",
		DataType: telem.Float64T,
	}
}

// note is one change that LiftWrite reports.
type note struct{ path, change string }

var _ = Describe("LiftWrite", func() {
	var (
		found map[channel.Key]v0.Channel
		in    *enumeration.Interner
	)
	BeforeEach(func() {
		found = map[channel.Key]v0.Channel{
			7: {Name: "valve_cmd", DataType: telem.Float64T},
		}
		in = enumeration.NewPendingInterner()
	})

	// lift lifts the write of ch and fields on topic plant/valve/set, and returns the
	// fields of its message, the write, and each note.
	lift := func(
		ctx SpecContext,
		ch icd.InlineChannelField,
		fields ...icd.InlineWriteField,
	) ([]icd.JSONField, icd.WriteMessage, []note) {
		GinkgoHelper()
		var notes []note
		msg, write := MustSucceed2(icd.LiftWrite(
			ctx,
			icd.InlineWrite{
				Target:  "topic plant/valve/set",
				Channel: ch,
				Fields:  fields,
			},
			found,
			"Valves",
			in.Intern,
			func(path, change string) { notes = append(notes, note{path, change}) },
		))
		Expect(write.Message).To(Equal(msg.Key))
		Expect(msg.Name).To(BeEmpty())
		return liftedFields(msg), write, notes
	}

	It("Should bind the channel of the channel field", func(ctx SpecContext) {
		f, write, notes := lift(ctx, valueChannel())
		Expect(f).To(HaveLen(1))
		Expect(f[0].Type()).To(Equal(payload.KindFloat))
		Expect(f[0].Base().Name).To(Equal("value"))
		Expect(f[0].Base().Pointer).To(Equal("/value"))
		Expect(f[0].Base().Scale).To(Equal(1.0))
		Expect(write.Bindings).To(Equal([]icd.WriteBinding{{
			Variant: icd.ChannelWriteBinding{Field: f[0].Base().Key, Channel: 7},
		}}))
		Expect(notes).To(BeEmpty())
	})

	It("Should bind no channel and keep the stored data type when the channel is gone",
		func(ctx SpecContext) {
			ch := valueChannel()
			ch.Channel, ch.DataType = 12, telem.Int16T
			f, write, _ := lift(ctx, ch)
			Expect(f[0].Type()).To(Equal(payload.KindInteger))
			Expect(write.Bindings).To(Equal([]icd.WriteBinding{{
				Variant: icd.ChannelWriteBinding{
					Field:    f[0].Base().Key,
					DataType: new(telem.Int16T),
				},
			}}))
		},
	)

	It("Should take float64 for a channel field with no channel or data type",
		func(ctx SpecContext) {
			ch := valueChannel()
			ch.Channel, ch.DataType = 0, ""
			f, write, _ := lift(ctx, ch)
			Expect(f[0].Type()).To(Equal(payload.KindFloat))
			Expect(write.Bindings).To(Equal([]icd.WriteBinding{{
				Variant: icd.ChannelWriteBinding{
					Field:    f[0].Base().Key,
					DataType: new(telem.Float64T),
				},
			}}))
		},
	)

	It("Should note the dropped name of a channel field with no channel",
		func(ctx SpecContext) {
			ch := valueChannel()
			ch.Channel = 0
			_, _, notes := lift(ctx, ch)
			Expect(notes).To(Equal([]note{{
				path: "targets.0.channel",
				change: `channel name "valve_cmd" of field value on topic ` +
					`plant/valve/set was dropped, so a client names the new channel`,
			}}))
		},
	)

	DescribeTable(
		"Should pick the kind that writes the channel as its JSON type",
		func(
			ctx SpecContext,
			dt telem.DataType,
			t payload.JSONType,
			kind payload.Kind,
		) {
			found[7] = v0.Channel{Name: "valve_cmd", DataType: dt}
			ch := valueChannel()
			ch.JSONType = t
			f, _, _ := lift(ctx, ch)
			Expect(f[0].Type()).To(Equal(kind))
			// A deploy keeps a command channel that its field encodes.
			Expect(codec.Encodes(kind, dt, false)).To(BeTrue())
		},
		Entry(
			"a float number",
			telem.Float32T,
			payload.JSONTypeNumber,
			payload.KindFloat,
		),
		Entry(
			"an integer number",
			telem.Int64T,
			payload.JSONTypeNumber,
			payload.KindInteger,
		),
		Entry(
			"an unsigned number",
			telem.Uint8T,
			payload.JSONTypeNumber,
			payload.KindUnsigned,
		),
		Entry("a boolean", telem.Uint8T, payload.JSONTypeBoolean, payload.KindBoolean),
		Entry("a string", telem.StringT, payload.JSONTypeString, payload.KindString),
		Entry("a UUID", telem.UUIDT, payload.JSONTypeString, payload.KindUUID),
		Entry("bytes", telem.BytesT, payload.JSONTypeString, payload.KindBytes),
		Entry("JSON", telem.JSONT, payload.JSONTypeString, payload.KindJSON),
	)

	It("Should lift a timestamp channel with its time format", func(ctx SpecContext) {
		found[7] = v0.Channel{Name: "valve_cmd", DataType: telem.TimestampT}
		ch := valueChannel()
		format := payload.TimeFormatUnixMs
		ch.TimeFormat = &format
		f, _, _ := lift(ctx, ch)
		Expect(variantOf[icd.TimestampJSONField](f[0]).TimeFormat).
			To(Equal(payload.TimeFormatUnixMs))
	})

	It("Should give a timestamp channel with no time format ISO 8601",
		func(ctx SpecContext) {
			found[7] = v0.Channel{Name: "valve_cmd", DataType: telem.TimestampT}
			f, _, _ := lift(ctx, valueChannel())
			Expect(variantOf[icd.TimestampJSONField](f[0]).TimeFormat).
				To(Equal(payload.TimeFormatISO8601))
		},
	)

	It("Should give a number channel sent as a string the states of its enum values",
		func(ctx SpecContext) {
			found[7] = v0.Channel{Name: "valve_cmd", DataType: telem.Int32T}
			ch := valueChannel()
			ch.JSONType = payload.JSONTypeString
			ch.EnumValues = []payload.EnumEntry{
				{Label: "OPEN", Value: 1},
				{Label: "HALF", Value: 0.5},
				{Label: "ON", Value: 1},
			}
			f, _, notes := lift(ctx, ch)
			pending := in.Pending()
			Expect(pending).To(HaveLen(1))
			Expect(pending[0].Name).To(Equal("Valves: value"))
			Expect(pending[0].Entries).To(HaveExactElements(
				SatisfyAll(HaveField("Value", 1.0), HaveField("Name", "OPEN")),
			))
			open := pending[0].Entries[0].Key
			lifted := variantOf[icd.IntegerJSONField](f[0])
			Expect(lifted.States).To(Equal(&icd.States{
				Enumeration: pending[0].Key,
				Words: []icd.Word{
					{Text: "OPEN", Entry: open},
					{Text: "ON", Entry: open},
				},
			}))
			Expect(notes).To(ContainElement(note{
				"targets.0.channel",
				`enum label "HALF" was dropped: 0.5 is not integer`,
			}))
		},
	)

	It("Should give a boolean channel the states of its enum values",
		func(ctx SpecContext) {
			found[7] = v0.Channel{Name: "valve_cmd", DataType: telem.Uint8T}
			ch := valueChannel()
			ch.JSONType = payload.JSONTypeBoolean
			ch.EnumValues = []payload.EnumEntry{
				{Label: "OPEN", Value: 1},
				{Label: "SHUT", Value: 0},
			}
			f, _, _ := lift(ctx, ch)
			pending := in.Pending()
			Expect(pending).To(HaveLen(1))
			Expect(pending[0].Entries).To(HaveExactElements(
				SatisfyAll(HaveField("Value", 1.0), HaveField("Name", "OPEN")),
				SatisfyAll(HaveField("Value", 0.0), HaveField("Name", "SHUT")),
			))
			lifted := variantOf[icd.BooleanJSONField](f[0])
			Expect(lifted.States.Words).To(Equal([]icd.Word{
				{Text: "OPEN", Entry: pending[0].Entries[0].Key},
				{Text: "SHUT", Entry: pending[0].Entries[1].Key},
			}))
		},
	)

	It("Should fail with the path of the channel field when the intern fails",
		func(ctx SpecContext) {
			ch := valueChannel()
			ch.EnumValues = []payload.EnumEntry{{Label: "OPEN", Value: 1}}
			Expect(icd.LiftWrite(
				ctx,
				icd.InlineWrite{Channel: ch},
				found,
				"Valves",
				func(
					context.Context,
					string,
					[]enumerationv1.Entry,
				) (enumerationv1.Enumeration, error) {
					return enumerationv1.Enumeration{}, errors.New("no room")
				},
				func(string, string) {},
			)).Error().To(MatchError("targets.0.channel: no room"))
		},
	)

	DescribeTable(
		"Should note each change to what the channel field sends",
		func(
			ctx SpecContext,
			dt telem.DataType,
			t payload.JSONType,
			kind payload.Kind,
			change string,
		) {
			found[7] = v0.Channel{Name: "valve_cmd", DataType: dt}
			ch := valueChannel()
			ch.JSONType = t
			f, _, notes := lift(ctx, ch)
			Expect(f[0].Type()).To(Equal(kind))
			Expect(notes).To(Equal([]note{{path: "targets.0.channel", change: change}}))
		},
		Entry(
			"a number sent as a string",
			telem.Float64T,
			payload.JSONTypeString,
			payload.KindFloat,
			"a float64 channel sent as a JSON string now sends a JSON number",
		),
		Entry(
			"a number sent as a boolean",
			telem.Uint8T,
			payload.JSONTypeBoolean,
			payload.KindBoolean,
			"a uint8 channel sent as a JSON boolean now sends only 0 and 1",
		),
		Entry(
			"JSON sent as a string",
			telem.JSONT,
			payload.JSONTypeString,
			payload.KindJSON,
			"a json channel sent as a JSON string now sends its JSON value",
		),
	)

	It("Should give each static field a constant default", func(ctx SpecContext) {
		f, write, _ := lift(
			ctx,
			valueChannel(),
			icd.StaticInlineField{Pointer: "/mode", Value: "auto"},
			icd.StaticInlineField{Pointer: "/level", Value: 2.5},
			icd.StaticInlineField{Pointer: "/armed", Value: true},
			icd.StaticInlineField{
				Pointer: "/limits",
				Value:   map[string]any{"max": 10.0},
			},
		)
		Expect(f).To(HaveLen(5))
		Expect(*variantOf[icd.StringJSONField](f[1]).Default).To(Equal("auto"))
		Expect(
			*variantOf[icd.FloatJSONField](f[2]).Default,
		).To(Equal(payload.Float(2.5)))
		Expect(*variantOf[icd.BooleanJSONField](f[3]).Default).To(BeTrue())
		Expect(
			*variantOf[icd.JSONJSONField](f[4]).Default,
		).To(MatchJSON(`{"max":10}`))
		Expect(f[1].Base().Name).To(Equal("mode"))
		Expect(f[1].Base().Pointer).To(Equal("/mode"))
		Expect(write.Bindings).To(HaveLen(1))
	})

	It("Should bind each value field to its value and give it no default",
		func(ctx SpecContext) {
			f, write, notes := lift(
				ctx,
				valueChannel(),
				icd.ValueInlineField{Pointer: "/channel", Value: "valve_cmd"},
			)
			Expect(f).To(HaveLen(2))
			Expect(f[1].Variant).To(Equal(icd.StringJSONField{
				JSONBaseField: f[1].Base(),
			}))
			Expect(f[1].Base().Name).To(Equal("channel"))
			Expect(f[1].Base().Pointer).To(Equal("/channel"))
			Expect(write.Bindings).To(Equal([]icd.WriteBinding{
				{Variant: icd.ChannelWriteBinding{Field: f[0].Base().Key, Channel: 7}},
				{Variant: icd.ValueWriteBinding{
					Field: f[1].Base().Key,
					Value: icd.WriteValue{
						Variant: icd.StringWriteValue{Value: "valve_cmd"},
					},
				}},
			}))
			Expect(notes).To(BeEmpty())
		},
	)

	It("Should give each generated field a generator default", func(ctx SpecContext) {
		format := payload.TimeFormatUnixNs
		f, write, _ := lift(
			ctx,
			valueChannel(),
			icd.GeneratedInlineField{
				Pointer:   "/id",
				Generator: payload.GeneratorTypeUUID,
			},
			icd.GeneratedInlineField{
				Pointer:    "/time",
				Generator:  payload.GeneratorTypeTimestamp,
				TimeFormat: &format,
			},
			icd.GeneratedInlineField{
				Pointer:   "/sent",
				Generator: payload.GeneratorTypeTimestamp,
			},
		)
		Expect(f[1].Variant).To(Equal(icd.UUIDJSONField{
			JSONBaseField: f[1].Base(),
			Default:       &icd.UUIDDefault{Variant: icd.RandomUUIDDefault{}},
		}))
		now := &icd.TimestampDefault{Variant: icd.NowTimestampDefault{}}
		Expect(f[2].Variant).To(Equal(icd.TimestampJSONField{
			JSONBaseField: f[2].Base(),
			TimeFormat:    payload.TimeFormatUnixNs,
			Default:       now,
		}))
		Expect(variantOf[icd.TimestampJSONField](f[3]).TimeFormat).
			To(Equal(payload.TimeFormatISO8601))
		Expect(write.Bindings).To(HaveLen(1))
	})

	It(
		"Should give a generated timestamp with a time format that is not valid ISO 8601",
		func(ctx SpecContext) {
			format := payload.TimeFormat("weekday")
			f, _, notes := lift(ctx, valueChannel(), icd.GeneratedInlineField{
				Path:       "record.fields.2",
				Pointer:    "/sent",
				Generator:  payload.GeneratorTypeTimestamp,
				TimeFormat: &format,
			})
			Expect(variantOf[icd.TimestampJSONField](f[1]).TimeFormat).
				To(Equal(payload.TimeFormatISO8601))
			Expect(notes).To(Equal([]note{{
				path:   "record.fields.2",
				change: `time format "weekday" is not valid and became iso8601`,
			}}))
		},
	)

	It("Should name each field by its pointer as a read lift names it",
		func(ctx SpecContext) {
			ch := valueChannel()
			ch.Pointer = "/motor/speed"
			f, _, _ := lift(
				ctx,
				ch,
				icd.StaticInlineField{Pointer: "/motor_speed", Value: 1.0},
				icd.StaticInlineField{Pointer: "", Value: 2.0},
			)
			Expect(f[0].Base().Name).To(Equal("motor_speed"))
			Expect(f[1].Base().Name).To(Equal("motor_speed_2"))
			Expect(f[2].Base().Name).To(Equal("value"))
			Expect(f[2].Base().Pointer).To(Equal(""))
		},
	)

	It(
		"Should fail with the path of a static field whose value is not JSON",
		func(ctx SpecContext) {
			Expect(icd.LiftWrite(
				ctx,
				icd.InlineWrite{
					Channel: valueChannel(),
					Fields: []icd.InlineWriteField{
						icd.StaticInlineField{
							Path:    "targets.0.fields.0",
							Pointer: "/bad",
							Value:   make(chan int),
						},
					},
				},
				found,
				"Valves",
				in.Intern,
				func(string, string) {},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("targets.0.fields.0: json: unsupported type: chan int: "+
					"validation error"),
			))
		},
	)
})
