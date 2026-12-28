// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Reduce", func() {
	var base scale.Scale
	BeforeEach(func() {
		base = scale.Scale{Key: uuid.New(), Name: "PT-104", Curve: line}
	})
	set := func(value any, path ...string) scale.Action {
		return scale.NewSetAction(scale.SetPayload{Path: path, Value: value})
	}

	It("Should record a calibration", func() {
		res := MustSucceed(scale.Reduce(
			base,
			set("88213", "serial_number"),
			set(int64(telem.SecondTS), "calibrated"),
			set(int64(2*telem.SecondTS), "due"),
		))
		Expect(res.SerialNumber).To(Equal("88213"))
		Expect(res.Calibrated).To(HaveValue(Equal(telem.SecondTS)))
		Expect(res.Due).To(HaveValue(Equal(2 * telem.SecondTS)))
	})

	It("Should clear a due date", func() {
		base.Due = new(telem.SecondTS)
		res := MustSucceed(scale.Reduce(base, scale.NewRemoveAction(
			scale.RemovePayload{Key: "due"},
		)))
		Expect(res.Due).To(BeNil())
	})

	It("Should set one field of a curve", func() {
		res := MustSucceed(scale.Reduce(base, set(125, "curve", "slope")))
		Expect(res.Curve).To(Equal(curve.Curve{
			Variant: curve.LinearCurve{Slope: 125},
		}))
	})

	It("Should change the kind of a curve", func() {
		res := MustSucceed(scale.Reduce(base, set(
			map[string]any{"type": "polynomial", "coeffs": []any{0, 2}},
			"curve",
		)))
		Expect(res.Curve).To(Equal(curve.Curve{
			Variant: curve.PolynomialCurve{Coeffs: []float64{0, 2}},
		}))
	})

	DescribeTable("Should reject", func(act func() scale.Action, msg string) {
		Expect(scale.Reduce(base, act())).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(msg)),
		))
	},
		Entry(
			"a change to the key",
			func() scale.Action { return set(uuid.New().String(), "key") },
			"[key]: the path names no editable field",
		),
		Entry(
			"a create",
			func() scale.Action {
				return scale.NewCreateAction(scale.CreatePayload{Scale: base})
			},
			"only the Core dispatches a scale create",
		),
	)
})
