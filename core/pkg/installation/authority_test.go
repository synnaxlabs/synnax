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

	It("Should hold the certificate, its hash, and its end", func() {
		a := installation.NewAuthority(ca)
		block, rest := pem.Decode([]byte(a.Certificate))
		Expect(rest).To(BeEmpty())
		Expect(block.Type).To(Equal("CERTIFICATE"))
		Expect(block.Bytes).To(Equal(ca.Raw))
		sum := sha256.Sum256(ca.Raw)
		Expect(a.Fingerprint).To(Equal(hex.EncodeToString(sum[:])))
		Expect(a.Expires).To(Equal(telem.NewTimeStamp(ca.NotAfter)))
	})

	DescribeTable("Should tell when it ends within 60 days",
		func(left time.Duration, soon bool) {
			a := installation.NewAuthority(ca)
			Expect(a.EndsSoon(ca.NotAfter.Add(-left))).To(Equal(soon))
		},
		Entry("61 days before", 61*day, false),
		Entry("60 days before", 60*day, true),
		Entry("after the end", -day, true),
	)
})
