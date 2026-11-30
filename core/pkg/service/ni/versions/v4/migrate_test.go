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
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v4"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

const legacyKey = "01A2B3C4"

func funcGen(frequency float64) v3.AOChannel {
	return v3.AOChannel{Variant: v3.AOFuncGenChannel{
		BaseAOChannel: v3.BaseAOChannel{Key: "gen"},
		Frequency:     frequency,
	}}
}

var _ = Describe("MigrateAnalogWriteConfig", func() {
	DescribeTable("Should make a function generator frequency positive",
		func(ctx SpecContext, frequency, want float64) {
			got := MustSucceed(v4.MigrateAnalogWriteConfig(ctx, v3.AnalogWriteConfig{
				Channels: []v3.AOChannel{funcGen(frequency)},
			}))
			ch, ok := got.Channels[0].Variant.(v4.AOFuncGenChannel)
			Expect(ok).To(BeTrue())
			Expect(ch.Frequency).To(Equal(want))
		},
		Entry("missing", 0.0, 1.0),
		Entry("negative", -20.0, 1.0),
		Entry("NaN", math.NaN(), 1.0),
		Entry("infinite", math.Inf(1), 1.0),
		Entry("positive", 12.5, 12.5),
	)

	It("Should keep a commanded output", func(ctx SpecContext) {
		got := MustSucceed(v4.MigrateAnalogWriteConfig(ctx, v3.AnalogWriteConfig{
			Channels: []v3.AOChannel{{Variant: v3.AOVoltageChannel{
				BaseAOChannel: v3.BaseAOChannel{Key: "ao", Port: 2},
			}}},
		}))
		var want v4.AOVoltageChannel
		want.Key, want.Port = "ao", 2
		want.Range = spatial.ClosedBounds{Lower: 0, Upper: 1}
		Expect(got.Channels[0].Variant).To(Equal(v4.AOChannelVariant(want)))
	})

	It("Should keep the command and state channels of an output", func(ctx SpecContext) {
		got := MustSucceed(v4.MigrateAnalogWriteConfig(ctx, v3.AnalogWriteConfig{
			Channels: []v3.AOChannel{{Variant: v3.AOCurrentChannel{
				BaseAOChannel: v3.BaseAOChannel{Key: "ao"},
				CommandedAOChannel: v3.CommandedAOChannel{
					CmdChannel:       12,
					StateChannel:     13,
					CmdChannelName:   "ao_cmd",
					StateChannelName: "ao_state",
				},
			}}},
		}))
		ch, ok := got.Channels[0].Variant.(v4.AOCurrentChannel)
		Expect(ok).To(BeTrue())
		Expect(ch.CommandedChannel).To(Equal(v4.CommandedChannel{
			Command:          new(channel.Key(12)),
			State:            new(channel.Key(13)),
			CmdChannelName:   "ao_cmd",
			StateChannelName: "ao_state",
		}))
	})

	It("Should leave out a zero command or state channel", func(ctx SpecContext) {
		got := MustSucceed(v4.MigrateAnalogWriteConfig(ctx, v3.AnalogWriteConfig{
			Channels: []v3.AOChannel{{Variant: v3.AOVoltageChannel{
				BaseAOChannel: v3.BaseAOChannel{Key: "ao"},
			}}},
		}))
		ch, ok := got.Channels[0].Variant.(v4.AOVoltageChannel)
		Expect(ok).To(BeTrue())
		Expect(ch.Command).To(BeNil())
		Expect(ch.State).To(BeNil())
	})
})

