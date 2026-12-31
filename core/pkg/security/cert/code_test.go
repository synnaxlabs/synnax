// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cert_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Fingerprint", func() {
	It("Should return the SHA-256 of the certificate", func() {
		f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
			FS:      xfs.NewMem(),
			KeySize: testutil.SmallKeySize,
		}))
		Expect(f.CreateCAPair()).To(Succeed())
		ca, _ := MustSucceed2(f.Loader.LoadCAPair())
		sum := sha256.Sum256(ca.Raw)
		Expect(cert.Fingerprint(ca)).To(Equal(hex.EncodeToString(sum[:])))
	})
})

var _ = Describe("Code", func() {
	// The Console and the management tool make the same code, and their specs pin the
	// same pairs.
	DescribeTable("Should return the first 80 bits in base 32",
		func(fingerprint, code string) {
			Expect(cert.Code(fingerprint)).To(Equal(code))
		},
		Entry(
			"of a hash",
			"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
			"XJ4B-NP4P-AHH6-UQKB",
		),
		Entry("of zeros", strings.Repeat("0", 64), "AAAA-AAAA-AAAA-AAAA"),
		Entry("of ones", strings.Repeat("f", 64), "7777-7777-7777-7777"),
	)

	DescribeTable("Should refuse what is not a fingerprint",
		func(fingerprint string) {
			Expect(
				cert.Code(fingerprint),
			).Error().
				To(MatchError(validate.ErrValidation))
		},
		Entry("with no text", ""),
		Entry("with a short hash", strings.Repeat("0", 62)),
		Entry("with a letter that is not hexadecimal", strings.Repeat("g", 64)),
	)
})
