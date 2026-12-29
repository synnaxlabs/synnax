// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write_test

import (
	"context"
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func jsonField(name string, v icd.JSONFieldVariant) icd.JSONField {
	f := icd.JSONField{Variant: v}
	f.SetBase(
		icd.JSONBaseField{Key: uuid.New(), Name: name, Scale: 1, Pointer: "/" + name},
	)
	return f
}

func withScale(f icd.JSONField, scale, offset float64) icd.JSONField {
	b := f.Base()
	b.Scale, b.Offset = scale, offset
	f.SetBase(b)
	return f
}

// withMax returns f with limit as its max.
func withMax(f icd.JSONField, limit float64) icd.JSONField {
	b := f.Base()
	b.Max = &limit
	f.SetBase(b)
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
	temp     = jsonField("temp", icd.FloatJSONField{})
	limit    = jsonField("limit", icd.FloatJSONField{Default: new(payload.Float(1))})
	mode     = jsonField("mode", icd.StringJSONField{Default: new("auto")})
	id       = jsonField("id", icd.UUIDJSONField{})
	setpoint = jsonMessage("Setpoint", temp, mode, limit)
	tagged   = jsonMessage("Tagged", id)
	empty    = jsonMessage("Empty")
	binary   = icd.Message{
		Key:     uuid.New(),
		Name:    "Frame",
		Payload: icd.Payload{Variant: icd.BinaryPayload{}},
	}
	// ping holds only its identifier field.
	ping = icd.Message{
		Key:  uuid.New(),
		Name: "Ping",
		Payload: icd.Payload{Variant: icd.BinaryPayload{
			Fields: []icd.BinaryField{kind},
			Identifier: &icd.Identifier{Variant: icd.FieldIdentifier{
				Field: kind.Base().Key,
				Value: icd.RawValue{Variant: icd.UnsignedRawValue{Value: 1}},
			}},
		}},
	}
	plant = icd.ICD{
		Name:     "Plant",
		Messages: []icd.Message{setpoint, tagged, empty, binary, ping},
	}
)

const valueKey channel.Key = 2

func channelOf(key icd.FieldKey, ch channel.Key, dt *telem.DataType) icd.WriteBinding {
	return icd.WriteBinding{Variant: icd.ChannelWriteBinding{
		WriteBaseBinding: icd.WriteBaseBinding{Field: key},
		Channel:          ch,
		DataType:         dt,
	}}
}

func valueOf(key icd.FieldKey, v icd.WriteValueVariant) icd.WriteBinding {
	return icd.WriteBinding{Variant: icd.ValueWriteBinding{
		WriteBaseBinding: icd.WriteBaseBinding{Field: key},
		Value:            icd.WriteValue{Variant: v},
	}}
}

func bind(f icd.JSONField) icd.WriteBinding {
	return channelOf(f.Base().Key, valueKey, nil)
}

func fixed(f icd.JSONField, v icd.WriteValueVariant) icd.WriteBinding {
	return valueOf(f.Base().Key, v)
}

func writeOf(m icd.Message, bindings ...icd.WriteBinding) icd.WriteMessage {
	return icd.WriteMessage{Message: m.Key, Bindings: bindings}
}

// createValve creates an enumeration with the entries closed, of value 0, and open, of
// value 1.
func createValve(ctx context.Context) enumeration.Enumeration {
	GinkgoHelper()
	created := []enumeration.Enumeration{{
		Name: "Vent",
		Entries: []enumeration.Entry{
			{Key: "closed", Value: 0, Name: "Closed"},
			{Key: "open", Value: 1, Name: "Open"},
		},
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return enums.NewWriter(tx).CreateMany(ctx, created)
	})).To(Succeed())
	return created[0]
}

// worded returns an integer field named pos with the words SHUT and OPEN for the closed
// and open entries of the enumeration with key.
func worded(key enumeration.Key) icd.JSONField {
	return jsonField("pos", icd.IntegerJSONField{States: &icd.States{
		Enumeration: key,
		Words: []icd.Word{
			{Text: "SHUT", Entry: "closed"},
			{Text: "OPEN", Entry: "open"},
		},
	}})
}

// payloadsOf returns the Payloads of wm, a message of ic, that a Checker of icds builds
// through snap. held holds the command channels, and name names the sender.
func payloadsOf(
	ctx context.Context,
	icds *icd.Service,
	snap gorp.Snapshot,
	wm icd.WriteMessage,
	ic icd.ICD,
	held map[channel.Key]icdv0.Channel,
	name string,
) (*write.Payloads, error) {
	c, err := write.NewResolver(icds, func(
		context.Context,
		gorp.Snapshot,
		[]channel.Key,
	) (map[channel.Key]icdv0.Channel, error) {
		return held, nil
	}).NewChecker(
		ctx,
		snap,
		[]write.Write{{ICD: ic.Key, Message: wm}},
		nil,
		map[icd.Key]icd.ICD{ic.Key: ic},
		nil,
	)
	if err != nil {
		return nil, err
	}
	return c.Payloads(wm, ic.Key, name)
}