var _ = Describe("AnalogWriteMigration", func() {
	It("Should make a stored frequency positive and log the change",
		func(ctx SpecContext) {
			stored := v3.AnalogWriteConfig{
				Key:      uuid.New(),
				Device:   legacyKey,
				Channels: []v3.AOChannel{funcGen(0), funcGen(5)},
			}
			db := DeferClose(gorp.Wrap(memkv.New()))
			MustSucceed(gorp.OpenTable(
				ctx,
				gorp.TableConfig[uuid.UUID, v3.AnalogWriteConfig]{DB: db},
			))
			Expect(gorp.NewCreate[uuid.UUID, v3.AnalogWriteConfig]().
				Entry(&stored).Exec(ctx, db)).To(Succeed())
			core, logs := observer.New(zapcore.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
				DB:              db,
				Namespace:       "ni_analog_write_config",
				Migrations:      []gorp.Migration{v4.AnalogWriteMigration},
			})).To(Succeed())
			var got v4.AnalogWriteConfig
			Expect(gorp.NewRetrieve[uuid.UUID, v4.AnalogWriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, v4.AnalogWriteConfig](stored.Key)).
				Entry(&got).Exec(ctx, db)).To(Succeed())
			first, ok := got.Channels[0].Variant.(v4.AOFuncGenChannel)
			Expect(ok).To(BeTrue())
			Expect(first.Frequency).To(Equal(1.0))
			second, ok := got.Channels[1].Variant.(v4.AOFuncGenChannel)
			Expect(ok).To(BeTrue())
			Expect(second.Frequency).To(Equal(5.0))
			entries := logs.FilterMessage("narrowed an NI channel field").All()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].ContextMap()).To(HaveKeyWithValue("field", "Frequency"))
			Expect(entries[0].ContextMap()).To(HaveKeyWithValue("new", 1.0))
		},
	)
})

var _ = Describe("MigrateCounterReadConfig", func() {
	It("Should keep every counter channel", func(ctx SpecContext) {
		got := MustSucceed(v4.MigrateCounterReadConfig(ctx, v3.CounterReadConfig{
			Channels: []v3.CIChannel{{Variant: v3.CIFrequencyChannel{
				BaseCIChannel: v3.BaseCIChannel{Key: "ctr", Port: 1},
				Divisor:       8,
			}}},
		}))
		Expect(got.Channels).To(HaveLen(1))
		ch, ok := got.Channels[0].Variant.(v4.CIFrequencyChannel)
		Expect(ok).To(BeTrue())
		Expect(ch.Key).To(Equal("ctr"))
		Expect(ch.Port).To(BeEquivalentTo(1))
		Expect(ch.Divisor).To(Equal(uint32(8)))
	})
})

var _ = Describe("MigrateCIChannel", func() {
	measTimeOf := func(ctx SpecContext, old v3.CIChannel) telem.TimeSpan {
		GinkgoHelper()
		switch ch := MustSucceed(v4.MigrateCIChannel(ctx, old)).Variant.(type) {
		case v4.CIFrequencyChannel:
			return ch.MeasTime
		case v4.CIPeriodChannel:
			return ch.MeasTime
		}
		Fail("channel has no measurement time")
		return 0
	}

	DescribeTable("Should store a frequency measurement time in seconds as a span",
		func(ctx SpecContext, seconds float64, expected telem.TimeSpan) {
			Expect(measTimeOf(ctx, v3.CIChannel{Variant: v3.CIFrequencyChannel{
				MeasTime: seconds,
			}})).To(Equal(expected))
		},
		Entry("the default", 0.000006, 6*telem.Microsecond),
		Entry("a millisecond", 0.001, telem.Millisecond),
		Entry("a fraction", 1.5, 1500*telem.Millisecond),
		Entry("below a nanosecond", 1e-10, telem.Nanosecond),
		Entry("zero", 0.0, 6*telem.Microsecond),
		Entry("negative", -1.0, 6*telem.Microsecond),
		Entry("NaN", math.NaN(), 6*telem.Microsecond),
		Entry("infinite", math.Inf(1), telem.TimeSpan(1<<53-1)),
	)

	DescribeTable("Should store a period measurement time in seconds as a span",
		func(ctx SpecContext, seconds float64, expected telem.TimeSpan) {
			Expect(measTimeOf(ctx, v3.CIChannel{Variant: v3.CIPeriodChannel{
				MeasTime: seconds,
			}})).To(Equal(expected))
		},
		Entry("the default", 0.001, telem.Millisecond),
		Entry("a microsecond", 0.000001, telem.Microsecond),
		Entry("zero", 0.0, telem.Millisecond),
		Entry("NaN", math.NaN(), telem.Millisecond),
	)
})

