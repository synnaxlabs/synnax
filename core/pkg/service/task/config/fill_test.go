// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Filler", Ordered, func() {
	const gone channel.Key = 999999
	var (
		db                     *gorp.DB
		channels               *channel.Service
		filler                 config.Filler
		first, second, digital channel.Key
		accepts                = config.AnalogTypes()
		used                   set.Set[channel.Key]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		env := racktestutil.OpenServicesOn(ctx, node.DB, node.Identity.HostKey)
		db = node.DB
		channels = channeltestutil.OpenService(ctx, node, env.Status, env.Group)
		create := func(dt telem.DataType) channel.Key {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: dt,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch.Key()
		}
		first, second = create(telem.Float32T), create(telem.Float32T)
		digital = create(telem.Uint8T)
		filler = MustSucceed(config.NewFiller(
			ctx, node.DB, channels, set.New(0, first, second, digital, gone),
		))
	})
	BeforeEach(func() { used = make(set.Set[channel.Key]) })

	Describe("ChannelTypes", func() {
		It("Should return the type of each channel that exists", func(ctx SpecContext) {
			Expect(config.ChannelTypes(
				ctx, db, channels, set.New(0, first, digital, gone),
			)).To(Equal(map[channel.Key]telem.DataType{
				first: telem.Float32T, digital: telem.Uint8T,
			}))
		})

		It("Should return no types for no channel", func(ctx SpecContext) {
			Expect(config.ChannelTypes(ctx, db, channels, set.New[channel.Key](0))).
				To(BeEmpty())
		})
	})

	Describe("Take", func() {
		It("Should give an entry the channel, and mark it as used", func() {
			var held channel.Key
			Expect(filler.Take(&held, first, accepts, false, used)).To(BeTrue())
			Expect(held).To(Equal(first))
			Expect(used).To(Equal(set.New(first)))
		})

		It("Should keep the channel that an entry holds", func() {
			held := second
			Expect(filler.Take(&held, first, accepts, false, used)).To(BeFalse())
			Expect(held).To(Equal(second))
			Expect(used).To(BeEmpty())
		})

		It("Should give a used channel only to a disabled entry", func() {
			used.Add(first)
			var held channel.Key
			Expect(filler.Take(&held, first, accepts, false, used)).To(BeFalse())
			Expect(held).To(BeZero())
			Expect(filler.Take(&held, first, accepts, true, used)).To(BeTrue())
			Expect(held).To(Equal(first))
		})

		It("Should not mark the channel of a disabled entry as used", func() {
			var held channel.Key
			Expect(filler.Take(&held, first, accepts, true, used)).To(BeTrue())
			Expect(used).To(BeEmpty())
		})

		It("Should give no channel that does not exist or fit", func() {
			var held channel.Key
			for _, key := range []channel.Key{0, gone, digital} {
				Expect(filler.Take(&held, key, accepts, false, used)).To(BeFalse())
			}
			Expect(held).To(BeZero())
			Expect(used).To(BeEmpty())
			Expect(filler.Take(&held, digital, config.DigitalTypes(), false, used)).
				To(BeTrue())
		})
	})

	Describe("TakeOutput", func() {
		It("Should give an output its command and its state", func() {
			var command, state channel.Key
			Expect(filler.TakeOutput(
				&command, &state, first, second, accepts, false, used,
			)).To(BeTrue())
			Expect(
				[]channel.Key{command, state},
			).To(Equal([]channel.Key{first, second}))
		})

		It("Should give a command whose state does not exist", func() {
			var command, state channel.Key
			Expect(filler.TakeOutput(
				&command, &state, first, gone, accepts, false, used,
			)).To(BeTrue())
			Expect([]channel.Key{command, state}).To(Equal([]channel.Key{first, 0}))
		})

		It("Should give no state to an output that holds another command", func() {
			command, state := digital, channel.Key(0)
			Expect(filler.TakeOutput(
				&command, &state, first, second, accepts, false, used,
			)).To(BeFalse())
			Expect([]channel.Key{command, state}).To(Equal([]channel.Key{digital, 0}))
		})
	})
})

var _ = Describe("Mapped", func() {
	stored := map[string]channel.Key{
		"tankPV": 1, "tank_p_v": 2, "motor_r_p_m": 3, "fan_speed": 4, "level": 5,
		"PV_tank": 6, "TTLevel": 7, "S=PV": 8, "flow_rate": 9, "flowRate": 10,
	}
	mapped := config.Mapped(stored, set.New(
		"tankPV", "tank_p_v", "motorRPM", "fanSpeed", "fan_speed", "level", "PV_tank",
		"TT_level", "S=PV", "flow_rate", "valve",
	))

	DescribeTable("Should return the channel of an address",
		func(address string, expected channel.Key) {
			Expect(mapped(address)).To(Equal(expected))
		},
		Entry("under the address", "level", channel.Key(5)),
		Entry("under the address after one save", "PV_tank", channel.Key(6)),
		Entry("under the form after two saves", "TT_level", channel.Key(7)),
		Entry("under its snake case", "motorRPM", channel.Key(3)),
		Entry("whose capitals no save changes", "S=PV", channel.Key(8)),
		Entry("under the address before another key of its form",
			"flow_rate", channel.Key(9)),
		Entry("under an address with capitals, which only one node can have",
			"tankPV", channel.Key(1)),
		Entry("but not under a key that another address can stand for",
			"tank_p_v", channel.Key(0)),
		Entry("but not under a form that another address has",
			"fanSpeed", channel.Key(0)),
		Entry("that the map does not hold", "valve", channel.Key(0)),
	)
})

