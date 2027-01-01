// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Validate", func() {
	DescribeTable(
		"Should reject a path with a query, a fragment, or whitespace",
		func(v interface{ Validate() error }) {
			Expect(v.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("path")),
			))
		},
		Entry("a read path with a query", v4.ReadEndpoint{
			Method: v4.MethodGet,
			Path:   "/a?b=1",
		}),
		Entry("a read path with whitespace", v4.ReadEndpoint{
			Method: v4.MethodGet,
			Path:   "/a b",
		}),
		Entry("a write path with a fragment", v4.WriteEndpoint{
			Method: v4.MethodPost,
			Path:   "/a#b",
		}),
	)

	It("Should accept a plain path", func() {
		Expect(
			v4.ReadEndpoint{Method: v4.MethodGet, Path: "/a/b"}.Validate(),
		).To(Succeed())
	})
})