var _ = Describe("CounterReadMigration", func() {
	It("Should store each measurement time that v0.62 stored as a span",
		func(ctx SpecContext) {
			got, fields := runStored[v3.CounterReadConfig, v4.CounterReadConfig](
				ctx,
				"ni_counter_read_config",
				v4.CounterReadMigration,
				v3.CounterReadConfig{
					Key: uuid.New(),
					Channels: []v3.CIChannel{
						{Variant: v3.CIFrequencyChannel{
							BaseCIChannel: v3.BaseCIChannel{
								Key:    "freq",
								Device: legacyKey,
							},
							CustomScale: noScale,
							MeasTime:    0.002,
						}},
						{Variant: v3.CIPeriodChannel{
							BaseCIChannel: v3.BaseCIChannel{
								Key:    "period",
								Device: legacyKey,
							},
							CustomScale: noScale,
							MeasTime:    0.0005,
						}},
					},
				},
			)
			Expect(fields).To(BeEmpty())
			Expect(got.Channels).To(HaveLen(2))
			freq, ok := got.Channels[0].Variant.(v4.CIFrequencyChannel)
			Expect(ok).To(BeTrue())
			Expect(freq.MeasTime).To(Equal(2 * telem.Millisecond))
			period, ok := got.Channels[1].Variant.(v4.CIPeriodChannel)
			Expect(ok).To(BeTrue())
			Expect(period.MeasTime).To(Equal(500 * telem.Microsecond))
		},
	)
})

var _ = Describe("MigrateDIChannel", func() {
	DescribeTable("Should clamp the port and disable the channel",
		func(ctx SpecContext, port uint32, want uint16, disabled bool) {
			got := MustSucceed(v4.MigrateDIChannel(
				ctx,
				v3.DIChannel{Key: "a", Port: port, Line: 7},
			))
			Expect(got.Port).To(Equal(want))
			Expect(got.Line).To(Equal(uint8(7)))
			Expect(got.Disabled).To(Equal(disabled))
		},
		Entry("in range", uint32(2), uint16(2), false),
		Entry("at the maximum", uint32(math.MaxUint16), uint16(math.MaxUint16), false),
		Entry("above uint16", uint32(70000), uint16(math.MaxUint16), true),
	)
})

var _ = Describe("MigrateDOChannel", func() {
	It("Should clamp a port above uint16 and disable the channel",
		func(ctx SpecContext) {
			got := MustSucceed(v4.MigrateDOChannel(
				ctx,
				v3.DOChannel{Key: "a", Port: 65536, Line: 2},
			))
			Expect(got.Port).To(Equal(uint16(math.MaxUint16)))
			Expect(got.Line).To(Equal(uint8(2)))
			Expect(got.Disabled).To(BeTrue())
		},
	)

	It("Should keep the command channel and leave out a zero state channel",
		func(ctx SpecContext) {
			got := MustSucceed(v4.MigrateDOChannel(ctx, v3.DOChannel{
				Key:            "a",
				CmdChannel:     7,
				CmdChannelName: "do_cmd",
			}))
			Expect(got.CommandedChannel).To(Equal(v4.CommandedChannel{
				Command:        new(channel.Key(7)),
				CmdChannelName: "do_cmd",
			}))
		},
	)
})