var _ = Describe("Slot", func() {
	DescribeTable("NameField",
		func(field, expected string) {
			Expect(config.NameField(field)).To(Equal(expected))
		},
		Entry("the channel of an input", "channel", "name"),
		Entry("the command of an output", "cmd_channel", "cmd_channel_name"),
		Entry("the state of an output", "state_channel", "state_channel_name"),
	)

	DescribeTable("EntryType",
		func(stored *telem.DataType, held, expected telem.DataType) {
			Expect(config.EntryType(stored, held)).To(Equal(expected))
		},
		Entry("a stored type", new(telem.Int16T), telem.BooleanT, telem.Int16T),
		Entry("no type and a channel", nil, telem.BooleanT, telem.BooleanT),
		Entry("no type and no channel", nil, telem.DataType(""), telem.Float32T),
	)

	It("Should name an entry by its key in one path and by its position in the others",
		func() {
			Expect(
				config.EntrySlot("a", 2, "cmd_channel", "name"),
			).To(Equal(config.Slot{
				Path:         []string{"channels", "a", "cmd_channel"},
				Position:     []string{"channels", "2", "cmd_channel"},
				NamePosition: []string{"channels", "2", "name"},
			}))
		},
	)

	It("Should put the error of a config that names no device on its field", func() {
		var key *string
		Expect(config.CheckChosen(key, "server")).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("device: choose a server")),
		))
		Expect(config.CheckChosen(new("a"), "server")).To(Succeed())
	})

	It("Should give the raw slot the paths beside its channel", func() {
		s := config.Slot{
			Name:     "pressure",
			Path:     []string{"channels", "a", "channel"},
			Position: []string{"channels", "0", "channel"},
			Channel:  1,
			Disabled: true,
			Entry:    "port 3",
		}
		Expect(s.Raw(2)).To(Equal(config.Slot{
			Path:      []string{"channels", "a", "raw", "channel"},
			Position:  []string{"channels", "0", "raw", "channel"},
			Channel:   2,
			Disabled:  true,
			Entry:     "the raw reading of port 3",
			Exclusive: true,
			RawOf:     true,
		}))
		Expect(s.Path).To(Equal([]string{"channels", "a", "channel"}))
	})

	// input returns the slot of an input that makes a channel of type dt.
	input := func(dt telem.DataType) config.Slot {
		return config.Slot{
			Name:     "pressure",
			DataType: dt,
			Accepts:  config.SwitchTypes(),
			Converts: true,
		}
	}

	key := uuid.New()
	// scaled returns the slot of an input of type dt that uses the scale with key.
	scaled := func(dt telem.DataType) config.Slot {
		slot := input(dt)
		slot.Scale = &key
		return slot
	}

	DescribeTable("Should accept only a float for decimals", func(dt telem.DataType) {
		Expect(input(dt).Input()).To(Equal(config.Slot{
			Name:      "pressure",
			DataType:  dt,
			Accepts:   []telem.DataType{telem.Float32T, telem.Float64T},
			Exclusive: true,
		}))
	},
		Entry("a float32", telem.Float32T),
		Entry("a float64", telem.Float64T),
	)

	DescribeTable("Should keep an input that sends no decimals",
		func(dt telem.DataType) {
			expected := input(dt)
			expected.Exclusive = true
			Expect(input(dt).Input()).To(Equal(expected))
		},
		Entry("an integer", telem.Int16T),
		Entry("a boolean", telem.BooleanT),
		Entry("a text", telem.StringT),
	)

	DescribeTable("Should make the numbers of a scale a float64",
		func(dt telem.DataType) {
			expected := input(telem.Float64T).Input()
			expected.Scale = &key
			Expect(scaled(dt).Input()).To(Equal(expected))
		},
		Entry("an integer", telem.Int16T),
		Entry("a uint8", telem.Uint8T),
		Entry("a float32", telem.Float32T),
	)

	It("Should keep the values of a scaled entry that are no numbers", func() {
		expected := input(telem.StringT).Input()
		expected.Scale = &key
		Expect(scaled(telem.StringT).Input()).To(Equal(expected))
	})

	It("Should accept uint8 only for a digital entry or a uint8 value", func() {
		Expect(config.AnalogTypes()).ToNot(ContainElement(telem.Uint8T))
		Expect(config.DigitalTypes()).To(ContainElement(telem.Uint8T))
		Expect(config.NumberTypes(telem.Uint8T)).To(Equal(config.DigitalTypes()))
		Expect(config.NumberTypes(telem.Int16T)).To(Equal(config.AnalogTypes()))
	})

	It("Should accept boolean and each digital type for a digital output", func() {
		Expect(config.SwitchTypes()).
			To(ConsistOf(append(config.DigitalTypes(), telem.BooleanT)))
		Expect(config.DigitalTypes()).ToNot(ContainElement(telem.BooleanT))
	})

	DescribeTable("Should tell the types that a scale can take",
		func(dt telem.DataType, expected bool) {
			Expect(config.IsNumber(dt)).To(Equal(expected))
		},
		Entry("a float", telem.Float32T, true),
		Entry("a uint8", telem.Uint8T, true),
		Entry("a timestamp", telem.TimestampT, false),
		Entry("a boolean", telem.BooleanT, false),
		Entry("a string", telem.StringT, false),
	)
})
