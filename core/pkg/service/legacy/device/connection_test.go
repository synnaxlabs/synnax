// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Connection", func() {
	DescribeTable("NormalHost",
		func(host, expected string) {
			Expect(MustSucceed(device.NormalHost(host))).To(Equal(expected))
		},
		Entry("an address", "192.168.1.50", "192.168.1.50"),
		Entry("leading zeros", "192.168.001.005", "192.168.1.5"),
		Entry("parts of zeros", "10.0.00.000", "10.0.0.0"),
		Entry("a name", "plc.local.", "plc.local."),
		Entry("a name with numbers", "001.002.003.plc", "001.002.003.plc"),
		Entry("an IPv6 address", "fe80::0001%eth0", "fe80::0001%eth0"),
		Entry("an empty host", "", ""),
	)

	DescribeTable("NormalHost refuses a part that can mean two addresses",
		func(host string) {
			Expect(device.NormalHost(host)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("can mean two addresses")),
			))
		},
		Entry("octal 8", "192.168.1.010"),
		Entry("octal 9", "192.168.1.011"),
		Entry("no octal digit", "192.168.1.08"),
	)

	Describe("Certificates", func() {
		It("Should keep only the certificates that parse", func() {
			first, key := certtestutil.NewPair()
			second, _ := certtestutil.NewPair()
			broken := "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
			Expect(
				device.Certificates([]byte("text\n" + key + first + broken + second)),
			).
				To(Equal(first + second))
		})

		It("Should return an empty string for no certificate", func() {
			_, key := certtestutil.NewPair()
			Expect(device.Certificates([]byte(key))).To(BeEmpty())
		})
	})
})