var _ = Describe("MigrateBaseAIChannel", func() {
	DescribeTable("Should clamp the port and disable the channel",
		func(ctx SpecContext, port uint32, want uint16, disabled bool) {
			got := MustSucceed(
				v4.MigrateBaseAIChannel(ctx, v3.BaseAIChannel{Port: port}),
			)
			Expect(got.Port).To(Equal(want))
			Expect(got.Disabled).To(Equal(disabled))
		},
		Entry("in range", uint32(7), uint16(7), false),
		Entry("above uint16", uint32(math.MaxUint32), uint16(math.MaxUint16), true),
	)
})

var _ = Describe("MigrateBaseAOChannel", func() {
	It("Should clamp a port above uint16 and disable the channel",
		func(ctx SpecContext) {
			got := MustSucceed(
				v4.MigrateBaseAOChannel(ctx, v3.BaseAOChannel{Port: 70000}),
			)
			Expect(got.Port).To(Equal(uint16(math.MaxUint16)))
			Expect(got.Disabled).To(BeTrue())
		},
	)
})

var _ = Describe("MigrateBaseCIChannel", func() {
	It("Should clamp a port above uint16 and disable the channel",
		func(ctx SpecContext) {
			got := MustSucceed(
				v4.MigrateBaseCIChannel(ctx, v3.BaseCIChannel{Port: 70000}),
			)
			Expect(got.Port).To(Equal(uint16(math.MaxUint16)))
			Expect(got.Disabled).To(BeTrue())
		},
	)
})

var _ = Describe("MigrateCJC", func() {
	It("Should clamp a channel port above uint16", func(ctx SpecContext) {
		got := MustSucceed(
			v4.MigrateCJC(ctx, v3.CJC{Variant: v3.ChanCJC{Port: 65536}}),
		)
		Expect(got.Variant).To(Equal(v4.CJCVariant(v4.ChanCJC{Port: math.MaxUint16})))
	})

	It("Should keep a constant source", func(ctx SpecContext) {
		got := MustSucceed(
			v4.MigrateCJC(ctx, v3.CJC{Variant: v3.ConstValCJC{Val: 25}}),
		)
		Expect(got.Variant).To(Equal(v4.CJCVariant(v4.ConstValCJC{Val: 25})))
	})
})

var _ = Describe("MigrateTerminal", func() {
	DescribeTable("Should keep the terminal configuration",
		func(ctx SpecContext, config v3.TerminalConfig) {
			got := MustSucceed(
				v4.MigrateTerminal(ctx, v3.Terminal{TerminalConfig: config}),
			)
			Expect(string(got.TerminalConfig)).To(Equal(string(config)))
		},
		Entry("default", v3.TerminalConfigCfgDefault),
		Entry("RSE", v3.TerminalConfigRse),
		Entry("NRSE", v3.TerminalConfigNrse),
		Entry("Diff", v3.TerminalConfigDiff),
		Entry("PseudoDiff", v3.TerminalConfigPseudoDiff),
	)
})

var _ = Describe("MigrateAnalogReadConfig", func() {
	It("Should disable a thermocouple whose cold-junction port clamps",
		func(ctx SpecContext) {
			got := MustSucceed(v4.MigrateAnalogReadConfig(ctx, v3.AnalogReadConfig{
				Channels: []v3.AIChannel{
					{Variant: v3.AIThermocoupleChannel{
						BaseAIChannel: v3.BaseAIChannel{Key: "tc", Port: 1},
						CJC:           v3.CJC{Variant: v3.ChanCJC{Port: 65536}},
					}},
					{Variant: v3.AIVoltageChannel{
						BaseAIChannel: v3.BaseAIChannel{Key: "v", Port: 2},
					}},
				},
			}))
			tc, ok := got.Channels[0].Variant.(v4.AIThermocoupleChannel)
			Expect(ok).To(BeTrue())
			Expect(tc.Disabled).To(BeTrue())
			Expect(tc.Port).To(Equal(uint16(1)))
			Expect(tc.CJC.Variant).
				To(Equal(v4.CJCVariant(v4.ChanCJC{Port: math.MaxUint16})))
			v, ok := got.Channels[1].Variant.(v4.AIVoltageChannel)
			Expect(ok).To(BeTrue())
			Expect(v.Disabled).To(BeFalse())
		},
	)
})

