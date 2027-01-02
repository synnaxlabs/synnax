// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth/pb"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	DescribeTable("Should round trip each auth variant",
		func(a auth.Auth) {
			translated := MustSucceed(pb.AuthToPB(a))
			Expect(pb.AuthFromPB(translated)).To(Equal(a))
		},
		Entry("none", auth.Auth{Variant: auth.NoneAuth{}}),
		Entry("bearer", auth.Auth{Variant: auth.BearerAuth{Token: uuid.New()}}),
		Entry("basic", auth.Auth{Variant: auth.BasicAuth{
			Username: "operator",
			Password: new(uuid.New()),
		}}),
		Entry("basic with no password", auth.Auth{Variant: auth.BasicAuth{
			Username: "operator",
		}}),
		Entry("API key header", auth.Auth{Variant: auth.APIKeyHeaderAuth{
			Key:    uuid.New(),
			Header: "X-API-Key",
		}}),
		Entry("API key query parameter", auth.Auth{
			Variant: auth.APIKeyQueryParamAuth{Key: uuid.New(), Parameter: "key"},
		}),
		Entry("digest", auth.Auth{Variant: auth.DigestAuth{
			Username: "operator",
			Password: new(uuid.New()),
		}}),
		Entry("digest with no password", auth.Auth{Variant: auth.DigestAuth{
			Username: "operator",
		}}),
	)
})
