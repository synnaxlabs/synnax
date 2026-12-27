// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
)

var _ = Describe("FIPSRefusedPolicy", func() {
	withSecurity := func(v server.SecurityVariant) server.Server {
		var s server.Server
		s.Connection.Security.Variant = v
		return s
	}
	channel := func(p server.SecurityPolicy) server.SecuredChannel {
		return server.SecuredChannel{Policy: p}
	}
	DescribeTable(
		"Should refuse Basic256 and Basic128Rsa15",
		func(v server.SecurityVariant, policy server.SecurityPolicy, refused bool) {
			got, ok := server.FIPSRefusedPolicy(withSecurity(v))
			Expect(ok).To(Equal(refused))
			Expect(got).To(Equal(policy))
		},
		Entry(
			"Basic256 with sign",
			server.SignSecurity{SecuredChannel: channel(server.SecurityPolicyBasic256)},
			server.SecurityPolicyBasic256,
			true,
		),
		Entry(
			"Basic128Rsa15 with sign and encrypt",
			server.SignAndEncryptSecurity{
				SecuredChannel: channel(server.SecurityPolicyBasic128Rsa15),
			},
			server.SecurityPolicyBasic128Rsa15,
			true,
		),
		Entry(
			"Basic256Sha256 with sign and encrypt",
			server.SignAndEncryptSecurity{
				SecuredChannel: channel(server.SecurityPolicyBasic256Sha256),
			},
			server.SecurityPolicyBasic256Sha256,
			false,
		),
		Entry("no security", server.NoneSecurity{}, server.SecurityPolicy(""), false),
	)
})