func runStored[I, O gorp.Entry[uuid.UUID]](
	ctx SpecContext,
	namespace string,
	migration gorp.Migration,
	old I,
) (O, []any) {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(memkv.New()))
	MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, I]{DB: db}))
	Expect(gorp.NewCreate[uuid.UUID, I]().Entry(&old).Exec(ctx, db)).To(Succeed())
	core, logs := observer.New(zapcore.WarnLevel)
	logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(core),
	}))
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
		DB:              db,
		Namespace:       namespace,
		Migrations:      []gorp.Migration{migration},
	})).To(Succeed())
	var got O
	Expect(gorp.NewRetrieve[uuid.UUID, O]().
		Where(gorp.MatchKeys[uuid.UUID, O](old.GorpKey())).
		Entry(&got).Exec(ctx, db)).To(Succeed())
	entries := logs.FilterMessage("narrowed an NI channel field").All()
	fields := make([]any, 0, len(entries))
	for _, e := range entries {
		fields = append(fields, e.ContextMap()["field"])
	}
	return got, fields
}

var noScale = v3.CustomScale{CustomScale: v3.Scale{Variant: v3.NoneScale{}}}

var _ = Describe("AnalogReadMigration", func() {
	It("Should clamp stored ports, disable their channels, and log each change",
		func(ctx SpecContext) {
			got, fields := runStored[v3.AnalogReadConfig, v4.AnalogReadConfig](
				ctx,
				"ni_analog_read_config",
				v4.AnalogReadMigration,
				v3.AnalogReadConfig{
					Key: uuid.New(),
					Channels: []v3.AIChannel{
						{Variant: v3.AIThermocoupleChannel{
							BaseAIChannel: v3.BaseAIChannel{
								Key:    "tc",
								Port:   1,
								Device: legacyKey,
							},
							CJC: v3.CJC{Variant: v3.ChanCJC{Port: 65536}},
						}},
						{Variant: v3.AIVoltageChannel{
							BaseAIChannel: v3.BaseAIChannel{
								Key:    "v",
								Port:   70000,
								Device: legacyKey,
							},
							CustomScale: noScale,
						}},
					},
				},
			)
			tc, ok := got.Channels[0].Variant.(v4.AIThermocoupleChannel)
			Expect(ok).To(BeTrue())
			Expect(tc.Disabled).To(BeTrue())
			Expect(tc.CJC.Variant).
				To(Equal(v4.CJCVariant(v4.ChanCJC{Port: math.MaxUint16})))
			v, ok := got.Channels[1].Variant.(v4.AIVoltageChannel)
			Expect(ok).To(BeTrue())
			Expect(v.Port).To(Equal(uint16(math.MaxUint16)))
			Expect(v.Disabled).To(BeTrue())
			Expect(fields).To(ConsistOf("CJC.Port", "Disabled", "Port", "Disabled"))
		},
	)
})

var _ = Describe("MigrateDigitalReadConfig", func() {
	It("Should clamp each channel port and disable its channel", func(ctx SpecContext) {
		got := MustSucceed(v4.MigrateDigitalReadConfig(ctx, v3.DigitalReadConfig{
			Channels: []v3.DIChannel{
				{Key: "ok", Port: 1, Line: 2},
				{Key: "bad", Port: 70000, Line: 3},
			},
		}))
		Expect(got.Channels).To(Equal([]v4.DIChannel{
			{Key: "ok", Port: 1, Line: 2},
			{Key: "bad", Port: math.MaxUint16, Line: 3, Disabled: true},
		}))
	})
})

