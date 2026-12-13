// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions/v0"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Policy", func() {
	It("Should keep the stored name", func() {
		Expect(types.Name[v0.Policy]()).To(Equal("Policy"))
		Expect(types.Name[*v0.Policy]()).To(Equal("Policy"))
	})

	Describe("GorpKey", func() {
		It("Should return the policy's key", func() {
			k := uuid.New()
			Expect(v0.Policy{Key: k}.GorpKey()).To(Equal(k))
		})
	})
})
