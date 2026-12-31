// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
)

// v0.62.1 gave the PEM to AppendCertsFromPEM, which skips each block that is not a
// certificate and needs one that is.
var _ = DescribeTable("Check: the move keeps a Kafka device whose CA v0.62.1 took",
	func(ctx SpecContext, before, after string) {
		pem, key := certtestutil.NewPair()
		if before == "key" {
			before = key
		}
		c := moveDevice(ctx, map[string]any{
			"brokers":        []any{"a:9092"},
			"secure":         true,
			"ca_certificate": before + pem + after,
		})
		Expect(c.Transport.Variant).To(HaveField(
			"ServerTrust.Variant",
			BeAssignableToTypeOf(tls.CertificateAuthorityServerTrust{}),
		))
	},
	Entry("a plain PEM", "", ""),
	Entry("text before the PEM", "subject=CN = Plant CA\n", ""),
	Entry("a private key before the PEM", "key", ""),
	Entry(
		"a parameters block after the PEM",
		"",
		"-----BEGIN EC PARAMETERS-----\nBggqhkjOPQMBBw==\n-----END EC PARAMETERS-----\n",
	),
	Entry("a certificate that does not parse after the PEM", "",
		"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"),
)
