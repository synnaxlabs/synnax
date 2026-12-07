// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	grpcauth "github.com/synnaxlabs/synnax/pkg/transport/grpc/auth"
)

var _ = Describe("Auth", func() {
	Describe("Subject", func() {
		It("Should round-trip a resource ID", func() {
			id := resource.ID{Type: resource.TypeUser, Key: "bob"}
			Expect(grpcauth.SubjectBackward(grpcauth.SubjectForward(id))).To(Equal(id))
		})
		It("Should read a missing subject as the zero ID", func() {
			Expect(grpcauth.SubjectBackward(nil)).To(BeZero())
		})
	})
})
