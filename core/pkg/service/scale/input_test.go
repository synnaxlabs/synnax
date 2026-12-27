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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/content"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Input", func() {
	var (
		svc   *scale.Service
		tx    gorp.Tx
		w     scale.Writer
		pt104 scale.Scale
	)
	BeforeEach(func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		w = svc.NewWriter(tx)
		pt104 = scale.Scale{Name: "PT-104", InputUnit: "V", Curve: line}
		Expect(createOne(ctx, w, &pt104)).To(Succeed())
	})

	Describe("Hash", func() {
		sum := func(ctx context.Context, keys ...scale.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, keys...)).To(Succeed())
			return h.Sum()
		}

		DescribeTable("Should change only with what the scale does to a reading",
			func(ctx SpecContext, value any, changes bool, path ...string) {
				before := sum(ctx, pt104.Key)
				Expect(w.Apply(ctx, pt104.Key, scale.NewSetAction(
					scale.SetPayload{Path: path, Value: value},
				))).To(Succeed())
				if changes {
					Expect(sum(ctx, pt104.Key)).ToNot(Equal(before))
				} else {
					Expect(sum(ctx, pt104.Key)).To(Equal(before))
				}
			},
			Entry("the slope", 125, true, "curve", "slope"),
			Entry("the input unit", "mV", true, "input_unit"),
			Entry("the name", "PT-105", false, "name"),
			Entry("the output unit", "bar", false, "output_unit"),
			Entry("the serial number", "88213", false, "serial_number"),
		)

		It("Should cover the order of the keys", func(ctx SpecContext) {
			other := scale.Scale{Name: "LC-203", InputUnit: "mV/V", Curve: line}
			Expect(createOne(ctx, w, &other)).To(Succeed())
			Expect(sum(ctx, pt104.Key, other.Key)).
				ToNot(Equal(sum(ctx, other.Key, pt104.Key)))
		})

		It("Should tell a scale that does not exist from one that does", func(
			ctx SpecContext,
		) {
			missing := sum(ctx, uuid.New())
			Expect(missing).To(Equal(sum(ctx, uuid.New())))
			Expect(missing).ToNot(Equal(sum(ctx, pt104.Key)))
			Expect(missing).ToNot(Equal(sum(ctx)))
		})
	})

	Describe("CheckUnits", func() {
		check := func(ctx context.Context, unit string) error {
			return svc.CheckUnits(ctx, tx, []scale.Input{
				{Name: "port AIN0", Unit: unit, Scale: pt104.Key},
			})
		}

		DescribeTable("Should pass an input that can use the scale",
			func(ctx SpecContext, unit string) {
				Expect(check(ctx, unit)).To(Succeed())
			},
			Entry("the same unit", "V"),
			Entry("a unit that is not known", ""),
			Entry("text that names no unit", "counts of the bridge"),
		)

		DescribeTable("Should refuse an input that reads in another unit",
			func(ctx SpecContext, unit string) {
				Expect(check(ctx, unit)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(`port AIN0 reads in `+unit+
						`, but its scale "PT-104" takes V`),
				))
			},
			Entry("of another size", "mV"),
			Entry("of another kind", "K"),
		)

		It("Should pass a scale that does not say its input unit", func(
			ctx SpecContext,
		) {
			open := scale.Scale{Name: "TC-12", Curve: line}
			Expect(createOne(ctx, w, &open)).To(Succeed())
			Expect(svc.CheckUnits(ctx, tx, []scale.Input{
				{Name: "port AIN0", Unit: "K", Scale: open.Key},
			})).To(Succeed())
		})

		It("Should pass a scale that does not exist", func(ctx SpecContext) {
			Expect(svc.CheckUnits(ctx, tx, []scale.Input{
				{Name: "port AIN0", Unit: "V", Scale: uuid.New()},
			})).To(Succeed())
		})
	})
})
