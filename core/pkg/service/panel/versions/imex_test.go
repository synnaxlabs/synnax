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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/panel/versions"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DecodeImExEnvelope", func() {
	const root = `,"root":{"variant":"leaf","tabs":[]}`
	read := func(version imex.Version, fields string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(
			nil,
			`{"version":%d,"type":"panel","name":"Operations","key":%q%s}`,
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
			ctx, read(versions.Latest, root+`,"icon":"valve"`),
		))
		Expect(got.Key).To(Equal(uuid.Nil()))
		Expect(got.Name).To(Equal("Operations"))
		Expect(got.Icon).To(HaveValue(Equal("valve")))
	})

	DescribeTable("Should refuse",
		func(ctx SpecContext, version int, fields, message string) {
			Expect(versions.DecodeImExEnvelope(
				ctx, read(imex.Version(version), fields),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("a newer version", 99, root, "and the file has version 99"),
		Entry("a version before the first file of a panel alone", 5, root,
			`no export wrote "panel" at version 5`),
		Entry("a file with no root", int(versions.Latest), "",
			`root: file is not a panel: no "root" field`),
	)
})
