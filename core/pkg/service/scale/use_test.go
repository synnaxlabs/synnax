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

var _ = Describe("Use", func() {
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
		pt104 = scale.Scale{Name: "PT-104", RawUnit: "V", Curve: line}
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
			Entry("the raw unit", "mV", true, "raw_unit"),
			Entry("the name", "PT-105", false, "name"),
			Entry("the scaled unit", "bar", false, "scaled_unit"),
			Entry("the serial number", "88213", false, "serial_number"),
		)

		It("Should cover the order of the keys", func(ctx SpecContext) {
			other := scale.Scale{Name: "LC-203", RawUnit: "mV/V", Curve: line}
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

	Describe("A config of a task", func() {
		type config struct{ uses []scale.Use }
		usesOf := func(c *config) []scale.Use { return c.uses }

		It("Should hash the scales that the config uses, in order", func(
			ctx SpecContext,
		) {
			other := scale.Scale{Name: "LC-203", RawUnit: "mV/V", Curve: line}
			Expect(createOne(ctx, w, &other)).To(Succeed())
			want, got := content.NewHash(), content.NewHash()
			Expect(svc.Hash(ctx, tx, &want, other.Key, pt104.Key)).To(Succeed())
			Expect(svc.HashReferences(usesOf)(ctx, tx, &config{uses: []scale.Use{
				{Name: "port AIN1", Scale: other.Key},
				{Name: "port AIN0", Scale: pt104.Key},
			}}, &got)).To(Succeed())
			Expect(got.Sum()).To(Equal(want.Sum()))
		})

		It("Should refuse a config that uses a scale on a port in another unit", func(
			ctx SpecContext,
		) {
			check := svc.CheckReferences(usesOf)
			use := scale.Use{Name: "port AIN0", Unit: "V", Scale: pt104.Key}
			Expect(check(ctx, tx, &config{uses: []scale.Use{use}})).To(Succeed())
			use.Unit = "K"
			Expect(check(ctx, tx, &config{uses: []scale.Use{use}})).
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("CheckUnits", func() {
		check := func(ctx context.Context, unit string) error {
			return svc.CheckUnits(ctx, tx, []scale.Use{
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
					MatchError(`port AIN0 is in `+unit+
						`, but its scale "PT-104" takes V`),
				))
			},
			Entry("of another size", "mV"),
			Entry("of another kind", "K"),
		)

		DescribeTable("Should compare the units that a port reads in",
			func(ctx SpecContext, port, raw string, same bool) {
				sc := scale.Scale{Name: "LC-203", RawUnit: raw, Curve: line}
				Expect(createOne(ctx, w, &sc)).To(Succeed())
				err := svc.CheckUnits(ctx, tx, []scale.Use{
					{Name: "ai0", Unit: port, Scale: sc.Key},
				})
				if same {
					Expect(err).ToNot(HaveOccurred())
				} else {
					Expect(err).To(MatchError(validate.ErrValidation))
				}
			},
			Entry("one ratio", "mV/V", "mV/V", true),
			Entry("two ratios", "mV/V", "V/V", false),
			Entry("a ratio and a voltage", "V/V", "V", false),
			Entry("two temperatures", "°C", "°F", false),
			Entry("a temperature and kelvins", "°C", "K", false),
			Entry("a resistance and a voltage", "Ω", "V", false),
			Entry("two names of a degree", "°", "deg", true),
			Entry("a degree and a radian", "°", "rad", false),
			Entry("a unit and text that names no unit", "mV/V", "divisions", true),
			Entry("two ways to write one unit", "°C", "degC", true),
			Entry("strain and a millionth of it", "strain", "µε", false),
			Entry("a force that NI calls pounds", "lb", "lbf", true),
			Entry("an acceleration that NI calls g", "g", "g₀", true),
		)

		It("Should pass a scale that does not say its raw unit", func(
			ctx SpecContext,
		) {
			open := scale.Scale{Name: "TC-12", Curve: line}
			Expect(createOne(ctx, w, &open)).To(Succeed())
			Expect(svc.CheckUnits(ctx, tx, []scale.Use{
				{Name: "port AIN0", Unit: "K", Scale: open.Key},
			})).To(Succeed())
		})

		It("Should pass a scale that does not exist", func(ctx SpecContext) {
			Expect(svc.CheckUnits(ctx, tx, []scale.Use{
				{Name: "port AIN0", Unit: "V", Scale: uuid.New()},
			})).To(Succeed())
		})
	})
})
