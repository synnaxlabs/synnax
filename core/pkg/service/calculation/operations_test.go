// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Operations", func() {
	var (
		window = calculation.Window{
			Duration: new(telem.Second),
			Reset:    new(channel.Key(7)),
		}
		minimum = calculation.Operation{
			Variant: calculation.MinOperation{Window: window},
		}
		maximum = calculation.Operation{
			Variant: calculation.MaxOperation{Window: window},
		}
		average = calculation.Operation{
			Variant: calculation.AvgOperation{Window: window},
		}
		derivative = calculation.Operation{Variant: calculation.DerivativeOperation{}}
	)

	DescribeTable("WindowOf",
		func(op calculation.Operation, expected calculation.Window) {
			Expect(calculation.WindowOf(op)).To(Equal(expected))
		},
		Entry("Should return the window of a minimum", minimum, window),
		Entry("Should return the window of a maximum", maximum, window),
		Entry("Should return the window of an average", average, window),
		Entry(
			"Should return the zero window for a derivative",
			derivative,
			calculation.Window{},
		),
		Entry(
			"Should return the zero window for an operation with no variant",
			calculation.Operation{},
			calculation.Window{},
		),
	)

	Describe("Resets", func() {
		It("Should return the reset channels in the order of the operations", func() {
			other := calculation.Operation{Variant: calculation.MaxOperation{
				Window: calculation.Window{Reset: new(channel.Key(3))},
			}}
			Expect(calculation.Resets([]calculation.Operation{
				average, derivative, other,
			})).To(Equal([]channel.Key{7, 3}))
		})

		It("Should return none for operations with no reset channel", func() {
			Expect(calculation.Resets([]calculation.Operation{
				derivative,
				{Variant: calculation.MinOperation{
					Window: calculation.Window{Duration: new(telem.Second)},
				}},
			})).To(BeEmpty())
		})
	})
})
