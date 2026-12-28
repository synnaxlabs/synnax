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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	var (
		svc *scale.Service
		tx  gorp.Tx
		w   scale.Writer
	)
	BeforeEach(func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		w = svc.NewWriter(tx)
	})
	retrieve := func(ctx SpecContext, key scale.Key) scale.Scale {
		GinkgoHelper()
		var s scale.Scale
		Expect(svc.NewRetrieve().
			Where(scale.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	pt104 := func() scale.Scale {
		return scale.Scale{
			Name:       "PT-104",
			InputUnit:  "V",
			OutputUnit: "psi",
			Curve: curve.Curve{Variant: curve.MapCurve{
				PreScaled: spatial.ClosedBounds{Lower: 0.5, Upper: 4.5},
				Scaled:    spatial.Endpoints{Lower: 0, Upper: 500},
			}},
			SerialNumber: "88213",
			Calibrated:   new(telem.TimeStamp(telem.Day)),
			Due:          new(telem.TimeStamp(366 * telem.Day)),
		}
	}

	Describe("CreateMany", func() {
		It("Should create each scale with a new key", func(ctx SpecContext) {
			scales := []scale.Scale{pt104(), {Name: "TC-12", Curve: line}}
			Expect(w.CreateMany(ctx, scales)).To(Succeed())
			for _, s := range scales {
				Expect(s.Key).ToNot(Equal(uuid.Nil()))
				Expect(retrieve(ctx, s.Key)).To(Equal(s))
			}
		})

		DescribeTable("Should store a curve of each kind", func(
			ctx SpecContext,
			variant curve.CurveVariant,
		) {
			s := scale.Scale{Name: "PT-104", Curve: curve.Curve{Variant: variant}}
			Expect(createOne(ctx, w, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Curve.Variant).To(Equal(variant))
		},
			Entry("a line", curve.LinearCurve{Slope: 125, Offset: -62.5}),
			Entry("two points", curve.MapCurve{
				PreScaled: spatial.ClosedBounds{Lower: 4, Upper: 20},
				Scaled:    spatial.Endpoints{Lower: 500, Upper: 0},
			}),
			Entry("a table", curve.TableCurve{Breakpoints: []curve.Breakpoint{
				{PreScaled: 0, Scaled: 1},
				{PreScaled: 1, Scaled: 3},
			}}),
			Entry("a polynomial", curve.PolynomialCurve{Coeffs: []float64{1, 0, 2}}),
		)

		DescribeTable("Should refuse", func(
			ctx SpecContext,
			change func(*scale.Scale),
			msg string,
		) {
			s := pt104()
			change(&s)
			Expect(createOne(ctx, w, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(msg)),
			))
		},
			Entry(
				"a scale with no name",
				func(s *scale.Scale) { s.Name = "" },
				"name: required",
			),
			Entry(
				"a scale with no curve",
				func(s *scale.Scale) { s.Curve = curve.Curve{} },
				"curve",
			),
			Entry(
				"a map with two equal readings",
				func(s *scale.Scale) {
					s.Curve.Variant = curve.MapCurve{
						PreScaled: spatial.ClosedBounds{Lower: 1, Upper: 1},
						Scaled:    spatial.Endpoints{Upper: 1},
					}
				},
				"curve.pre_scaled",
			),
			Entry(
				"a calibration with a time of day",
				func(s *scale.Scale) { s.Calibrated = new(telem.SecondTS) },
				"calibrated: must be midnight UTC of a day",
			),
			Entry(
				"a due date with a time of day",
				func(s *scale.Scale) { s.Due = new(telem.SecondTS) },
				"due: must be midnight UTC of a day",
			),
		)

		It("Should stop at the first scale that is not valid", func(ctx SpecContext) {
			scales := []scale.Scale{pt104(), {}, {Name: "TC-12", Curve: line}}
			Expect(w.CreateMany(ctx, scales)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("name: required")),
			))
			Expect(scales[2].Key).To(Equal(uuid.Nil()))
		})

		It("Should refuse a scale whose key exists", func(ctx SpecContext) {
			s := pt104()
			Expect(createOne(ctx, w, &s)).To(Succeed())
			again := scale.Scale{Key: s.Key, Name: "TC-12", Curve: line}
			Expect(createOne(ctx, w, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("scale %s already exists", s.Key)),
			))
		})
	})

	Describe("Apply", func() {
		var s scale.Scale
		BeforeEach(func(ctx SpecContext) {
			s = pt104()
			Expect(createOne(ctx, w, &s)).To(Succeed())
		})
		set := func(value any, path ...string) scale.Action {
			return scale.NewSetAction(scale.SetPayload{Path: path, Value: value})
		}

		It("Should store the result of the actions", func(ctx SpecContext) {
			Expect(w.Apply(
				ctx,
				s.Key,
				set("PT-104B", "name"),
				set(510, "curve", "scaled", "upper"),
			)).To(Succeed())
			expected := s
			expected.Name = "PT-104B"
			expected.Curve.Variant = curve.MapCurve{
				PreScaled: spatial.ClosedBounds{Lower: 0.5, Upper: 4.5},
				Scaled:    spatial.Endpoints{Lower: 0, Upper: 510},
			}
			Expect(retrieve(ctx, s.Key)).To(Equal(expected))
		})

		It("Should refuse a result that is not valid", func(ctx SpecContext) {
			Expect(w.Apply(ctx, s.Key, set(4.5, "curve", "pre_scaled", "lower"))).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("curve.pre_scaled")),
				))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
		})

		It("Should refuse a due date with a time of day", func(ctx SpecContext) {
			Expect(w.Apply(ctx, s.Key, set(telem.SecondTS, "due"))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("due: must be midnight UTC of a day")),
			))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			Expect(w.Apply(
				ctx,
				s.Key,
				scale.NewCreateAction(scale.CreatePayload{Scale: s}),
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("only the Core dispatches a scale create")),
			))
		})

		It("Should return an error for a key with no scale", func(ctx SpecContext) {
			Expect(w.Apply(ctx, uuid.New(), set("A", "name"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Delete", func() {
		It("Should delete the scales", func(ctx SpecContext) {
			a, b := pt104(), scale.Scale{Name: "TC-12", Curve: line}
			Expect(createOne(ctx, w, &a)).To(Succeed())
			Expect(createOne(ctx, w, &b)).To(Succeed())
			Expect(w.Delete(ctx, a.Key, b.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(scale.MatchKeys(a.Key, b.Key)).
				Exists(ctx, tx)).To(BeFalse())
		})

		It("Should not return an error for a key with no scale", func(
			ctx SpecContext,
		) {
			Expect(w.Delete(ctx, uuid.New())).To(Succeed())
		})
	})
})
