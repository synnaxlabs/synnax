// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	"encoding/json/v2"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/versions"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DecodeImExEnvelope", func() {
	const fields = `,"data_type":"float32","expression":"return pt_1","operations":[]`
	read := func(version int, fields string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(
			nil,
			`{"version":%d,"type":"calculation","name":"pt_double"%s}`,
			version,
			fields,
		), &env)).To(Succeed())
		return env
	}

	It("Should decode the expression and no key, output, or reads", func(
		ctx SpecContext,
	) {
		got := MustSucceed(versions.DecodeImExEnvelope(ctx, read(0, fields+
			`,"key":"11111111-2222-3333-4444-555555555555"`+
			`,"output":1048577,"reads":[1048578]`)))
		Expect(got).To(Equal(versions.Calculation{
			Expression: "return pt_1", Operations: []versions.Operation{},
		}))
	})

	It("Should refuse a version that the Core does not read", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(99, fields))).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("and the file has version 99")),
			))
	})

	DescribeTable("Should refuse a file with a missing field",
		func(ctx SpecContext, fields, missing string) {
			Expect(versions.DecodeImExEnvelope(ctx, read(0, fields))).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(missing)),
				))
		},
		Entry("the expression", `,"data_type":"float32"`, `no "expression" field`),
		Entry("the data type", `,"expression":"return 1"`, `no "data_type" field`),
	)
})

var _ = Describe("DecodeUnits", func() {
	read := func(units string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(
			`{"version":0,"type":"calculation","name":"pt_double"`+units+`}`,
		), &env)).To(Succeed())
		return env
	}

	It("Should return the units of the file", func() {
		Expect(versions.DecodeUnits(
			read(`,"units":[{"channel":7,"unit":"psi"},{"channel":8,"unit":""}]`),
		)).To(Equal([]channel.FileUnit{{Channel: 7, Unit: "psi"}, {Channel: 8}}))
	})

	It("Should tell an empty list from none", func() {
		Expect(versions.DecodeUnits(read(`,"units":[]`))).
			To(SatisfyAll(BeEmpty(), Not(BeNil())))
		Expect(versions.DecodeUnits(read(""))).To(BeNil())
	})

	It("Should refuse a list that it cannot read", func() {
		Expect(versions.DecodeUnits(read(`,"units":"psi"`))).Error().
			To(MatchError(ContainSubstring(`field "units" expects`)))
	})
})