var _ = Describe("Checker.Payloads", func() {
	held := map[channel.Key]icdv0.Channel{valueKey: {DataType: telem.Float64T}}
	payloads := func(wm icd.WriteMessage, ic icd.ICD) (*write.Payloads, error) {
		return payloadsOf(GinkgoT().Context(), icdSvc, db, wm, ic, held, "target")
	}
	// send returns the one payload that the Payloads of wm in ic builds from command, a
	// frame of the channel with valueKey.
	send := func(wm icd.WriteMessage, ic icd.ICD, command telem.Series) string {
		GinkgoHelper()
		d := MustSucceed(payloads(wm, ic))
		skips := driver.NewSkips("command", driver.SkipHold)
		var payloads []string
		for _, payload := range d.From(frame.NewUnary(valueKey, command), skips) {
			payloads = append(payloads, string(payload))
		}
		Expect(payloads).To(HaveLen(1))
		return payloads[0]
	}

	It("Should send the default of each field with no binding", func() {
		Expect(send(writeOf(setpoint, bind(temp)), plant, telem.NewSeriesV(20.0))).
			To(MatchJSON(`{"temp":20,"mode":"auto","limit":1}`))
	})

	DescribeTable("Should send the fixed value of a binding",
		func(f icd.JSONField, v icd.WriteValueVariant, expected string) {
			m := jsonMessage("Fixed", temp, f)
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{m}}
			wm := writeOf(m, bind(temp), fixed(f, v))
			Expect(send(wm, ic, telem.NewSeriesV(20.0))).
				To(MatchJSON(`{"temp":20,"v":` + expected + `}`))
		},
		Entry("a float",
			jsonField("v", icd.FloatJSONField{}),
			icd.FloatWriteValue{Value: 2.5},
			`2.5`,
		),
		Entry("an integer",
			jsonField("v", icd.IntegerJSONField{}),
			icd.IntegerWriteValue{Value: -3},
			`-3`,
		),
		Entry("an unsigned integer",
			jsonField("v", icd.UnsignedJSONField{}),
			icd.UnsignedWriteValue{Value: 7},
			`7`,
		),
		Entry("a string in place of the field's default",
			jsonField("v", icd.StringJSONField{Default: new("auto")}),
			icd.StringWriteValue{Value: "manual"},
			`"manual"`,
		),
		Entry("a boolean",
			jsonField("v", icd.BooleanJSONField{}),
			icd.BooleanWriteValue{Value: true},
			`true`,
		),
		Entry(
			"a timestamp",
			jsonField(
				"v",
				icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixMs},
			),
			icd.TimestampWriteValue{Value: telem.TimeStamp(5 * telem.Millisecond)},
			`5`,
		),
		Entry("a JSON value",
			jsonField("v", icd.JSONJSONField{}),
			icd.JSONWriteValue{Value: `{"max":10}`},
			`{"max":10}`,
		),
		Entry("a UUID",
			jsonField("v", icd.UUIDJSONField{}),
			icd.UUIDWriteValue{Value: uuid.MustParse(
				"6f1c3a52-9a4e-4c1b-8d2e-0b7a1f3c5d90",
			)},
			`"6f1c3a52-9a4e-4c1b-8d2e-0b7a1f3c5d90"`,
		),
		Entry("bytes",
			jsonField("v", icd.BytesJSONField{}),
			icd.BytesWriteValue{Value: "AQI="},
			`"AQI="`,
		),
	)

	DescribeTable("Should send a message of each format",
		func(wm icd.WriteMessage, expected string) {
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{counts, line}}
			Expect(send(wm, ic, telem.NewSeriesV(20.5))).To(Equal(expected))
		},
		Entry("binary",
			writeOf(
				counts,
				channelOf(gain.Base().Key, valueKey, nil),
				valueOf(unit.Base().Key, icd.UnsignedWriteValue{Value: 2}),
			),
			"\x00\x00\xa4\x41\x02\x00",
		),
		Entry("text",
			writeOf(line, channelOf(volts.Base().Key, valueKey, nil)),
			"20.5,0",
		),
	)

	DescribeTable("Should refuse a fixed value that its field cannot send",
		func(v icd.JSONField, value icd.WriteValueVariant, expected string) {
			m := jsonMessage("Fixed", temp, v)
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{m}}
			wm := writeOf(m, bind(temp), fixed(v, value))
			Expect(payloads(wm, ic)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(expected)),
			))
		},
		Entry("JSON text that is not valid",
			jsonField("v", icd.JSONJSONField{}),
			icd.JSONWriteValue{Value: "{"},
			"bindings.1.value: field v: must be valid JSON",
		),
		Entry("text that is not base64",
			jsonField("v", icd.BytesJSONField{}),
			icd.BytesWriteValue{Value: "AQI"},
			"bindings.1.value: field v: must be base64",
		),
		Entry("an infinite float",
			jsonField("v", icd.FloatJSONField{}),
			icd.FloatWriteValue{Value: payload.Float(math.Inf(1))},
			"bindings.1.value: field v: cannot be infinite",
		),
		Entry("a NaN float, which JSON cannot hold",
			jsonField("v", icd.FloatJSONField{}),
			icd.FloatWriteValue{Value: payload.Float(math.NaN())},
			"bindings.1.value: field v: NaN is not a JSON number",
		),
		Entry("a float above the max",
			withMax(jsonField("v", icd.FloatJSONField{}), 100),
			icd.FloatWriteValue{Value: 120},
			"bindings.1.value: field v: 120 is above the max 100",
		),
	)

	Describe("A field with words", func() {
		var pos icd.JSONField
		BeforeEach(func(ctx SpecContext) { pos = worded(createValve(ctx).Key) })
		// fixing returns a write that binds temp and fixes f to v, and the ICD of its
		// message.
		fixing := func(f icd.JSONField, v payload.Integer) (icd.WriteMessage, icd.ICD) {
			m := jsonMessage("Valve", temp, f)
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{m}}
			return writeOf(m, bind(temp), fixed(f, icd.IntegerWriteValue{Value: v})), ic
		}

		DescribeTable("Should send the word of a fixed value",
			func(scale, offset float64) {
				wm, ic := fixing(withScale(pos, scale, offset), 1)
				Expect(send(wm, ic, telem.NewSeriesV(20.0))).
					To(MatchJSON(`{"temp":20,"pos":"OPEN"}`))
			},
			Entry("on a field with no scale", 1.0, 0.0),
			Entry("on a scaled field, as the value is an entry value", 10.0, 5.0),
		)

		It("Should refuse a fixed value that no word has", func() {
			Expect(payloads(fixing(pos, 5))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"bindings.1.value: field pos: no word has the value 5",
				)),
			))
		})
	})

	It("Should accept a fixed value for a field that has no default", func() {
		wm := writeOf(
			setpoint,
			bind(limit),
			fixed(temp, icd.FloatWriteValue{Value: 5}),
		)
		Expect(send(wm, plant, telem.NewSeriesV(20.0))).
			To(MatchJSON(`{"temp":5,"mode":"auto","limit":20}`))
	})

	It("Should take the data type of a channel that exists over its binding's",
		func() {
			wm := writeOf(
				setpoint,
				channelOf(temp.Base().Key, valueKey, new(telem.Int32T)),
			)
			Expect(send(wm, plant, telem.NewSeriesV(20.5))).
				To(MatchJSON(`{"temp":20.5,"mode":"auto","limit":1}`))
		},
	)

	DescribeTable("Should refuse a write the message cannot send",
		func(wm icd.WriteMessage, expected string) {
			Expect(payloads(wm, plant)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(expected)),
			))
		},
		Entry("a binding with no type",
			writeOf(setpoint, bind(temp), icd.WriteBinding{}),
			"bindings.1.type: required",
		),
		Entry("a value with no type",
			writeOf(setpoint, bind(temp), valueOf(limit.Base().Key, nil)),
			"bindings.1.value.type: required",
		),
		Entry("a field that is enabled and disabled",
			func() icd.WriteMessage {
				wm := writeOf(setpoint, bind(temp))
				wm.DisabledBindings = []icd.WriteBinding{bind(temp)}
				return wm
			}(),
			"disabled_bindings.0.field: field temp is enabled and disabled",
		),
		Entry("a message the ICD lacks",
			icd.WriteMessage{Message: uuid.New()},
			"the ICD Plant does not have the message",
		),
		Entry("a message with no bindings",
			writeOf(setpoint),
			`message "Setpoint" has no field on a channel`,
		),
		Entry("a message with no fields",
			writeOf(empty),
			`message "Empty" has no fields`,
		),
		Entry("a message with only its identifier field",
			writeOf(ping),
			`message "Ping" has only its identifier field`,
		),
		Entry("a message whose bindings all have values",
			writeOf(
				setpoint,
				fixed(temp, icd.FloatWriteValue{Value: 5}),
				fixed(limit, icd.FloatWriteValue{Value: 9}),
			),
			`message "Setpoint" has no field on a channel`,
		),
		Entry("a field with no binding and no default",
			writeOf(setpoint, bind(limit)),
			"field temp: needs a channel or a default",
		),
		Entry("a value of another kind than its field",
			writeOf(setpoint, bind(limit), fixed(temp, icd.StringWriteValue{})),
			"bindings.1.value: field temp of kind float needs a value of its kind",
		),
		Entry(
			"a value for a field that does not exist",
			writeOf(
				setpoint,
				bind(limit),
				valueOf(uuid.Nil(), icd.FloatWriteValue{Value: 5}),
			),
			"bindings.1.field: field 00000000-0000-0000-0000-000000000000 does not exist",
		),
		Entry("a value for a field that a channel fills",
			writeOf(
				setpoint,
				bind(temp),
				bind(limit),
				fixed(temp, icd.FloatWriteValue{Value: 5}),
			),
			"bindings.2.field: field temp has more than one binding",
		),
	)
})
