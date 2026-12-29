// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v2 "github.com/synnaxlabs/x/color/versions/v2"
	v3 "github.com/synnaxlabs/x/color/versions/v3"
)

var _ = Describe("Migrate", func() {
	It("Should keep a band and leave it not normal", func(ctx SpecContext) {
		c := v2.Color{R: 1, G: 2, B: 3, A: 4}
		old := v2.Band{Key: "b", Threshold: 2, Color: c, Flashing: true}
		Expect(v3.MigrateBand(ctx, old)).To(Equal(v3.Band{
			Key: "b", Threshold: 2, Color: c, Flashing: true, Normal: false,
		}))
	})

	It("Should keep the bands of a scale in order", func(ctx SpecContext) {
		old := v2.Scale{
			Bands:  []v2.Band{{Key: "b", Threshold: 2}, {Key: "a", Threshold: 1}},
			Smooth: true,
		}
		Expect(v3.MigrateScale(ctx, old)).To(Equal(v3.Scale{
			Bands:  []v3.Band{{Key: "b", Threshold: 2}, {Key: "a", Threshold: 1}},
			Smooth: true,
		}))
	})
})
