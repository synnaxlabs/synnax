// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "github.com/synnaxlabs/synnax/pkg/service/color/versions/v1"
	"github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Named", func() {
	Describe("Inline", func() {
		It("Should return a fixed color with the light value", func() {
			light := MustSucceed(color.Parse("#ff0000"))
			dark := MustSucceed(color.Parse("#00ff00"))
			named := v1.Named{Name: "Breaker", Light: light, Dark: &dark}
			Expect(named.Inline()).To(Equal(v1.FixedRef{Value: light}))
		})
	})
})
