// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"context"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	device "github.com/synnaxlabs/synnax/pkg/service/labjack/device/versions/v0"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v4"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

func analogChannel(rng float64, negChan *uint16) v4.ReadChannel {
	return v4.ReadChannel{Variant: v4.AnalogReadChannel{
		BaseReadChannel: v4.BaseReadChannel{Key: "ai", Port: "AIN0"},
		Range:           rng,
		NegChan:         negChan,
		Scale:           task.Scale{Variant: task.NoneScale{}},
	}}
}

func thermocoupleChannel(negChan *uint16) v4.ReadChannel {
	return v4.ReadChannel{Variant: v4.ThermocoupleReadChannel{
		BaseReadChannel: v4.BaseReadChannel{Key: "tc", Port: "AIN0"},
		NegChan:         negChan,
	}}
}

func rangeOf(ch v4.ReadChannel) float64 {
	GinkgoHelper()
	analog, ok := ch.Variant.(v4.AnalogReadChannel)
	Expect(ok).To(BeTrue())
	return analog.Range
}

func negChanOf(ch v4.ReadChannel) *uint16 {
	GinkgoHelper()
	switch v := ch.Variant.(type) {
	case v4.AnalogReadChannel:
		return v.NegChan
	case v4.ThermocoupleReadChannel:
		return v.NegChan
	default:
		Fail("channel has no negative channel")
		return nil
	}
}

var _ = Describe("ToModel", func() {
	DescribeTable(
		"Should set each range to the smallest range of the model that covers it",
		func(model device.Model, in, out float64, lossy bool) {
			cfg := v4.ReadConfig{
				Channels: []v4.ReadChannel{analogChannel(in, nil)},
			}
			losses := v4.ToModel(&cfg, model)
			Expect(rangeOf(cfg.Channels[0])).To(Equal(out))
			if lossy {
				Expect(losses).To(ConsistOf(HaveField("Channel", "ai")))
			} else {
				Expect(losses).To(BeEmpty())
			}
		},
		Entry("T7 below the smallest range", device.ModelT7, 0.005, 0.01, false),
		Entry("T7 between ranges", device.ModelT7, 0.5, 1.0, false),
		Entry("T7 between the two widest ranges", device.ModelT7, 9.6, 10.0, false),
		Entry("T7 at the widest range", device.ModelT7, 10.0, 10.0, false),
		Entry("T7 above the widest range", device.ModelT7, 11.0, 10.0, true),
		Entry("T7 at zero", device.ModelT7, 0.0, 10.0, false),
		Entry("T7 at NaN", device.ModelT7, math.NaN(), 10.0, false),
		Entry("T7 at infinity", device.ModelT7, math.Inf(1), 10.0, false),
		Entry("T8 below the smallest range", device.ModelT8, 0.005, 0.018, false),
		Entry("T8 between ranges", device.ModelT8, 0.5, 0.6, false),
		Entry("T8 at a range", device.ModelT8, 9.6, 9.6, false),
		Entry("T8 at the old default", device.ModelT8, 10.0, 11.0, false),
		Entry("T8 at the widest range", device.ModelT8, 11.0, 11.0, false),
		Entry("T8 above the widest range", device.ModelT8, 12.0, 11.0, true),
		Entry("T8 below zero", device.ModelT8, -1.0, 11.0, false),
		Entry("T4, whose ranges are fixed", device.ModelT4, 20.0, 20.0, false),
	)

	DescribeTable(
		"Should keep negative channels only on a T7",
		func(model device.Model, kept bool) {
			cfg := v4.ReadConfig{Channels: []v4.ReadChannel{
				analogChannel(10, new(uint16(1))),
				thermocoupleChannel(new(uint16(1))),
			}}
			Expect(v4.ToModel(&cfg, model)).To(BeEmpty())
			Expect(negChanOf(cfg.Channels[0]) != nil).To(Equal(kept))
			Expect(negChanOf(cfg.Channels[1]) != nil).To(Equal(kept))
		},
		Entry("T7", device.ModelT7, true),
		Entry("T8", device.ModelT8, false),
	)

	It("Should drop each thermocouple channel on a T4", func() {
		cfg := v4.ReadConfig{Channels: []v4.ReadChannel{
			thermocoupleChannel(nil),
			analogChannel(10, new(uint16(1))),
		}}
		Expect(v4.ToModel(&cfg, device.ModelT4)).To(ConsistOf(SatisfyAll(
			HaveField("Channel", "tc"),
			HaveField("Message", ContainSubstring("thermocouple")),
		)))
		Expect(cfg.Channels).To(Equal([]v4.ReadChannel{analogChannel(10, nil)}))
	})
})

