// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	. "github.com/synnaxlabs/synnax/pkg/service/auth/testutil"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("HaveWireType", func() {
	It("Should match the type that a client decodes", func() {
		err := errors.Wrap(auth.ErrInvalidToken, "renewing the session")
		Expect(err).To(HaveWireType("sy.auth.invalid_token"))
		Expect(err).ToNot(HaveWireType("sy.auth"))
	})
	It("Should not match an error by its message", func() {
		err := errors.Wrap(auth.ErrInvalidToken, "session revoked")
		Expect(err).ToNot(HaveWireType("sy.auth.invalid_token.session_revoked"))
	})
})
