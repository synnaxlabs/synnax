// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v6_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v6 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v6"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ = Describe("Range", func() {
	It("Should return its key and its resource", func() {
		k := uuid.New()
		Expect(v6.Range{Key: k}.GorpKey()).To(Equal(k))
		Expect(v6.Range{Key: k}.ResourceID()).To(Equal(resource.ID{
			Type: resource.TypeRange, Key: k.String(),
		}))
	})

	It("Should accept a range with an origin and refuse an empty one", func() {
		r := v6.Range{Name: "Hot fire", Origin: new(uuid.New())}
		Expect(r.Validate()).To(Succeed())
		r.Origin = new(uuid.UUID{})
		Expect(r.Validate()).To(MatchError(ContainSubstring("origin")))
	})
})
