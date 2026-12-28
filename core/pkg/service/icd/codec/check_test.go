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
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// reported is one error that a check passed to its Report.
type reported struct {
	Field icd.FieldKey
	Text  string
}

// check runs a check of a message with report.
type check func(report codec.Report) error

// collect runs c with a Report that goes on past each error, and returns the errors in
// the order that c reported them.
func collect(c check) []reported {
	GinkgoHelper()
	var all []reported
	Expect(c(func(field icd.FieldKey, err error) error {
		Expect(err).To(MatchError(validate.ErrValidation))
		all = append(all, reported{Field: field, Text: err.Error()})
		return nil
	})).To(Succeed())
	return all
}

func checkBinary(m codec.BinaryMessage) check {
	return func(report codec.Report) error { return codec.CheckBinary(m, report) }
}

func checkJSON(m codec.JSONMessage) check {
	return func(report codec.Report) error { return codec.CheckJSON(m, report) }
}

func checkText(m codec.TextMessage) check {
	return func(report codec.Report) error { return codec.CheckText(m, report) }
}

var (
	binaryA, binaryB, binaryC = byteField("a", 0), byteField("b", 1), byteField("c", 2)
	jsonA                     = floatField("a", uuid.New(), 1, 0)
	jsonB                     = floatField("b", uuid.New(), 1, 0)
	jsonC                     = floatField("c", uuid.New(), 1, 0)
	textA, textB, textC       = delimited("a", 0), delimited("b", 1), delimited("c", 2)
)

// firstBound returns m with only its first binding.
func firstBound(m codec.BinaryMessage) codec.BinaryMessage {
	m.Bindings = m.Bindings[:1]
	return m
}

func firstBoundText(m codec.TextMessage) codec.TextMessage {
	m.Bindings = m.Bindings[:1]
	return m
}

var _ = Describe("Check", func() {
	DescribeTable(
		"Should report each field with no channel and no default by its key, "+
			"and go on",
		func(c check, b, cKey icd.FieldKey, name string) {
			Expect(collect(c)).To(Equal([]reported{
				{
					Field: b,
					Text: "message " + name + ": field b: needs a channel or a " +
						"default: validation error",
				},
				{
					Field: cKey,
					Text: "message " + name + ": field c: needs a channel or a " +
						"default: validation error",
				},
			}))
		},
		Entry("binary",
			checkBinary(firstBound(frame(telem.Uint8T, binaryA, binaryB, binaryC))),
			binaryB.Base().Key, binaryC.Base().Key, "frame",
		),
		Entry("JSON",
			checkJSON(message(
				[]icd.JSONField{jsonA, jsonB, jsonC},
				codec.Binding{Field: jsonA.Base().Key, DataType: telem.Float64T},
			)),
			jsonB.Base().Key, jsonC.Base().Key, "command",
		),
		Entry("text",
			checkText(firstBoundText(textMessage("cmd", "", textA, textB, textC))),
			textB.Base().Key, textC.Base().Key, "cmd",
		),
	)

	DescribeTable("Should report a field with no channel and no default as unfilled",
		func(c check) {
			Expect(c(func(_ icd.FieldKey, err error) error { return err })).
				To(MatchError(codec.ErrUnfilled))
		},
		Entry("binary",
			checkBinary(firstBound(frame(telem.Uint8T, binaryA, binaryB))),
		),
		Entry("JSON", checkJSON(message(
			[]icd.JSONField{jsonA, jsonB},
			codec.Binding{Field: jsonA.Base().Key, DataType: telem.Float64T},
		))),
		Entry("text",
			checkText(firstBoundText(textMessage("cmd", "", textA, textB))),
		),
	)

	DescribeTable("Should report an error of the ICD alone with the zero key, and go "+
		"on to the errors of the bindings", func(c check, bound icd.FieldKey) {
		all := collect(c)
		Expect(all).To(HaveLen(2))
		Expect(all[0].Field).To(BeZero())
		Expect(all[1].Field).To(Equal(bound))
	},
		Entry("binary", func() check {
			empty := icd.BinaryField{
				Variant: icd.UnsignedBinaryField{
					BinaryBaseField: bitsAt("empty", 0, 0),
				},
			}
			m := frame(telem.Uint8T, empty, binaryB)
			m.Bindings[1].DataType = telem.StringT
			return checkBinary(m)
		}(), binaryB.Base().Key),
		Entry("JSON", checkJSON(message(
			[]icd.JSONField{
				{Variant: icd.FloatJSONField{
					Key: uuid.New(), Name: "x", Scale: 1, Pointer: "/0",
				}},
				jsonB,
			},
			codec.Binding{Field: jsonB.Base().Key, DataType: telem.StringT},
		)), jsonB.Base().Key),
		Entry("text", func() check {
			m := textMessage("cmd", "", textA, textB)
			m.Payload.Delimiter = ""
			m.Bindings[1].DataType = telem.StringT
			return checkText(m)
		}(), textB.Base().Key),
	)

	DescribeTable("Should report a binding that names no field by the key it names",
		func(c check, missing icd.FieldKey) {
			Expect(collect(c)).To(HaveExactElements(
				HaveField("Field", missing),
			))
		},
		Entry("binary", func() check {
			m := frame(telem.Uint8T, binaryA)
			m.Bindings = append(m.Bindings, codec.Binding{
				Field: binaryLost, DataType: telem.Uint8T,
			})
			return checkBinary(m)
		}(), binaryLost),
		Entry("JSON", checkJSON(message(
			[]icd.JSONField{jsonA},
			codec.Binding{Field: jsonA.Base().Key, DataType: telem.Float64T},
			codec.Binding{Field: binaryLost, DataType: telem.Float64T},
		)), binaryLost),
		Entry("text", func() check {
			m := textMessage("cmd", "", textA)
			m.Bindings = append(m.Bindings, codec.Binding{
				Field: binaryLost, DataType: telem.Float64T,
			})
			return checkText(m)
		}(), binaryLost),
	)

	DescribeTable(
		"Should return the first error that report returns, and report no "+
			"more",
		func(c check) {
			calls := 0
			stopped := errors.New("stopped")
			Expect(c(func(icd.FieldKey, error) error {
				calls++
				return stopped
			})).To(MatchError(stopped))
			Expect(calls).To(Equal(1))
		},
		Entry("binary",
			checkBinary(firstBound(frame(telem.Uint8T, binaryA, binaryB, binaryC))),
		),
		Entry("JSON", checkJSON(message([]icd.JSONField{jsonA, jsonB}))),
		Entry(
			"text",
			checkText(firstBoundText(textMessage("cmd", "", textA, textB, textC))),
		),
	)

	DescribeTable("Should report nothing for a message that builds", func(c check) {
		Expect(collect(c)).To(BeEmpty())
	},
		Entry("binary", checkBinary(frame(telem.Uint8T, binaryA, binaryB))),
		Entry("JSON", checkJSON(message(
			[]icd.JSONField{jsonA},
			codec.Binding{Field: jsonA.Base().Key, DataType: telem.Float64T},
		))),
		Entry("text", checkText(textMessage("cmd", "", textA, textB))),
	)
})

// binaryLost is the key of a field that no message holds.
var binaryLost = uuid.New()
