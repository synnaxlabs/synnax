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
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DecodeImExEnvelope", func() {
	const fields = `,"role":"11111111-2222-3333-4444-555555555555"` +
		`,"objects":[{"type":"log","key":"k1"}]` +
		`,"actions":["retrieve"]`
	read := func(version int, fields string) imex.Envelope {
		GinkgoHelper()
		var env imex.Envelope
		Expect(json.Unmarshal(fmt.Appendf(
			nil,
			`{"version":%d,"type":"policy","name":"Main","key":%q%s}`,
			version,
			"11111111-2222-3333-4444-555555555555",
			fields,
		), &env)).To(Succeed())
		return env
	}

	It("Should decode an export with no key and the name of the file", func(
		ctx SpecContext,
	) {
		got := MustSucceed(versions.DecodeImExEnvelope(ctx, read(3, fields)))
		Expect(got.Key).To(Equal(uuid.Nil()))
		Expect(got.Name).To(Equal("Main"))
		Expect(got.Objects).To(HaveLen(1))
		Expect(got.Role.String()).To(Equal("11111111-2222-3333-4444-555555555555"))
	})

	It("Should refuse a version that the Core does not read", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(ctx, read(99, fields))).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("and the file has version 99")),
			))
	})

	DescribeTable("Should refuse a file that does not say what it allows",
		func(ctx SpecContext, fields, message string) {
			Expect(versions.DecodeImExEnvelope(ctx, read(3, fields))).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
		},
		Entry("with no objects", `,"object":[],"actions":["retrieve"]`,
			`objects: file is not a policy: no "objects" field`),
		Entry("with no actions", `,"objects":[]`,
			`actions: file is not a policy: no "actions" field`),
	)
})
