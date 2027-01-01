// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package socket_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apisocket "github.com/synnaxlabs/synnax/pkg/api/udp/socket"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Cursor", func() {
	It("Should accept the name of a socket", func() {
		Expect(apisocket.RetrieveRequest{
			After: &apisocket.Cursor{Name: new("Tank  1")},
		}.Validate()).To(Succeed())
	})

	It("Should refuse a name that no socket can have", func() {
		Expect(apisocket.RetrieveRequest{
			After: &apisocket.Cursor{Name: new("Tank ")},
		}.Validate()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("after.name: Name must contain text")),
		))
	})
})
