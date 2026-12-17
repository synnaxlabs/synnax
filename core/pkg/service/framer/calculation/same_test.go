// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("sameCalculation", func() {
	withWindow := func(w calculation.Window) calculation.Calculation {
		return calculation.Calculation{
			Expression: "return a",
			Operations: []calculation.Operation{
				{Variant: calculation.AvgOperation{Window: w}},
			},
		}
	}

	It("Should hold two copies of one duration as the same", func() {
		a := withWindow(calculation.Window{Duration: new(telem.Second)})
		b := withWindow(calculation.Window{Duration: new(telem.Second)})
		Expect(sameCalculation(a, b)).To(BeTrue())
	})

	It("Should hold two different durations as different", func() {
		a := withWindow(calculation.Window{Duration: new(telem.Second)})
		b := withWindow(calculation.Window{Duration: new(2 * telem.Second)})
		Expect(sameCalculation(a, b)).To(BeFalse())
	})

	It("Should hold a duration and no duration as different", func() {
		a := withWindow(calculation.Window{Duration: new(telem.Second)})
		b := withWindow(calculation.Window{})
		Expect(sameCalculation(a, b)).To(BeFalse())
	})
})
