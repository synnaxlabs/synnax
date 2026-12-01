// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("States", func() {
	valve := enumeration.Enumeration{
		Key:  uuid.New(),
		Name: "Valve",
		Entries: []enumeration.Entry{
			{Key: "closed", Value: 0, Name: "Closed"},
			{Key: "open", Value: 1, Name: "Open"},
			{Key: "half", Value: 0.5, Name: "Half"},
		},
	}
	held := map[enumeration.Key]enumeration.Enumeration{valve.Key: valve}
	// valveWords are the words of a field that links valve. Two words name one entry.
	valveWords := &icd.States{Enumeration: valve.Key, Words: []icd.Word{
		{Text: "SHUT", Entry: "closed"},
		{Text: "OPEN", Entry: "open"},
		{Text: "OPENED", Entry: "open"},
	}}
	// field returns a field named v at /v with variant v.
	field := func(v icd.JSONFieldVariant) icd.JSONField {
		f := icd.JSONField{Variant: v}
		b := f.Base()
		b.Key, b.Name, b.Pointer = uuid.New(), "v", "/v"
		if b.Scale == 0 {
			b.Scale = 1
		}
		f.SetBase(b)
		return f
	}
	// message returns the message of f bound to a channel of dt, against enumerations.
	message := func(
		f icd.JSONField,
		dt telem.DataType,
		enumerations map[enumeration.Key]enumeration.Enumeration,
	) codec.JSONMessage {
		return codec.JSONMessage{
			Name:         "reading",
			Payload:      icd.JSONPayload{Fields: []icd.JSONField{f}},
			Bindings:     []codec.Binding{{Field: f.Base().Key, DataType: dt}},
			Enumerations: enumerations,
		}
	}
	integer := field(icd.IntegerJSONField{States: valveWords})

	Describe("Decode", func() {
		// decoded returns the sample that doc gives f on a channel of dt.
		decoded := func(f icd.JSONField, dt telem.DataType, doc string) any {
			GinkgoHelper()
			dec := MustSucceed(codec.NewJSON(
				[]codec.JSONMessage{message(f, dt, held)},
			))
			samples := [][][]byte{make([][]byte, 1)}
			_, ok := decode(dec, []byte(doc), samples)
			Expect(ok).To(BeTrue())
			return sampleJSON(dt, samples[0][0])
		}

		It("Should decode each word as the value of its entry", func() {
			Expect(decoded(integer, telem.Int64T, `{"v": "SHUT"}`)).To(Equal(int64(0)))
			Expect(decoded(integer, telem.Int64T, `{"v": "OPENED"}`)).
				To(Equal(int64(1)))
		})

		It("Should decode a number as itself", func() {
			Expect(decoded(integer, telem.Int64T, `{"v": 7}`)).To(Equal(int64(7)))
		})

		It("Should decode a word as the value of its entry, with no scale", func() {
			scaled := field(icd.FloatJSONField{Scale: 10, States: valveWords})
			Expect(decoded(scaled, telem.Float64T, `{"v": "OPEN"}`)).
				To(Equal(decoded(scaled, telem.Float64T, `{"v": 0.1}`)))
		})

		DescribeTable("Should decode no value as the default, an entry value with no "+
			"scale",
			func(v icd.JSONFieldVariant) {
				Expect(decoded(field(v), telem.Float64T, `{}`)).To(Equal(1.0))
			},
			Entry("a float", icd.FloatJSONField{
				Scale:   10,
				Offset:  5,
				States:  valveWords,
				Default: new(payload.Float(1)),
			}),
			Entry("an integer", icd.IntegerJSONField{
				Scale:   10,
				Offset:  5,
				States:  valveWords,
				Default: new(payload.Integer(1)),
			}),
		)

		It("Should decode a word of a boolean field", func() {
			boolean := field(icd.BooleanJSONField{States: valveWords})
			Expect(decoded(boolean, telem.Uint8T, `{"v": "OPEN"}`)).To(Equal(uint8(1)))
		})

		It("Should fail a word that names no entry", func() {
			dec := MustSucceed(codec.NewJSON(
				[]codec.JSONMessage{message(integer, telem.Int64T, held)},
			))
			samples := [][][]byte{make([][]byte, 1)}
			Expect(decodeError(dec, []byte(`{"v": "STUCK"}`), samples)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`unknown enum label "STUCK"`)),
			))
		})

		It("Should refuse a field whose enumeration it does not hold", func() {
			Expect(codec.NewJSON(
				[]codec.JSONMessage{message(integer, telem.Int64T, nil)},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"field v: states: enumeration %s does not exist", valve.Key,
				)),
			))
		})

		It("Should refuse an entry value that the channel cannot hold", func() {
			halved := field(icd.IntegerJSONField{States: &icd.States{
				Enumeration: valve.Key,
				Words:       []icd.Word{{Text: "MID", Entry: "half"}},
			}})
			Expect(codec.NewJSON(
				[]codec.JSONMessage{message(halved, telem.Int64T, held)},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`enum label "MID"`)),
			))
		})
	})

	Describe("Encode", func() {
		// encoded returns the document that f writes for the int64 sample v.
		encoded := func(f icd.JSONField, v int64) (string, error) {
			GinkgoHelper()
			enc := MustSucceed(codec.NewJSONEncoder(message(f, telem.Int64T, held)))
			doc, err := enc.Encode(
				nil,
				[][]byte{telem.ByteOrder.AppendUint64(nil, uint64(v))},
			)
			return string(doc), err
		}

		It("Should write the first word of the entry that has the value", func() {
			Expect(encoded(integer, 1)).To(MatchJSON(`{"v": "OPEN"}`))
			Expect(encoded(integer, 0)).To(MatchJSON(`{"v": "SHUT"}`))
		})

		It("Should refuse a value that no word has", func() {
			Expect(encoded(integer, 5)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("field v: no word has the value 5")),
			))
		})

		It("Should write a number when the states have no words", func() {
			bare := field(icd.IntegerJSONField{
				States: &icd.States{Enumeration: valve.Key},
			})
			Expect(encoded(bare, 5)).To(MatchJSON(`{"v": 5}`))
		})

		Describe("Default", func() {
			// mode returns a field named mode at /mode with valveWords and the default
			// v.
			mode := func(v int64) icd.JSONField {
				f := field(icd.IntegerJSONField{
					States:  valveWords,
					Default: new(payload.Integer(v)),
				})
				b := f.Base()
				b.Name, b.Pointer = "mode", "/mode"
				f.SetBase(b)
				return f
			}
			// unbound returns a message of integer, bound to an int64 channel, and f.
			unbound := func(f icd.JSONField) codec.JSONMessage {
				m := message(integer, telem.Int64T, held)
				m.Payload.Fields = append(m.Payload.Fields, f)
				return m
			}

			It(
				"Should write the word of the default of a field with no channel",
				func() {
					enc := MustSucceed(codec.NewJSONEncoder(unbound(mode(1))))
					Expect(
						enc.Encode(nil, [][]byte{telem.ByteOrder.AppendUint64(nil, 0)}),
					).
						To(MatchJSON(`{"v": "SHUT", "mode": "OPEN"}`))
				},
			)

			It(
				"Should write the word of the default of a scaled field, as the default "+
					"is an entry value",
				func() {
					f := mode(1)
					b := f.Base()
					b.Scale, b.Offset = 10, 5
					f.SetBase(b)
					enc := MustSucceed(codec.NewJSONEncoder(unbound(f)))
					Expect(
						enc.Encode(nil, [][]byte{telem.ByteOrder.AppendUint64(nil, 0)}),
					).To(MatchJSON(`{"v": "SHUT", "mode": "OPEN"}`))
				},
			)

			It("Should write the word of the default before the first command", func() {
				enc := MustSucceed(
					codec.NewJSONEncoder(message(mode(0), telem.Int64T, held)),
				)
				Expect(enc.Encode(nil, [][]byte{nil})).To(MatchJSON(`{"mode": "SHUT"}`))
			})

			It("Should refuse a default that no word has", func() {
				Expect(codec.NewJSONEncoder(unbound(mode(5)))).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("default: no word has the value 5")),
				))
			})

			It("Should check that a word has the default", func() {
				Expect(codec.CheckDefault(mode(1), held)).To(Succeed())
				Expect(codec.CheckDefault(mode(5), held)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("no word has the value 5")),
				))
			})
		})

		It("Should refuse a field whose enumeration it does not hold", func() {
			Expect(codec.NewJSONEncoder(
				message(integer, telem.Int64T, nil),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"field v: states: enumeration %s does not exist", valve.Key,
				)),
			))
		})
	})
})
