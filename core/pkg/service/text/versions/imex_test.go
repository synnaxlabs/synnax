// Copyright 2027 Synnax Labs, Inc.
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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/text/versions"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DecodeImExEnvelope", func() {
	read := func(version int, fields string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(
			nil,
			`{"version":%d,"type":"text_style","name":"Banner","key":%q%s}`,
			version,
			"11111111-2222-3333-4444-555555555555",
			fields,
		), &env)).To(Succeed())
		return env
	}

	It("Should decode an export with no key and the name of the file", func(
		ctx SpecContext,
	) {
		got := MustSucceed(versions.DecodeImExEnvelope(
			ctx, read(0, `,"size":24,"weight":700`),
		))
		Expect(got).To(Equal(versions.Style{Name: "Banner", Size: 24, Weight: 700}))
		Expect(got.Key).To(Equal(uuid.Nil()))
	})

	DescribeTable("Should refuse a file",
		func(ctx SpecContext, version int, fields, message string) {
			Expect(versions.DecodeImExEnvelope(ctx, read(version, fields))).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
		},
		Entry("of a version that the Core does not read",
			99, `,"size":24,"weight":700`, "and the file has version 99"),
		Entry("with no size", 0, `,"weight":700`, "size"),
		Entry("with no weight", 0, `,"size":24`, "weight"),
	)
})
