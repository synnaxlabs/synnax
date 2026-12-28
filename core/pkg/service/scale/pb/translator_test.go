// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/scale/pb"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	DescribeTable("Should round trip a scale with a curve of each kind", func(
		variant curve.CurveVariant,
	) {
		s := scale.Scale{
			Key:          uuid.New(),
			Name:         "PT-104",
			InputUnit:    "V",
			OutputUnit:   "psi",
			Curve:        curve.Curve{Variant: variant},
			SerialNumber: "88213",
			Calibrated:   new(telem.SecondTS),
			Due:          new(2 * telem.SecondTS),
			Uses:         []resource.ID{{Type: resource.TypeTask, Key: "1"}},
		}
		Expect(pb.ScaleFromPB(MustSucceed(pb.ScaleToPB(s)))).To(Equal(s))
	},
		Entry("a line", curve.LinearCurve{Slope: 125, Offset: -62.5}),
		Entry("two points", curve.MapCurve{
			PreScaled: spatial.ClosedBounds{Lower: 0.5, Upper: 4.5},
			Scaled:    spatial.Endpoints{Lower: 500, Upper: 0},
		}),
		Entry("a table", curve.TableCurve{Breakpoints: []curve.Breakpoint{
			{PreScaled: 0, Scaled: 1},
			{PreScaled: 1, Scaled: 3},
		}}),
		Entry("a polynomial", curve.PolynomialCurve{Coeffs: []float64{1, 0, 2}}),
	)
})
