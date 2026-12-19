// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package license_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/license"
)

var _ = Describe("FIPSApproved", func() {
	DescribeTable(
		"Should refuse only a key bound with Argon2id fingerprints",
		func(scheme uint8, fingerprints []string, approved bool) {
			lic := license.License{
				FingerprintScheme: scheme,
				Fingerprints:      fingerprints,
			}
			Expect(lic.FIPSApproved()).To(Equal(approved))
		},
		Entry("scheme 1 with fingerprints", uint8(1), []string{"ab"}, false),
		Entry("scheme 2 with fingerprints", uint8(2), []string{"ab"}, true),
		Entry("scheme 1 with no fingerprint", uint8(1), nil, true),
	)
})
