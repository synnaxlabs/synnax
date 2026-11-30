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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v4"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Device keys", func() {
	typed := legacy.TypedKey(legacyKey)

	It("Should key each analog input channel by its legacy device",
		func(ctx SpecContext) {
			cfg := MustSucceed(v4.MigrateAnalogReadConfig(ctx, v3.AnalogReadConfig{
				Channels: []v3.AIChannel{
					{Variant: v3.AIVoltageChannel{
						BaseAIChannel: v3.BaseAIChannel{Key: "v", Device: legacyKey},
						CustomScale:   noScale,
					}},
					{Variant: v3.AITempBuiltinChannel{Key: "t", Device: legacyKey}},
				},
			}))
			voltage, ok := cfg.Channels[0].Variant.(v4.AIVoltageChannel)
			Expect(ok).To(BeTrue())
			Expect(voltage.Device).To(HaveValue(Equal(typed)))
			builtin, ok := cfg.Channels[1].Variant.(v4.AITempBuiltinChannel)
			Expect(ok).To(BeTrue())
			Expect(builtin.Device).To(HaveValue(Equal(typed)))
		},
	)

	It("Should key each counter input channel by its legacy device",
		func(ctx SpecContext) {
			cfg := MustSucceed(v4.MigrateCounterReadConfig(ctx, v3.CounterReadConfig{
				Channels: []v3.CIChannel{{Variant: v3.CIEdgeCountChannel{
					BaseCIChannel: v3.BaseCIChannel{Key: "c", Device: legacyKey},
				}}},
			}))
			Expect(cfg.Channels[0].Base().Device).To(HaveValue(Equal(typed)))
		},
	)

	It("Should key a digital read task by its legacy device", func(ctx SpecContext) {
		cfg := MustSucceed(v4.MigrateDigitalReadConfig(ctx, v3.DigitalReadConfig{
			Device: legacyKey,
		}))
		Expect(cfg.Device).To(HaveValue(Equal(typed)))
	})

	It("Should key a write task by its legacy device", func(ctx SpecContext) {
		analog := v3.AnalogWriteConfig{Device: legacyKey}
		digital := v3.DigitalWriteConfig{Device: legacyKey}
		Expect(MustSucceed(v4.MigrateAnalogWriteConfig(ctx, analog)).Device).
			To(HaveValue(Equal(typed)))
		Expect(MustSucceed(v4.MigrateDigitalWriteConfig(ctx, digital)).Device).
			To(HaveValue(Equal(typed)))
	})

	It("Should key the same legacy device the same way each time",
		func(ctx SpecContext) {
			first := MustSucceed(v4.MigrateDigitalReadConfig(ctx, v3.DigitalReadConfig{
				Device: legacyKey,
			}))
			second := MustSucceed(v4.MigrateDigitalReadConfig(ctx, v3.DigitalReadConfig{
				Device: legacyKey,
			}))
			Expect(first.Device).To(Equal(second.Device))
			Expect(first.Device).ToNot(HaveValue(Equal(legacy.TypedKey("other"))))
		},
	)

	It("Should leave a blank legacy device key absent", func(ctx SpecContext) {
		read := MustSucceed(v4.MigrateDigitalReadConfig(ctx, v3.DigitalReadConfig{}))
		Expect(read.Device).To(BeNil())
		cfg := MustSucceed(v4.MigrateAnalogReadConfig(ctx, v3.AnalogReadConfig{
			Channels: []v3.AIChannel{{Variant: v3.AIVoltageChannel{
				BaseAIChannel: v3.BaseAIChannel{Key: "v"},
				CustomScale:   noScale,
			}}},
		}))
		voltage, ok := cfg.Channels[0].Variant.(v4.AIVoltageChannel)
		Expect(ok).To(BeTrue())
		Expect(voltage.Device).To(BeNil())
		Expect(MustSucceed(v4.MigrateAnalogWriteConfig(ctx, v3.AnalogWriteConfig{})).
			Device).To(BeNil())
	})
})
