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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v1"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Validate", func() {
	DescribeTable(
		"Should reject a pointer that is not a JSON Pointer",
		func(v interface{ Validate() error }) {
			Expect(v.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("pointer")),
			))
		},
		Entry("a read pointer with no leading slash", v1.ReadField{Pointer: "a"}),
		Entry(
			"a channel pointer with a bad escape",
			v1.ChannelField{Pointer: "/a~2"},
		),
		Entry(
			"a static write field pointer with no leading slash",
			v1.WriteField{Variant: v1.StaticWriteField{
				BaseWriteField: v1.BaseWriteField{Pointer: "a"},
			}},
		),
	)

	It("Should accept an empty pointer and an escaped pointer", func() {
		Expect(v1.BaseWriteField{}.Validate()).To(Succeed())
		Expect(v1.BaseWriteField{Pointer: "/a~1b/~0c"}.Validate()).To(Succeed())
	})
})
