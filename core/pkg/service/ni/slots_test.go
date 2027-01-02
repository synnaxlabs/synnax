// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni_test

import (
	"context"
	"maps"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Slots", func() {
	var (
		env    *racktestutil.Services
		svc    *ni.Service
		tasks  *tasktestutil.Tasks
		scales *scale.Service
		stand  device.Device
	)
	createDevice := func(
		ctx context.Context,
		resourceName string,
		identifier *string,
	) device.Device {
		GinkgoHelper()
		d := device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "Module " + resourceName,
			ResourceName: resourceName,
			Alias:        resourceName,
			Model:        "USB-6001",
			Identifier:   identifier,
		}
		Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		return d
	}
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: env.DB}))
		svc = MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     env.DB,
			Status: env.Status,
			Scale:  scales,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     env.DB,
			Status: env.Status,
			Rack:   env.Rack,
			Stores: svc.Stores(),
		}))
		stand = createDevice(ctx, "Dev1", new("stand"))
	})

	slots := func(
		ctx SpecContext,
		store config.Store,
		channels ...map[string]any,
	) ([]config.Slot, error) {
		GinkgoHelper()
		for _, ch := range channels {
			if _, ok := ch["device"]; !ok {
				ch["device"] = stand.Key.String()
			}
		}
		key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
			"channels": channels,
		}))
		return store.Slots(ctx, env.DB, key)
	}
	raw := map[string]any{"channel": 0}

	DescribeTable("Should return the channel of an input",
		func(
			ctx SpecContext,
			store func() config.Store,
			ch map[string]any,
			name, entry, unit string,
			dataType telem.DataType,
			decimals, saveRaw bool,
		) {
			ch["key"] = "a"
			if saveRaw {
				ch["raw"] = raw
			}
			found := MustSucceed(slots(ctx, store(), ch))
			switch {
			case decimals:
				Expect(found[0].Accepts).To(Equal(config.FloatTypes()))
			case dataType == telem.Uint8T:
				Expect(found[0].Accepts).To(Equal(config.DigitalTypes()))
			default:
				Expect(found[0].Accepts).To(Equal(config.AnalogTypes()))
			}
			found[0].Accepts = nil
			entry += " of " + stand.Name
			expected := []config.Slot{{
				Default:      name,
				Entry:        entry,
				DataType:     dataType,
				Converts:     !decimals,
				Path:         []string{"channels", "a", "channel"},
				Position:     []string{"channels", "0", "channel"},
				NamePosition: []string{"channels", "0", "name"},
				Exclusive:    true,
				Unit:         unit,
			}}
			if saveRaw {
				expected = append(expected, config.Slot{
					Entry:     "the raw reading of " + entry,
					Path:      []string{"channels", "a", "raw", "channel"},
					Position:  []string{"channels", "0", "raw", "channel"},
					Exclusive: true,
					RawOf:     true,
					Unit:      unit,
				})
			}
			Expect(found).To(Equal(expected))
		},
		Entry("analog", func() config.Store { return svc.AnalogRead },
			map[string]any{"type": "ai_voltage", "port": 3},
			"stand_ai_3", "ai3", "V", telem.Float32T, true, true),
		Entry("built-in temperature", func() config.Store { return svc.AnalogRead },
			map[string]any{"type": "ai_temp_builtin"},
			"stand_ai_temp", "the built-in temperature", "°C", telem.Float32T, true,
			false),
		Entry("counter", func() config.Store { return svc.CounterRead },
			map[string]any{"type": "ci_frequency", "port": 1},
			"stand_ctr_1", "ctr1", "Hz", telem.Float64T, true, true),
		Entry("edge count", func() config.Store { return svc.CounterRead },
			map[string]any{"type": "ci_edge_count", "port": 1},
			"stand_ctr_1", "ctr1", "", telem.Float64T, false, false),
		Entry("digital", func() config.Store { return svc.DigitalRead },
			map[string]any{"port": 1, "line": 2},
			"stand_di_1_2", "port1/line2", "", telem.Uint8T, false, false),
	)

	DescribeTable("Should take only a float for an input with a scale",
		func(
			ctx SpecContext,
			store func() config.Store,
			ch map[string]any,
		) {
			ch["key"] = "a"
			ch["scale"] = MustSucceed(scaletestutil.Create(ctx, env.DB, scales, "V"))
			found := MustSucceed(slots(ctx, store(), ch))
			Expect(found).To(HaveLen(1))
			Expect(found[0].DataType).To(Equal(telem.Float64T))
			Expect(found[0].Accepts).To(Equal(config.FloatTypes()))
			Expect(found[0].Converts).To(BeFalse())
		},
		Entry("analog input", func() config.Store { return svc.AnalogRead },
			map[string]any{"type": "ai_voltage", "port": 3}),
		Entry("counter", func() config.Store { return svc.CounterRead },
			map[string]any{"type": "ci_edge_count", "port": 1}),
	)

	It("Should make float64 channels for an output with a scale, and take any number",
		func(ctx SpecContext) {
			found := MustSucceed(slots(ctx, svc.AnalogWrite, map[string]any{
				"type": "ao_voltage", "key": "a", "port": 0,
				"scale": MustSucceed(scaletestutil.Create(ctx, env.DB, scales, "V")),
			}))
			Expect(found).To(HaveLen(2))
			for _, s := range found {
				Expect(s.DataType).To(Equal(telem.Float64T))
				Expect(s.Accepts).To(Equal(config.AnalogTypes()))
				Expect(s.Misfit).To(Equal(config.MisfitKeep))
			}
		},
	)

	DescribeTable("Should return the command and the state of an output",
		func(
			ctx SpecContext,
			store func() config.Store,
			ch map[string]any,
			port, unit string,
			dataType telem.DataType,
		) {
			ch["key"] = "a"
			named := maps.Clone(ch)
			named["key"] = "b"
			named["cmd_channel_name"] = "heat"
			named["state_channel_name"] = "heat_now"
			found := MustSucceed(slots(ctx, store(), ch, named))
			cmd, state := "stand_"+port+"_cmd", "stand_"+port+"_state"
			Expect(found).To(HaveExactElements(
				SatisfyAll(HaveField("Name", ""), HaveField("Default", cmd)),
				SatisfyAll(HaveField("Name", ""), HaveField("Default", state)),
				SatisfyAll(HaveField("Name", "heat"), HaveField("Default", cmd)),
				SatisfyAll(HaveField("Name", "heat_now"), HaveField("Default", state)),
			))
			Expect(found[0].Path).To(Equal([]string{"channels", "a", "cmd_channel"}))
			Expect(found[1].Path).To(Equal([]string{"channels", "a", "state_channel"}))
			Expect(found[0].NamePosition).
				To(Equal([]string{"channels", "0", "cmd_channel_name"}))
			Expect(found[1].NamePosition).
				To(Equal([]string{"channels", "0", "state_channel_name"}))
			Expect(found).To(HaveEach(HaveField("Exclusive", BeTrue())))
			Expect(found).To(HaveEach(HaveField("Unit", unit)))
			Expect(lo.Map(found, func(s config.Slot, _ int) bool {
				return s.Command
			})).To(Equal([]bool{true, false, true, false}))
			Expect(found[0].DataType).To(Equal(dataType))
			Expect(found[1].DataType).To(Equal(dataType))
			for _, s := range found {
				Expect(s.Converts).To(BeTrue())
				Expect(s.Misfit).To(Equal(config.MisfitKeep))
			}
		},
		Entry("analog", func() config.Store { return svc.AnalogWrite },
			map[string]any{"type": "ao_voltage", "port": 0}, "ao_0", "V",
			telem.Float32T),
		Entry("digital", func() config.Store { return svc.DigitalWrite },
			map[string]any{"port": 1, "line": 2}, "do_1_2", "", telem.Uint8T),
	)

	It("Should accept a boolean channel only for a digital output", func(
		ctx SpecContext,
	) {
		line := map[string]any{"key": "a", "port": 1, "line": 2}
		for _, s := range MustSucceed(slots(ctx, svc.DigitalWrite, line)) {
			Expect(s.Accepts).To(Equal(config.SwitchTypes()))
		}
		analog := map[string]any{"type": "ao_voltage", "key": "a", "port": 0}
		for _, s := range MustSucceed(slots(ctx, svc.AnalogWrite, analog)) {
			Expect(s.Accepts).To(Equal(config.AnalogTypes()))
		}
		Expect(MustSucceed(slots(ctx, svc.DigitalRead, line))[0].Accepts).
			To(Equal(config.DigitalTypes()))
	})

	It("Should return no slot for an output that generates its signal", func(
		ctx SpecContext,
	) {
		Expect(slots(ctx, svc.AnalogWrite, map[string]any{
			"type": "ao_func_gen", "key": "a", "port": 0, "frequency": 10,
		})).To(BeEmpty())
	})

	It("Should give no default name on a device with no identifier", func(
		ctx SpecContext,
	) {
		bare := createDevice(ctx, "Dev2", nil)
		found := MustSucceed(slots(ctx, svc.DigitalRead,
			map[string]any{"key": "a", "name": "door", "device": bare.Key.String()},
			map[string]any{"key": "b", "device": bare.Key.String()},
		))
		Expect(found).To(HaveLen(2))
		Expect(found[0].Name).To(Equal("door"))
		Expect(found[1].Name).To(BeEmpty())
		Expect(found).To(HaveEach(HaveField("Default", BeEmpty())))
		Expect(found[1].Unnamed).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channels.1.device: configure device")),
		))
	})

	It("Should keep the names of the other entries when one has no device", func(
		ctx SpecContext,
	) {
		found := MustSucceed(slots(ctx, svc.DigitalRead,
			map[string]any{"key": "a", "device": nil},
			map[string]any{"key": "b", "device": nil, "name": "door"},
			map[string]any{"key": "c", "device": stand.Key.String(), "line": 3},
		))
		Expect(found).To(HaveLen(3))
		for i, name := range []string{"", "door"} {
			Expect(found[i].Name).To(Equal(name))
			Expect(found[i].NotReady).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"channels."+strconv.Itoa(i)+".device: choose a device",
				)),
			))
		}
		Expect(found[2].Default).To(Equal("stand_di_0_3"))
		Expect(found[2].NotReady).ToNot(HaveOccurred())
	})

	It("Should name a disabled entry when its device is there", func(ctx SpecContext) {
		key := MustSucceed(tasks.Create(ctx, svc.DigitalRead, msgpack.EncodedJSON{
			"channels": []map[string]any{
				{"key": "a", "disabled": true},
				{
					"key": "b", "disabled": true, "device": stand.Key.String(),
					"line": 3,
				},
			},
		}))
		found := MustSucceed(svc.DigitalRead.Slots(ctx, env.DB, key))
		Expect(found).To(HaveExactElements(
			HaveField("Default", BeEmpty()),
			HaveField("Default", "stand_di_0_3"),
		))
		Expect(found).To(HaveEach(HaveField("Disabled", BeTrue())))
	})
})
