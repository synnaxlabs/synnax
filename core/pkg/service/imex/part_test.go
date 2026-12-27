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
	)
	part := imex.Part{
		Field: "calculation", Type: "calculation", Shared: []string{"data_type"},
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
	})

	It("Should split a file into the two files that Join took", func() {
		Expect(part.Split(both)).To(Equal([]string{channel, calculation}))
	})

	DescribeTable("Should return one file for a record with no part",
		func(text string) {
			Expect(part.Split(text)).To(Equal([]string{channel}))
		},
		Entry("when no entry of its list has one", channel),
		Entry("when another entry of its list has one",
			`{"version":3,"type":"channel","calculation_version":0,`+
				`"name":"pressure_avg","data_type":"float64","virtual":true}`),
	)

	DescribeTable("Should refuse a part",
		func(header, value, message string) {
			Expect(part.Split(
				`{"version":3,"type":"channel",` + header +
					`"name":"pressure_avg","calculation":` + value + `}`,
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("with no version", ``, `{"expression":"return pt_01"}`,
			"calculation_version: "),
		Entry("that is no object", `"calculation_version":0,`, `"return pt_01"`,
			"calculation: must be an object"),
		Entry("with its own version", `"calculation_version":0,`, `{"version":0}`,
			"calculation.version: the version stands outside the calculation"),
		Entry("with a field of the record", `"calculation_version":0,`,
			`{"data_type":"float32"}`,
			"calculation.data_type: the data_type stands outside the calculation"),
	)
})
