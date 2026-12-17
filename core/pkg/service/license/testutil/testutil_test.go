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
	"crypto/mldsa"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/license/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Sign", func() {
	It("Should return a key that Verify accepts", func() {
		priv := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA44()))
		exp := uint32(time.Now().Add(time.Hour).Unix())
		lic := license.License{
			Jti:               uuid.New(),
			Iat:               uint32(time.Now().Unix()),
			Exp:               &exp,
			ClaimsVersion:     1,
			Organization:      uuid.New(),
			Edition:           license.EditionEnterprise,
			FingerprintScheme: 1,
			Machines:          1,
		}
		key := MustSucceed(testutil.Sign(priv, "a", lic))
		anchors := license.Anchors{"a": priv.PublicKey()}
		Expect(license.Verify(anchors, key)).To(Equal(lic))
	})
})
