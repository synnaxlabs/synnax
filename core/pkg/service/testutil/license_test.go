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
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = Describe("License", func() {
	Describe("Signer", func() {
		It("should sign a license its anchors verify", func() {
			signer := testutil.NewSigner()
			lic := testutil.NewLicense()
			Expect(license.Verify(signer.Anchors, signer.Sign(lic))).To(Equal(lic))
		})
		It("should not verify a license from another signer", func() {
			signer := testutil.NewSigner()
			Expect(license.Verify(
				testutil.NewSigner().Anchors, signer.Sign(testutil.NewLicense()),
			)).Error().To(MatchError(license.ErrInvalid))
		})
	})
})
