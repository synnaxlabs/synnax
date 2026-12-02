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

	It("Should key each digital input channel by the task device",
		func(ctx SpecContext) {
			cfg := MustSucceed(v4.MigrateDigitalReadConfig(ctx, v3.DigitalReadConfig{
				Device:   legacyKey,
				Channels: []v3.DIChannel{{Key: "a"}, {Key: "b"}},
			}))
			Expect(cfg.Channels[0].Device).To(HaveValue(Equal(typed)))
			Expect(cfg.Channels[1].Device).To(HaveValue(Equal(typed)))
		},
	)

	It("Should key each output channel by the task device", func(ctx SpecContext) {
		analog := MustSucceed(v4.MigrateAnalogWriteConfig(ctx, v3.AnalogWriteConfig{
			Device: legacyKey,
			Channels: []v3.AOChannel{{Variant: v3.AOVoltageChannel{
				BaseAOChannel: v3.BaseAOChannel{Key: "ao"},
				CustomScale:   noScale,
			}}},
		}))
		Expect(analog.Channels[0].Base().Device).To(HaveValue(Equal(typed)))
		digital := MustSucceed(v4.MigrateDigitalWriteConfig(ctx, v3.DigitalWriteConfig{
			Device:   legacyKey,
			Channels: []v3.DOChannel{{Key: "do"}},
		}))
		Expect(digital.Channels[0].Device).To(HaveValue(Equal(typed)))
	})

	It("Should keep the persist settings of a write task", func(ctx SpecContext) {
		old := v3.DigitalWriteConfig{Device: legacyKey}
		old.DataSavingDisabled = true
		got := MustSucceed(v4.MigrateDigitalWriteConfig(ctx, old))
		Expect(got.DataSavingDisabled).To(BeTrue())
	})

	It("Should leave a blank legacy device key absent", func(ctx SpecContext) {
		read := MustSucceed(v4.MigrateDigitalReadConfig(ctx, v3.DigitalReadConfig{
			Channels: []v3.DIChannel{{Key: "di"}},
		}))
		Expect(read.Channels[0].Device).To(BeNil())
		cfg := MustSucceed(v4.MigrateAnalogReadConfig(ctx, v3.AnalogReadConfig{
			Channels: []v3.AIChannel{{Variant: v3.AIVoltageChannel{
				BaseAIChannel: v3.BaseAIChannel{Key: "v"},
				CustomScale:   noScale,
			}}},
		}))
		voltage, ok := cfg.Channels[0].Variant.(v4.AIVoltageChannel)
		Expect(ok).To(BeTrue())
		Expect(voltage.Device).To(BeNil())
	})
})
