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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("Errors", func() {
	codec := errors.NewCodec(auth.ErrorProvider())
	DescribeTable(
		"Correctly encodes/decodes a network portable freighter error",
		func(err error) {
			pld := codec.Encode(err, false)
			Expect(codec.Decode(pld)).To(MatchError(err))
		},
		Entry("InvalidCredentials", auth.ErrInvalidCredentials),
		Entry("AccountUnlinked", auth.ErrAccountUnlinked),
		Entry("ProviderRefused", auth.ErrProviderRefused),
		Entry("MissingCredentials", auth.ErrMissingCredentials),
		Entry("RepeatedUsername", auth.ErrRepeatedUsername),
		Entry("PasswordExists", auth.ErrPasswordExists),
		Entry("InvalidToken", auth.ErrInvalidToken),
		Entry("ExpiredToken", auth.ErrExpiredToken),
		Entry("SessionEnded", auth.ErrSessionEnded),
		Entry("AccessDenied", auth.ErrAccessDenied),
		Entry("Busy", auth.ErrBusy),
		Entry("Auth", auth.ErrAuth),
	)
	It("Should keep the wire type of a disabled user", func() {
		pld := errors.Payload{
			Type: "sy.auth.user_disabled",
			Data: "the user is disabled: auth error",
		}
		err := codec.Decode(pld)
		Expect(err).To(MatchError(auth.ErrAuth))
		Expect(codec.Encode(err, false)).To(Equal(pld))
	})
	DescribeTable("Should keep the wire type of a session that ended for a reason",
		func(pld errors.Payload) {
			err := codec.Decode(pld)
			Expect(err).To(MatchError(auth.ErrInvalidToken))
			Expect(codec.Encode(err, false)).To(Equal(pld))
		},
		Entry("session revoked", errors.Payload{
			Type: "sy.auth.invalid_token.session_revoked",
			Data: "session revoked: invalid token: auth error",
		}),
		Entry("password changed", errors.Payload{
			Type: "sy.auth.invalid_token.password_changed",
			Data: "password changed: invalid token: auth error",
		}),
	)
	It("Should not repeat the sentinel message on each hop", func() {
		err := errors.Wrap(auth.ErrAccessDenied, "channel 5")
		Expect(codec.Decode(
			codec.Encode(codec.Decode(codec.Encode(err, false)), false),
		)).To(MatchError(err.Error()))
	})
	It("Should keep a denial distinct from a plain auth error", func() {
		pld := codec.Encode(auth.ErrAccessDenied, false)
		Expect(errors.Is(codec.Decode(pld), auth.ErrAccessDenied)).To(BeTrue())
		pld = codec.Encode(auth.ErrAuth, false)
		Expect(errors.Is(codec.Decode(pld), auth.ErrAccessDenied)).To(BeFalse())
	})
	It("Should defer non-auth errors to other encoders", func() {
		errTest := errors.New("test error")
		pld := codec.Encode(errTest, false)
		errDecoded := codec.Decode(pld)
		Expect(errors.Is(errDecoded, auth.ErrAuth)).To(BeFalse())
		Expect(errors.Is(errDecoded, errTest)).To(BeTrue())
	})
})