var _ = Describe("FitReadConfig", func() {
	configOn := func(dev *device.Key) v4.ReadConfig {
		return v4.ReadConfig{
			Device:   dev,
			Channels: []v4.ReadChannel{analogChannel(12, nil)},
		}
	}

	It("Should fit a config with no device as a T7", func(ctx SpecContext) {
		cfg := configOn(nil)
		losses := MustSucceed(v4.FitReadConfig(ctx, &cfg, func(
			context.Context,
			device.Key,
		) (device.Model, bool, error) {
			Fail("asked for the model of a config with no device")
			return "", false, nil
		}))
		Expect(losses).To(ConsistOf(HaveField("Channel", "ai")))
		Expect(rangeOf(cfg.Channels[0])).To(Equal(10.0))
	})

	It("Should fit a config with a missing device as a T7", func(ctx SpecContext) {
		cfg := configOn(new(legacy.TypedKey(legacyKey)))
		losses := MustSucceed(v4.FitReadConfig(ctx, &cfg, noDevices))
		Expect(losses).To(ConsistOf(HaveField("Channel", "ai")))
		Expect(rangeOf(cfg.Channels[0])).To(Equal(10.0))
	})

	It("Should fit a config to the model of its device", func(ctx SpecContext) {
		key := legacy.TypedKey(legacyKey)
		cfg := configOn(&key)
		var asked device.Key
		losses := MustSucceed(v4.FitReadConfig(ctx, &cfg, func(
			_ context.Context,
			k device.Key,
		) (device.Model, bool, error) {
			asked = k
			return device.ModelT8, true, nil
		}))
		Expect(asked).To(Equal(key))
		Expect(losses).To(ConsistOf(HaveField("Channel", "ai")))
		Expect(rangeOf(cfg.Channels[0])).To(Equal(11.0))
	})

	It("Should return the error of the device models and change nothing", func(
		ctx SpecContext,
	) {
		cfg := configOn(new(legacy.TypedKey(legacyKey)))
		losses, err := v4.FitReadConfig(ctx, &cfg, func(
			context.Context,
			device.Key,
		) (device.Model, bool, error) {
			return "", false, errors.New("cat")
		})
		Expect(err).To(MatchError("cat"))
		Expect(losses).To(BeNil())
		Expect(rangeOf(cfg.Channels[0])).To(Equal(12.0))
	})
})

var _ = Describe("MigrateReadConfig", func() {
	It("Should fail when the context gives no device models", func(ctx SpecContext) {
		Expect(v4.MigrateReadConfig(ctx, v3.ReadConfig{})).Error().
			To(MatchError(ContainSubstring("WithModels")))
	})

	migrate := func(
		ctx context.Context,
		models v4.Models,
		device string,
	) (v4.ReadConfig, error) {
		return v4.MigrateReadConfig(
			v4.WithModels(ctx, models, alamos.Instrumentation{}),
			v3.ReadConfig{
				Device: device,
				Channels: []v3.ReadChannel{{Variant: v3.AnalogReadChannel{
					BaseReadChannel: v3.BaseReadChannel{Key: "ai", Port: "AIN0"},
					Range:           10,
					Scale:           task.Scale{Variant: task.NoneScale{}},
				}}},
			},
		)
	}

	It("Should fit the channels to the model of the device", func(ctx SpecContext) {
		var asked device.Key
		cfg := MustSucceed(migrate(ctx, func(
			_ context.Context,
			key device.Key,
		) (device.Model, bool, error) {
			asked = key
			return device.ModelT8, true, nil
		}, legacyKey))
		Expect(asked).To(Equal(legacy.TypedKey(legacyKey)))
		Expect(rangeOf(cfg.Channels[0])).To(Equal(11.0))
	})

	It("Should migrate a config with a missing device as a T7", func(ctx SpecContext) {
		cfg := MustSucceed(migrate(ctx, noDevices, legacyKey))
		Expect(rangeOf(cfg.Channels[0])).To(Equal(10.0))
	})

	It("Should leave the channels to a later fit when deferred", func(
		ctx SpecContext,
	) {
		cfg := MustSucceed(v4.MigrateReadConfig(
			v4.WithFitDeferred(ctx),
			v3.ReadConfig{Device: legacyKey, Channels: []v3.ReadChannel{
				{Variant: v3.ThermocoupleReadChannel{
					BaseReadChannel: v3.BaseReadChannel{Key: "tc", Port: "AIN0"},
				}},
			}},
		))
		Expect(cfg.Device).To(HaveValue(Equal(legacy.TypedKey(legacyKey))))
		Expect(cfg.Channels).To(HaveLen(1))
	})

	It("Should return the error of the device models", func(ctx SpecContext) {
		Expect(migrate(ctx, func(
			context.Context,
			device.Key,
		) (device.Model, bool, error) {
			return "", false, errors.New("cat")
		}, legacyKey)).Error().To(MatchError("cat"))
	})
})
