// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	"encoding/json/v2"
	"io"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/synnax/pkg/service/http/auth/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

var _ = Describe("Auth", func() {
	DescribeTable("Should accept an auth and round trip it through JSON and msgpack",
		func(a v0.Auth) {
			Expect(a.Validate()).To(Succeed())
			var fromJSON v0.Auth
			Expect(json.Unmarshal(MustSucceed(json.Marshal(a)), &fromJSON)).
				To(Succeed())
			Expect(fromJSON).To(Equal(a))
			var fromMsgpack v0.Auth
			Expect(msgpack.Unmarshal(MustSucceed(msgpack.Marshal(a)), &fromMsgpack)).
				To(Succeed())
			Expect(fromMsgpack).To(Equal(a))
		},
		Entry("none", v0.Auth{Variant: v0.NoneAuth{}}),
		Entry("bearer", v0.Auth{Variant: v0.BearerAuth{Token: uuid.New()}}),
		Entry("basic", v0.Auth{Variant: v0.BasicAuth{
			Username: "admin",
			Password: new(uuid.New()),
		}}),
		Entry(
			"basic with no password",
			v0.Auth{Variant: v0.BasicAuth{Username: "admin"}},
		),
		Entry("API key header", v0.Auth{Variant: v0.APIKeyHeaderAuth{
			Key:    uuid.New(),
			Header: "X-Key",
		}}),
		Entry("API key query parameter", v0.Auth{Variant: v0.APIKeyQueryParamAuth{
			Key:       uuid.New(),
			Parameter: "key",
		}}),
		Entry("digest", v0.Auth{Variant: v0.DigestAuth{
			Username: "admin",
			Password: new(uuid.New()),
		}}),
		Entry(
			"digest with no password",
			v0.Auth{Variant: v0.DigestAuth{Username: "admin"}},
		),
	)

	DescribeTable(
		"Should reject an invalid auth",
		func(a v0.Auth, path string) {
			Expect(a.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("no variant", v0.Auth{}, "type"),
		Entry(
			"a bearer token with no secret",
			v0.Auth{Variant: v0.BearerAuth{}},
			"token",
		),
		Entry(
			"basic auth with a nil password secret",
			v0.Auth{
				Variant: v0.BasicAuth{Username: "admin", Password: new(uuid.UUID{})},
			},
			"password",
		),
		Entry(
			"basic auth with no user name",
			v0.Auth{Variant: v0.BasicAuth{Password: new(uuid.New())}},
			"username",
		),
		Entry(
			"basic auth with a colon in the user name",
			v0.Auth{
				Variant: v0.BasicAuth{Username: "ad:min", Password: new(uuid.New())},
			},
			"username",
		),
		Entry(
			"an API key header with no secret",
			v0.Auth{Variant: v0.APIKeyHeaderAuth{Header: "k"}},
			"key",
		),
		Entry(
			"an API key with no header",
			v0.Auth{Variant: v0.APIKeyHeaderAuth{Key: uuid.New()}},
			"header",
		),
		Entry(
			"an API key header that is not a token",
			v0.Auth{Variant: v0.APIKeyHeaderAuth{Key: uuid.New(), Header: "X API Key"}},
			"header",
		),
		Entry(
			"an API key query parameter with no secret",
			v0.Auth{Variant: v0.APIKeyQueryParamAuth{Parameter: "key"}},
			"key",
		),
		Entry(
			"an API key with no parameter",
			v0.Auth{Variant: v0.APIKeyQueryParamAuth{Key: uuid.New()}},
			"parameter",
		),
		Entry(
			"digest auth with a nil password secret",
			v0.Auth{
				Variant: v0.DigestAuth{Username: "admin", Password: new(uuid.UUID{})},
			},
			"password",
		),
		Entry(
			"digest auth with no user name",
			v0.Auth{Variant: v0.DigestAuth{Password: new(uuid.New())}},
			"username",
		),
		Entry(
			"digest auth with a colon in the user name",
			v0.Auth{Variant: v0.DigestAuth{Username: "ad:min"}},
			"username",
		),
	)

	Describe("msgpack", func() {
		It("Should round trip an auth with no variant", func() {
			var decoded v0.Auth
			Expect(
				msgpack.Unmarshal(MustSucceed(msgpack.Marshal(v0.Auth{})), &decoded),
			).
				To(Succeed())
			Expect(decoded).To(Equal(v0.Auth{}))
		})

		It("Should reject an unknown auth type", func() {
			raw := MustSucceed(msgpack.Marshal(map[string]any{"type": "oauth"}))
			var decoded v0.Auth
			Expect(msgpack.Unmarshal(raw, &decoded)).
				To(MatchError(validate.ErrValidation))
		})

		DescribeTable("Should reject a variant whose fields have the wrong type",
			func(fields map[string]any) {
				raw := MustSucceed(msgpack.Marshal(fields))
				var decoded v0.Auth
				Expect(msgpack.Unmarshal(raw, &decoded)).
					To(MatchError(ContainSubstring("msgpack: ")))
			},
			Entry("bearer", map[string]any{"type": "bearer", "token": 1}),
			Entry("basic", map[string]any{"type": "basic", "username": 1}),
			Entry("API key header", map[string]any{
				"type":   "api_key_header",
				"header": 1,
			}),
			Entry("API key query parameter", map[string]any{
				"type":      "api_key_query_param",
				"parameter": 1,
			}),
			Entry("digest", map[string]any{"type": "digest", "username": 1}),
			Entry("none", map[string]any{"type": []int{1}}),
		)

		It("Should reject truncated input", func() {
			var decoded v0.Auth
			Expect(msgpack.Unmarshal([]byte{0x81}, &decoded)).To(MatchError(io.EOF))
		})
	})
})