var _ = Describe("MigrateDigitalWriteConfig", func() {
	It("Should clamp each channel port and disable its channel", func(ctx SpecContext) {
		got := MustSucceed(v4.MigrateDigitalWriteConfig(ctx, v3.DigitalWriteConfig{
			Channels: []v3.DOChannel{
				{Key: "ok", Port: 1, Line: 2},
				{Key: "bad", Port: 70000, Line: 3},
			},
		}))
		Expect(got.Channels).To(Equal([]v4.DOChannel{
			{Key: "ok", Port: 1, Line: 2},
			{Key: "bad", Port: math.MaxUint16, Line: 3, Disabled: true},
		}))
	})
})

type storedPort struct {
	port     uint16
	disabled bool
	fields   []any
}

var _ = Describe("Stored migrations", func() {
	DescribeTable("Should clamp a stored port and log each change",
		func(ctx SpecContext, run func(SpecContext) storedPort) {
			got := run(ctx)
			Expect(got.port).To(Equal(uint16(math.MaxUint16)))
			Expect(got.disabled).To(BeTrue())
			Expect(got.fields).To(ConsistOf("Port", "Disabled"))
		},
		Entry("counter read", func(ctx SpecContext) storedPort {
			got, fields := runStored[v3.CounterReadConfig, v4.CounterReadConfig](
				ctx,
				"ni_counter_read_config",
				v4.CounterReadMigration,
				v3.CounterReadConfig{
					Key: uuid.New(),
					Channels: []v3.CIChannel{{Variant: v3.CIFrequencyChannel{
						BaseCIChannel: v3.BaseCIChannel{
							Key:    "ctr",
							Port:   70000,
							Device: legacyKey,
						},
						CustomScale: noScale,
						Divisor:     4,
					}}},
				},
			)
			base := got.Channels[0].Base()
			return storedPort{base.Port, base.Disabled, fields}
		}),
		Entry("analog write", func(ctx SpecContext) storedPort {
			old := v3.AnalogWriteConfig{
				Key:    uuid.New(),
				Device: legacyKey,
				Channels: []v3.AOChannel{{Variant: v3.AOVoltageChannel{
					BaseAOChannel: v3.BaseAOChannel{Key: "ao", Port: 70000},
					CustomScale:   noScale,
				}}},
			}
			got, fields := runStored[v3.AnalogWriteConfig, v4.AnalogWriteConfig](
				ctx,
				"ni_analog_write_config",
				v4.AnalogWriteMigration,
				old,
			)
			base := got.Channels[0].Base()
			return storedPort{base.Port, base.Disabled, fields}
		}),
		Entry("digital read", func(ctx SpecContext) storedPort {
			got, fields := runStored[v3.DigitalReadConfig, v4.DigitalReadConfig](
				ctx,
				"ni_digital_read_config",
				v4.DigitalReadMigration,
				v3.DigitalReadConfig{
					Key:      uuid.New(),
					Device:   legacyKey,
					Channels: []v3.DIChannel{{Key: "di", Port: 70000, Line: 4}},
				},
			)
			ch := got.Channels[0]
			return storedPort{ch.Port, ch.Disabled, fields}
		}),
		Entry("digital write", func(ctx SpecContext) storedPort {
			old := v3.DigitalWriteConfig{
				Key:      uuid.New(),
				Device:   legacyKey,
				Channels: []v3.DOChannel{{Key: "do", Port: 65536, Line: 3}},
			}
			got, fields := runStored[v3.DigitalWriteConfig, v4.DigitalWriteConfig](
				ctx,
				"ni_digital_write_config",
				v4.DigitalWriteMigration,
				old,
			)
			ch := got.Channels[0]
			return storedPort{ch.Port, ch.Disabled, fields}
		}),
	)
})

