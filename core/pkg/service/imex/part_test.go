// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Part", func() {
	const (
		channel = `{"version":3,"type":"channel","name":"pressure_avg",` +
			`"data_type":"float64","virtual":true}`
		calculation = `{"version":0,"type":"calculation","name":"pressure_avg",` +
			`"data_type":"float64","expression":"return pt_01","operations":[]}`
		both = `{"version":3,"type":"channel","calculation_version":0,` +
			`"name":"pressure_avg","data_type":"float64","virtual":true,` +
			`"calculation":{"expression":"return pt_01","operations":[]}}`
		source = `{"version":3,"type":"channel","name":"pt_01",` +
			`"data_type":"float32","virtual":true}`
		list = `{"version":3,"type":"channel","calculation_version":0,"channels":[` +
			`{"name":"pt_01","data_type":"float32","virtual":true},` +
			`{"name":"pressure_avg","data_type":"float64","virtual":true,` +
			`"calculation":{"expression":"return pt_01","operations":[]}}]}`
	)
	part := imex.Part{
		Field:  "calculation",
		Type:   "calculation",
		Shared: []string{"name", "data_type"},
	}

	It("Should join two files into one that holds each fact once", func() {
		record := imex.Envelope{Version: 3, Type: "channel", Name: "pressure_avg"}
		Expect(record.Encode(struct {
			DataType string `json:"data_type"`
			Virtual  bool   `json:"virtual"`
		}{DataType: "float64", Virtual: true})).To(Succeed())
		calc := imex.Envelope{Type: "calculation", Name: "pressure_avg"}
		Expect(calc.Encode(struct {
			DataType   string   `json:"data_type"`
			Expression string   `json:"expression"`
			Operations []string `json:"operations"`
		}{
			DataType: "float64", Expression: "return pt_01", Operations: []string{},
		})).To(Succeed())
		env := MustSucceed(part.Join(
			MustSucceed(record.Freeze()), MustSucceed(calc.Freeze()),
		))
		Expect(env.Name).To(Equal("pressure_avg"))
		Expect(string(MustSucceed(json.Marshal(env)))).To(Equal(both))

		By("Writing the version of the part once in a list")
		pt := imex.Envelope{Version: 3, Type: "channel", Name: "pt_01"}
		Expect(pt.Encode(struct {
			DataType string `json:"data_type"`
			Virtual  bool   `json:"virtual"`
		}{DataType: "float32", Virtual: true})).To(Succeed())
		packed := MustSucceed(imex.Pack(
			"channels", []imex.Envelope{MustSucceed(pt.Freeze()), env},
		))
		Expect(string(MustSucceed(json.Marshal(packed)))).To(Equal(list))
	})

	It("Should name the field that holds the version of a part", func() {
		Expect(part.VersionField()).To(Equal("calculation_version"))
	})

	It("Should join the texts that a list file gave for one entry", func() {
		Expect(part.JoinText(channel, calculation)).To(Equal(both))
	})

	DescribeTable("Should refuse to join a text that is no file",
		func(record, held string) {
			Expect(part.JoinText(record, held)).Error().
				To(MatchError(ContainSubstring("unexpected EOF")))
		},
		Entry("of the record", `{"name":`, calculation),
		Entry("of the part", channel, `{"name":`),
	)

	DescribeTable("Should split a text into those of its two files",
		func(text, record, held string) {
			gotRecord, gotHeld := MustSucceed2(part.Split(text))
			Expect(gotRecord).To(Equal(record))
			Expect(gotHeld).To(Equal(held))
		},
		Entry("with a part", both, channel, calculation),
		Entry("with no part", source, source, ""),
		Entry("with the version of a part and no part",
			`{"calculation_version":0,"name":"pt_01"}`, `{"name":"pt_01"}`, ""),
	)

	DescribeTable("Should refuse to split a text",
		func(text, message string) {
			Expect(part.Split(text)).Error().To(MatchError(ContainSubstring(message)))
		},
		Entry("that is no JSON", `{"name":`, "unexpected EOF"),
		Entry("with a part and no version", `{"name":"pt_01","calculation":{}}`,
			"calculation_version: a file with a calculation holds it at the top"),
		Entry("with a part that is no object",
			`{"calculation_version":0,"calculation":[]}`,
			"calculation: must be an object"),
	)

	It("Should leave the fields that are not shared out of the text of a part", func() {
		rule := imex.Part{Field: "retention", Type: "retention_rule"}
		const (
			folder = `{"name":"power"}`
			held   = `{"version":0,"type":"retention_rule","keep":"30d"}`
			text   = `{"retention_version":0,"name":"power","retention":{"keep":"30d"}}`
		)
		Expect(rule.JoinText(folder, held)).To(Equal(text))
		gotFolder, gotHeld := MustSucceed2(rule.Split(text))
		Expect(gotFolder).To(Equal(folder))
		Expect(gotHeld).To(Equal(held))
	})

	DescribeTable("Outside", func(field string, outside bool) {
		Expect(part.Outside(field)).To(Equal(outside))
	},
		Entry("the version", "version", true),
		Entry("the type", "type", true),
		Entry("the name", "name", true),
		Entry("a shared field", "data_type", true),
		Entry("a field of the part", "expression", false),
	)

	Describe("In a list file", func() {
		format := imex.Format{List: "channels", Part: &part}
		read := func(text string) imex.Envelope {
			GinkgoHelper()
			var env imex.Envelope
			Expect(json.Unmarshal([]byte(text), &env)).To(Succeed())
			return env
		}

		It("Should return the file of a part after the file of its record", func() {
			env := read(list)
			Expect(env.Unpack(format)).
				To(Equal([]string{source, channel, calculation}))
		})

		It("Should return the file of each part of an entry with two", func() {
			env := read(`{"version":3,"type":"channel","calculation_version":0,` +
				`"retention_version":1,"channels":[{"name":"pt_01",` +
				`"data_type":"float32","virtual":true},{"name":"pressure_avg",` +
				`"data_type":"float64","virtual":true,"calculation":{` +
				`"expression":"return pt_01","operations":[]},` +
				`"retention":{"keep":"30d"}}]}`)
			Expect(env.Unpack(
				format, imex.Part{Field: "retention", Type: "retention_rule"},
			)).To(Equal([]string{
				source,
				channel,
				calculation,
				`{"version":1,"type":"retention_rule","keep":"30d"}`,
			}))
		})

		It("Should give a list with no part no version for one", func() {
			env := read(`{"version":3,"type":"channel","channels":[` +
				`{"name":"pt_01","data_type":"float32","virtual":true}]}`)
			Expect(env.Unpack(format)).To(Equal([]string{source}))
		})

		DescribeTable("Should refuse a part",
			func(header, fields, message string) {
				env := read(`{"version":3,"type":"channel",` + header +
					`"channels":[{"name":"pressure_avg",` + fields + `}]}`)
				Expect(env.Unpack(format)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("with no version", ``,
				`"calculation":{"expression":"return pt_01"}`,
				"channels.0.calculation_version: a file with a calculation holds it"),
			Entry("with its version in the entry", `"calculation_version":0,`,
				`"calculation_version":0,"calculation":{"expression":"return pt_01"}`,
				"channels.0.calculation_version: the calculation_version stands once"),
			Entry("that is no object", `"calculation_version":0,`,
				`"calculation":"return pt_01"`,
				"channels.0.calculation: must be an object"),
			Entry("with a version", `"calculation_version":0,`,
				`"calculation":{"version":0}`,
				"channels.0.calculation.version: the version stands outside"),
			Entry("with a field of the record", `"calculation_version":0,`,
				`"calculation":{"data_type":"float32"}`,
				"channels.0.calculation.data_type: the data_type stands outside"),
		)
	})
})
