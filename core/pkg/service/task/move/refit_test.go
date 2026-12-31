// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package move_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	bits12  = "coarser readings (12-bit)"
	lowAIN5 = "AIN5 of a T4 reads 0 to 2.5 V"
)

func run(ctx SpecContext, keys ...task.Key) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		w := statuses.NewWriter(tx)
		for _, key := range keys {
			if err := w.Set(ctx, &task.Status{
				Owner:   new(task.ResourceID(key)),
				Variant: status.VariantSuccess,
				Message: "Running",
				Time:    telem.Now(),
				Details: task.StatusDetails{Running: true},
			}); err != nil {
				return err
			}
		}
		return nil
	})).To(Succeed())
}

// tare stores a tare of each of channels on the task with key.
func tare(ctx SpecContext, key task.Key, channels ...channel.Key) {
	GinkgoHelper()
	tares := lo.Map(channels, func(ch channel.Key, _ int) task.Tare {
		return task.Tare{Channel: ch, Offset: 1, Input: "input", Time: telem.Now()}
	})
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return tasks.NewWriter(tx).Tare(ctx, key, tares, nil)
	})).To(Succeed())
}

var _ = Describe("Refit", func() {
	var (
		dev, t4 resource.ID
		keys    channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		dev, _ = createLabJack(ctx)
		t4, _ = createLabJackModel(ctx, "t4")
		keys = createChannels(ctx, 6)
	})
	refit := func(ctx SpecContext, r move.Refit) (res move.Refitted, err error) {
		r.Device, r.Replacement = dev, t4
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			res, err = svc.NewWriter(tx, nil).Refit(ctx, r)
			return err
		})
		return res, err
	}
	// disabled returns the keys of the entries of the task that are off.
	disabled := func(ctx SpecContext, key task.Key) set.Set[string] {
		GinkgoHelper()
		off := make(set.Set[string])
		store := MustBeOK(configs.Store(retrieve(ctx, key).Type))
		for _, p := range MustSucceed(store.Points(ctx, db, key)) {
			if p.Disabled {
				off.Add(p.Entry)
			}
		}
		return off
	}
	spot := func(address string) move.Spot {
		return move.Spot{Device: dev, Address: address}
	}

	It("Should change no task when every entry fits, and say what they lose", func(
		ctx SpecContext,
	) {
		key := readOn(ctx, dev,
			input("a", "AIN0", keys[0], fields{"range": 10}),
			input("b", "AIN1", keys[1], fields{"range": 1}),
		)
		before := retrieve(ctx, key)
		Expect(refit(ctx, move.Refit{})).To(Equal(move.Refitted{
			Adjusted: []move.Adjusted{{Channels: keys[:2], Note: bits12}},
		}))
		Expect(retrieve(ctx, key)).To(Equal(before))
	})

	It("Should leave a disabled entry and the tasks of other devices alone", func(
		ctx SpecContext,
	) {
		readOn(ctx, dev, input("a", "AIN12", keys[0], fields{"disabled": true}))
		other, _ := createLabJack(ctx)
		readOn(ctx, other, input("b", "AIN12", keys[1]))
		Expect(refit(ctx, move.Refit{})).To(BeZero())
	})

	It("Should leave an entry that has no channel yet alone", func(ctx SpecContext) {
		key := readOn(ctx, dev,
			input("a", "AIN0", keys[0], fields{"range": 1}),
			input("b", "AIN12", 0),
		)
		before := retrieve(ctx, key)
		res := MustSucceed(refit(ctx, move.Refit{}))
		Expect(res.Unfit).To(BeEmpty())
		Expect(res.AllOff).To(BeEmpty())
		Expect(retrieve(ctx, key)).To(Equal(before))
	})

	It("Should name every channel that does not fit and change nothing", func(
		ctx SpecContext,
	) {
		key := readOn(ctx, dev,
			input("a", "AIN0", keys[0]),
			input("b", "AIN5", keys[1], fields{"range": 10}),
			input("c", "AIN12", keys[2]),
		)
		before := retrieve(ctx, key)
		Expect(refit(ctx, move.Refit{})).Error().To(SatisfyAll(
			refusal("changes", "these channels do not fit the replacement"),
			MatchError(ContainSubstring(
				nameOf(ctx, channel.ResourceID(keys[1]))+" ("+lowAIN5+")",
			)),
			MatchError(ContainSubstring(
				nameOf(ctx, channel.ResourceID(keys[2]))+" (a T4 has no port AIN12)",
			)),
			Not(MatchError(ContainSubstring(
				nameOf(ctx, channel.ResourceID(keys[0])),
			))),
		))
		Expect(retrieve(ctx, key)).To(Equal(before))
	})

	It("Should switch off each channel that does not fit in a dry run", func(
		ctx SpecContext,
	) {
		key := readOn(ctx, dev,
			input("a", "AIN0", keys[0]),
			input("b", "AIN5", keys[1], fields{"range": 10}),
			input("c", "AIN12", keys[2]),
			fields{
				"key": "d", "type": "thermocouple", "port": "AIN3", "channel": keys[3],
			},
		)
		res := MustSucceed(refit(ctx, move.Refit{DryRun: true}))
		Expect(res.Unfit).To(Equal([]move.Unfit{
			{
				Channels: channel.Keys{keys[1]}, Address: "AIN5", Task: key,
				Reason: lowAIN5,
			},
			{
				Channels: channel.Keys{keys[2]}, Address: "AIN12", Task: key,
				Reason: "a T4 has no port AIN12",
			},
			{
				Channels: channel.Keys{keys[3]}, Address: "AIN3", Task: key,
				Reason: "a T4 reads no thermocouples", NoAddress: true,
			},
		}))
		Expect(res.Moved).To(BeEmpty())
		Expect(disabled(ctx, key)).To(Equal(set.New("b", "c", "d")))
	})

	It("Should move a channel, keep it on its device, and switch another off", func(
		ctx SpecContext,
	) {
		key := readOn(ctx, dev,
			input("a", "AIN0", keys[0]),
			input("b", "AIN12", keys[1]),
			input("c", "AIN13", keys[2]),
		)
		res := MustSucceed(refit(ctx, move.Refit{
			Changes: []move.Change{{Channel: keys[1], To: "AIN2"}},
			Disable: channel.Keys{keys[2]},
		}))
		Expect(res.Unfit).To(HaveLen(2))
		Expect(res.Moved).To(HaveExactElements(SatisfyAll(
			HaveField("Channels", channel.Keys{keys[1]}),
			HaveField("From.Address", "AIN12"),
			HaveField("To.Spot", spot("AIN2")),
			HaveField("To.Task", key),
		)))
		Expect(res.Adjusted).To(HaveExactElements(SatisfyAll(
			HaveField("Note", bits12),
			HaveField("Channels", ConsistOf(keys[0], keys[1])),
		)))
		Expect(at(ctx, key, keys[1])).To(Equal([]move.Spot{spot("AIN2")}))
		Expect(disabled(ctx, key)).To(Equal(set.New("c")))
	})

	It("Should name the channels whose tare ends", func(ctx SpecContext) {
		key := readOn(ctx, dev,
			input("a", "AIN0", keys[0]),
			input("b", "AIN1", keys[1], fields{"range": 1}),
			input("c", "AIN12", keys[2]),
			input("d", "AIN13", keys[3]),
		)
		tare(ctx, key, keys[:4]...)
		res := MustSucceed(refit(ctx, move.Refit{
			Changes: []move.Change{{Channel: keys[2], To: "AIN2"}},
			Disable: channel.Keys{keys[3]},
		}))
		Expect(res.ClearedTares).To(Equal(channel.Keys{keys[2]}))
	})

	It("Should name a channel whose range changes at its port", func(ctx SpecContext) {
		t8, _ := createLabJackModel(ctx, "t8")
		key := readOn(ctx, t8,
			input("a", "AIN0", keys[0], fields{"range": 11}),
			input("b", "AIN1", keys[1], fields{"range": 1}),
		)
		tare(ctx, key, keys[:2]...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			res, err := svc.NewWriter(tx, nil).Refit(ctx, move.Refit{
				Device: t8, Replacement: dev,
			})
			Expect(res.ClearedTares).To(Equal(channel.Keys{keys[0]}))
			return err
		})).To(Succeed())
	})

	It("Should let a person keep an input at its port", func(ctx SpecContext) {
		key := readOn(ctx, dev, input("a", "AIN5", keys[0], fields{"range": 10}))
		res := MustSucceed(refit(ctx, move.Refit{
			Changes: []move.Change{{Channel: keys[0], To: "AIN5"}},
		}))
		Expect(res.Unfit).To(HaveLen(1))
		Expect(res.Adjusted).To(Equal([]move.Adjusted{
			{Channels: keys[:1], Note: "0 to 2.5 V only"},
			{Channels: keys[:1], Note: bits12},
		}))
		Expect(disabled(ctx, key)).To(BeEmpty())
	})

	It("Should keep a channel that fits on when Disable names it", func(
		ctx SpecContext,
	) {
		key := readOn(ctx, dev, input("a", "AIN0", keys[0]))
		MustSucceed(refit(ctx, move.Refit{Disable: keys[:1]}))
		Expect(disabled(ctx, key)).To(BeEmpty())
	})

	DescribeTable("Should refuse an address for a channel",
		func(ctx SpecContext, address, message string) {
			key := readOn(ctx, dev,
				input("a", "AIN0", keys[0]), input("b", "AIN12", keys[1]),
			)
			writeOn(ctx, dev, fields{
				"key": "c", "type": "digital", "port": "DIO6", "cmd_channel": keys[2],
			})
			before := retrieve(ctx, key)
			Expect(refit(ctx, move.Refit{
				Changes: []move.Change{{Channel: keys[1], To: address}},
			})).Error().To(refusal("changes.0.to", message))
			Expect(retrieve(ctx, key)).To(Equal(before))
		},
		Entry("that the new model lacks", "AIN13", "a T4 has no port AIN13"),
		Entry("that another channel keeps", "AIN0", "AIN0 is taken by"),
		Entry("on the terminal of an output", "AIN6", "DIO6"),
	)

	It("Should refuse a change of a channel that the device does not have", func(
		ctx SpecContext,
	) {
		other, _ := createLabJack(ctx)
		readOn(ctx, other, input("a", "AIN0", keys[0]))
		Expect(refit(ctx, move.Refit{
			Changes: []move.Change{{Channel: keys[0], To: "AIN1"}},
		})).Error().To(MatchError(ContainSubstring("changes.0")))
	})

	Describe("Two channels that would share a terminal", func() {
		digital := func(key, port string, ch channel.Key) fields {
			return fields{
				"key": key, "type": "digital", "port": port, "cmd_channel": ch,
			}
		}
		It("Should keep the output and name it", func(ctx SpecContext) {
			readOn(ctx, dev, input("a", "AIN4", keys[0], fields{"range": 1}))
			writeOn(ctx, dev, digital("b", "DIO4", keys[1]))
			res := MustSucceed(refit(ctx, move.Refit{DryRun: true}))
			Expect(res.Unfit).To(HaveExactElements(SatisfyAll(
				HaveField("Channels", channel.Keys{keys[0]}),
				HaveField("NoAddress", false),
				HaveField("Reason", "AIN4 shares its terminal with DIO4, which "+
					nameOf(ctx, channel.ResourceID(keys[1]))+" uses"),
			)))
		})

		It("Should keep the first of two inputs", func(ctx SpecContext) {
			readOn(ctx, dev,
				input("a", "AIN4", keys[0], fields{"range": 1}),
				fields{
					"key": "b", "type": "digital", "port": "DIO4", "channel": keys[1],
				},
			)
			Expect(MustSucceed(refit(ctx, move.Refit{DryRun: true})).Unfit).
				To(HaveExactElements(HaveField("Channels", channel.Keys{keys[1]})))
		})

		It("Should name the output before the range of an input", func(
			ctx SpecContext,
		) {
			readOn(ctx, dev, input("a", "AIN4", keys[0], fields{"range": 10}))
			writeOn(ctx, dev, digital("b", "DIO4", keys[1]))
			Expect(MustSucceed(refit(ctx, move.Refit{DryRun: true})).Unfit).
				To(HaveExactElements(SatisfyAll(
					HaveField("Channels", channel.Keys{keys[0]}),
					HaveField("Reason", "AIN4 shares its terminal with DIO4, which "+
						nameOf(ctx, channel.ResourceID(keys[1]))+" uses"),
				)))
		})

		It("Should keep the range as the reason of two inputs that need a pick", func(
			ctx SpecContext,
		) {
			readOn(ctx, dev,
				input("a", "AIN5", keys[0], fields{"range": 10}),
				input("b", "AIN5", keys[1], fields{"range": 10}),
			)
			Expect(MustSucceed(refit(ctx, move.Refit{DryRun: true})).Unfit).
				To(HaveExactElements(
					HaveField("Reason", lowAIN5), HaveField("Reason", lowAIN5),
				))
		})
	})

	Describe("Running tasks", func() {
		It("Should deploy the ones on the device, changed or not", func(
			ctx SpecContext,
		) {
			fits := readOn(ctx, dev, input("a", "AIN0", keys[0]))
			moves := readOn(ctx, dev, input("a", "AIN12", keys[1]))
			stopped := readOn(ctx, dev, input("a", "AIN1", keys[2]))
			run(ctx, fits, moves)
			res := MustSucceed(refit(ctx, move.Refit{
				Changes: []move.Change{{Channel: keys[1], To: "AIN2"}},
			}))
			Expect(res.Deploy).To(ConsistOf(fits, moves))
			Expect(res.Deploy).ToNot(ContainElement(stopped))
			Expect(res.Stop).To(BeEmpty())
		})

		It("Should stop one whose channels are all off", func(ctx SpecContext) {
			key := readOn(ctx, dev, input("a", "AIN12", keys[0]))
			run(ctx, key)
			res := MustSucceed(refit(ctx, move.Refit{Disable: keys[:1]}))
			Expect(res.AllOff).To(Equal([]task.Key{key}))
			Expect(res.Emptied).To(BeEmpty())
			Expect(res.Stop).To(Equal([]task.Key{key}))
			Expect(res.Deploy).To(BeEmpty())
		})

		It("Should leave out one whose channels were off before", func(
			ctx SpecContext,
		) {
			readOn(ctx, dev, input("a", "AIN0", keys[0], fields{"disabled": true}))
			Expect(MustSucceed(refit(ctx, move.Refit{})).AllOff).To(BeEmpty())
		})
	})

	It("Should keep the entry of a module on its device", func(ctx SpecContext) {
		modules := createModules(ctx, 2)
		dev, t4 = modules[0], modules[1]
		key := create(ctx, "ni_analog_read", fields{"channels": []fields{{
			"key": "a", "type": "ai_voltage", "device": dev.Key, "port": 7,
			"channel": keys[0],
		}}})
		before := retrieve(ctx, key)
		Expect(refit(ctx, move.Refit{})).To(BeZero())
		Expect(retrieve(ctx, key)).To(Equal(before))
	})
})

var _ = Describe("AllOff", func() {
	It("Should name a task that keeps only disabled entries, and stop it", func(
		ctx SpecContext,
	) {
		dev, _ := createLabJack(ctx)
		other, _ := createLabJack(ctx)
		keys := createChannels(ctx, 2)
		key := readOn(ctx, dev,
			input("a", "AIN0", keys[0]),
			input("b", "AIN1", keys[1], fields{"disabled": true}),
		)
		run(ctx, key)
		res := MustSucceed(apply(ctx, false, to(keys[0], other, "AIN0")))
		Expect(res.AllOff).To(Equal([]task.Key{key}))
		Expect(res.Emptied).To(BeEmpty())
		Expect(res.Stop).To(Equal([]task.Key{key}))
		Expect(res.Deploy).ToNot(ContainElement(key))
	})
})
