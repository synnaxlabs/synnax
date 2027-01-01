// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Authority", func() {
	const day = 24 * time.Hour
	var ca *x509.Certificate
	BeforeEach(func() {
		factory := MustSucceed(cert.NewFactory(cert.FactoryConfig{
			FS:      xfs.NewMem(),
			KeySize: testutil.SmallKeySize,
		}))
		Expect(factory.CreateCAPair()).To(Succeed())
		ca, _ = MustSucceed2(factory.Loader.LoadCAPair())
	})

	It("Should hold the certificate, its hash, and its dates", func() {
		a := installation.NewAuthority(ca)
		block, rest := pem.Decode([]byte(a.Certificate))
		Expect(rest).To(BeEmpty())
		Expect(block.Type).To(Equal("CERTIFICATE"))
		Expect(block.Bytes).To(Equal(ca.Raw))
		sum := sha256.Sum256(ca.Raw)
		Expect(a.Fingerprint).To(Equal(hex.EncodeToString(sum[:])))
		Expect(a.Starts).To(Equal(telem.NewTimeStamp(ca.NotBefore)))
		Expect(a.Expires).To(Equal(telem.NewTimeStamp(ca.NotAfter)))
	})

	Describe("Warning", func() {
		const docs = "https://docs.synnaxlabs.com/reference/enterprise/" +
			"tls#replace-the-ca."
		warnAt := func(now time.Time) string {
			GinkgoHelper()
			return installation.NewAuthority(ca).Warning(now)
		}

		It("Should tell to check a clock that is behind", func() {
			Expect(
				warnAt(time.Date(2010, time.January, 1, 12, 0, 0, 0, time.UTC)),
			).To(Equal(
				"The date of this computer, 2010-01-01, is before the CA certificate " +
					"was made, so no client can connect with TLS, which other " +
					"computers need. This computer still records data. Check its " +
					"date and time.",
			))
		})

		It("Should tell to replace it before it ends", func() {
			Expect(warnAt(ca.NotAfter.Add(-60 * day))).To(Equal(
				"The CA certificate ends on " + ca.NotAfter.Format(time.DateOnly) +
					". After that, no client can connect with TLS, which other " +
					"computers need. To replace it, see " + docs,
			))
		})

		It("Should tell to replace it after it ended", func() {
			Expect(warnAt(ca.NotAfter)).To(Equal(
				"The CA certificate ended on " + ca.NotAfter.Format(time.DateOnly) +
					", so no client can connect with TLS, which other computers " +
					"need. This computer still records data. To replace it, see " +
					docs,
			))
		})

		DescribeTable("Should be empty while the dates are good",
			func(now func() time.Time) { Expect(warnAt(now())).To(BeEmpty()) },
			Entry("from its start", func() time.Time { return ca.NotBefore }),
			Entry("until 60 days before its end", func() time.Time {
				return ca.NotAfter.Add(-61 * day)
			}),
		)
	})
})
