// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
)

var _ = Describe("Secrets", func() {
	key := uuid.MustParse("33333333-3333-4333-8333-333333333333")

	DescribeTable("Should return the secret of each login that holds one",
		func(a auth.AuthVariant) {
			Expect(auth.Secrets(auth.Auth{Variant: a})).To(Equal([]secret.Key{key}))
		},
		Entry("bearer", auth.BearerAuth{Token: key}),
		Entry("basic", auth.BasicAuth{Username: "admin", Password: new(key)}),
		Entry("API key header", auth.APIKeyHeaderAuth{Key: key, Header: "X-Key"}),
		Entry(
			"API key query parameter",
			auth.APIKeyQueryParamAuth{Key: key, Parameter: "key"},
		),
		Entry("digest", auth.DigestAuth{Username: "admin", Password: new(key)}),
	)

	DescribeTable("Should return no secret for a login that holds none",
		func(a auth.Auth) { Expect(auth.Secrets(a)).To(BeEmpty()) },
		Entry("none", auth.Auth{Variant: auth.NoneAuth{}}),
		Entry(
			"basic with no password",
			auth.Auth{Variant: auth.BasicAuth{Username: "admin"}},
		),
		Entry(
			"digest with no password",
			auth.Auth{Variant: auth.DigestAuth{Username: "admin"}},
		),
		Entry("no variant", auth.Auth{}),
	)
})