var _ = Describe("MigrateMinMaxVal", func() {
	DescribeTable("Should lift the minimum and maximum into a range",
		func(ctx SpecContext, minVal, maxVal float64, want spatial.ClosedBounds) {
			got := MustSucceed(v4.MigrateMinMaxVal(
				ctx,
				v3.MinMaxVal{MinVal: minVal, MaxVal: maxVal},
			))
			Expect(got.Range).To(Equal(want))
		},
		Entry("keeping a range in order", -2.0, 2.0,
			spatial.ClosedBounds{Lower: -2, Upper: 2}),
		Entry("swapping a reversed range", 5.0, -5.0,
			spatial.ClosedBounds{Lower: -5, Upper: 5}),
		Entry("leaving an equal range zero", 3.0, 3.0, spatial.ClosedBounds{}),
	)
})

var _ = Describe("Range defaults", func() {
	It("Should give an equal analog input range the default of its type",
		func(ctx SpecContext) {
			cfg := MustSucceed(v4.MigrateAnalogReadConfig(ctx, v3.AnalogReadConfig{
				Channels: []v3.AIChannel{
					{Variant: v3.AITempBuiltinChannel{Key: "temp"}},
					{Variant: v3.AIVoltageChannel{
						MinMaxVal:   v3.MinMaxVal{MinVal: 3, MaxVal: 3},
						CustomScale: noScale,
					}},
				},
			}))
			Expect(cfg.Channels[1].Variant).To(HaveField(
				"MinMaxVal.Range",
				spatial.ClosedBounds{Lower: 0, Upper: 1},
			))
		},
	)

	It("Should give an equal counter input range the default of its type",
		func(ctx SpecContext) {
			cfg := MustSucceed(v4.MigrateCounterReadConfig(ctx, v3.CounterReadConfig{
				Channels: []v3.CIChannel{{Variant: v3.CIFrequencyChannel{
					MinMaxVal:   v3.MinMaxVal{MinVal: 50, MaxVal: 50},
					CustomScale: noScale,
				}}},
			}))
			Expect(cfg.Channels[0].Variant).To(HaveField(
				"MinMaxVal.Range",
				spatial.ClosedBounds{Lower: 2, Upper: 100},
			))
		},
	)

	It("Should keep a counter input with no variant", func(ctx SpecContext) {
		cfg := MustSucceed(v4.MigrateCounterReadConfig(ctx, v3.CounterReadConfig{
			Channels: []v3.CIChannel{{}},
		}))
		Expect(cfg.Channels[0].Variant).To(BeNil())
	})

	It("Should swap a reversed analog output range", func(ctx SpecContext) {
		cfg := MustSucceed(v4.MigrateAnalogWriteConfig(ctx, v3.AnalogWriteConfig{
			Channels: []v3.AOChannel{{Variant: v3.AOVoltageChannel{
				MinMaxVal:   v3.MinMaxVal{MinVal: 10, MaxVal: -10},
				CustomScale: noScale,
			}}},
		}))
		Expect(cfg.Channels[0].Variant).To(HaveField(
			"MinMaxVal.Range",
			spatial.ClosedBounds{Lower: -10, Upper: 10},
		))
	})
})

var _ = Describe("Range logs", func() {
	DescribeTable("Should log a stored range that the migration changes",
		func(ctx SpecContext, minVal, maxVal float64, logged bool) {
			_, fields := runStored[v3.AnalogWriteConfig, v4.AnalogWriteConfig](
				ctx,
				"ni_analog_write_config",
				v4.AnalogWriteMigration,
				v3.AnalogWriteConfig{
					Key: uuid.New(),
					Channels: []v3.AOChannel{{Variant: v3.AOVoltageChannel{
						BaseAOChannel: v3.BaseAOChannel{Key: "ao"},
						MinMaxVal:     v3.MinMaxVal{MinVal: minVal, MaxVal: maxVal},
						CustomScale:   noScale,
					}}},
				},
			)
			if logged {
				Expect(fields).To(ContainElement("Range"))
			} else {
				Expect(fields).ToNot(ContainElement("Range"))
			}
		},
		Entry("a reversed range", 10.0, -10.0, true),
		Entry("an equal range", 10.0, 10.0, true),
		Entry("a range in order", -10.0, 10.0, false),
	)
})
