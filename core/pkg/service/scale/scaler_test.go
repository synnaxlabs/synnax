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
	"fmt"
	"math"
	"sync"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Scaler", func() {
	var (
		db     *gorp.DB
		svc    *scale.Service
		key    scale.Key
		scaler *scale.Scaler
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		created := []scale.Scale{{
			Name:  "PT-104",
			Curve: curve.Curve{Variant: curve.LinearCurve{Slope: 125, Offset: -62.5}},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, created)
		})).To(Succeed())
		key = created[0].Key
		scaler = MustSucceed(svc.NewScaler(ctx, db, []scale.Key{key}))
	})

	converter := func(name string, dt telem.DataType) *scale.Converter {
		GinkgoHelper()
		return MustSucceed(scaler.Converter(key, name, dt))
	}
	reading := func(v float64) []byte { return telem.NewSeriesV(v).Data }
	warning := func() string {
		message, description := scaler.Warning()
		if message == "" {
			return description
		}
		return message + ": " + description
	}
	const (
		wholeWarning = "Scaled values lose their fraction: The Core drops the " +
			"fraction of each scaled value in channel whole (int8). To keep it, use " +
			"a float channel."
		misfitWarning = "Scaled values do not fit: Some scaled values are out of " +
			"the range of channel whole (int8), so the Core writes the closest " +
			"value that fits. Check the scale, or use a float64 channel."
	)

	const (
		none   = ""
		whole  = "Scaled values lose their fraction"
		misfit = "Scaled values do not fit"
	)
	DescribeTable("Convert",
		func(dt telem.DataType, v float64, expected telem.Series, warns string) {
			sample := converter("PT", dt).Convert(reading(v))
			Expect(sample).To(Equal(expected.Data))
			message, _ := scaler.Warning()
			Expect(message).To(Equal(warns))
		},
		Entry("a float64 channel",
			telem.Float64T, 0.75, telem.NewSeriesV(31.25), none),
		Entry("a float32 channel",
			telem.Float32T, 0.75, telem.NewSeriesV[float32](31.25), none),
		Entry("an integer channel",
			telem.Int16T, 0.75, telem.NewSeriesV[int16](31), whole),
		Entry("a value over the range of the channel",
			telem.Int8T, 10.0, telem.NewSeriesV[int8](127), misfit),
		Entry("a value under the range of the channel",
			telem.Uint8T, 0.0, telem.NewSeriesV[uint8](0), misfit),
		Entry("a reading that is not a number, in a float channel",
			telem.Float64T, math.NaN(), telem.NewSeriesV(math.NaN()), none),
		Entry("a reading that is not a number, in an integer channel",
			telem.Int8T, math.NaN(), telem.NewSeriesV[int8](0), misfit),
	)

	It("Should reject a scale that does not exist", func(ctx SpecContext) {
		gone := uuid.New()
		scaler = MustSucceed(svc.NewScaler(ctx, db, []scale.Key{key, gone}))
		Expect(scaler.Converter(gone, "PT", telem.Float64T)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(fmt.Sprintf("scale %s of channel PT does not exist", gone)),
		))
		Expect(warning()).To(BeEmpty())
	})

	It("Should hold no scale as a zero Scaler", func() {
		scaler = new(scale.Scaler)
		scaler.Reset()
		Expect(warning()).To(BeEmpty())
		Expect(scaler.Converter(key, "PT", telem.Float64T)).Error().
			To(MatchError(ContainSubstring("does not exist")))
	})

	It("Should keep the curve that it read when the scale changes", func(
		ctx SpecContext,
	) {
		c := converter("PT", telem.Float64T)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, key, scale.NewSetAction(
				scale.SetPayload{Path: []string{"curve", "slope"}, Value: 1},
			))
		})).To(Succeed())
		Expect(c.Convert(reading(1))).To(Equal(reading(62.5)))
	})

	Describe("Warning", func() {
		It("Should be empty for channels that hold their values", func() {
			converter("PT", telem.Float64T).Convert(reading(1))
			converter("TC", telem.Float32T).Convert(reading(1))
			Expect(warning()).To(BeEmpty())
		})

		It("Should name an integer channel before its first value", func() {
			converter("whole", telem.Int8T)
			Expect(warning()).To(Equal(wholeWarning))
		})

		It("Should tell of a value that does not fit until a reset", func() {
			c := converter("whole", telem.Int8T)
			c.Convert(reading(10))
			c.Convert(reading(0.5))
			Expect(warning()).To(Equal(misfitWarning))
			scaler.Reset()
			Expect(warning()).To(Equal(wholeWarning))
			c.Convert(reading(10))
			Expect(warning()).To(Equal(misfitWarning))
		})

		It("Should name each channel once, in order", func() {
			b, a := converter("b", telem.Int8T), converter("a", telem.Int16T)
			Expect(warning()).To(ContainSubstring(
				"scaled value in channels a (int16), b (int8).",
			))
			for range 2 {
				b.Convert(reading(1e6))
				a.Convert(reading(1e6))
			}
			Expect(warning()).To(ContainSubstring(
				"out of the range of channels a (int16), b (int8), so",
			))
		})
	})

	It("Should convert from several goroutines", func() {
		var wg sync.WaitGroup
		for i := range 4 {
			c := converter(fmt.Sprintf("ch%d", i), telem.Int8T)
			wg.Go(func() {
				defer GinkgoRecover()
				for range 100 {
					Expect(c.Convert(reading(10))).
						To(Equal(telem.NewSeriesV[int8](127).Data))
					scaler.Warning()
				}
			})
		}
		wg.Wait()
		Expect(warning()).To(ContainSubstring(
			"channels ch0 (int8), ch1 (int8), ch2 (int8), ch3 (int8), so",
		))
	})
})
