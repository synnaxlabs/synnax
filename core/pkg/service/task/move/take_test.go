// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package move_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Take", func() {
	var (
		dev  resource.ID
		card string
		keys channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		dev, _ = createLabJack(ctx)
		card = createModules(ctx, 1)[0].Key
		keys = createChannels(ctx, 6)
	})
	// readOnCard creates an NI task that reads into channels.
	readOnCard := func(ctx SpecContext, channels ...channel.Key) task.Key {
		GinkgoHelper()
		entries := make([]fields, len(channels))
		for i, ch := range channels {
			entries[i] = fields{
				"key": ch.String(), "type": "ai_voltage", "port": i, "channel": ch,
			}
		}
		return create(
			ctx,
			"ni_analog_read",
			fields{"device": card, "channels": entries},
		)
	}
	take := func(ctx SpecContext, key task.Key, from ...task.Key) (stop, deploy []task.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			stop, deploy, err = svc.NewWriter(tx, nil).Take(ctx, key, from)
			return err
		})).To(Succeed())
		return stop, deploy
	}
	takes := func(ctx SpecContext, tasks ...task.Key) []move.Take {
		GinkgoHelper()
		return MustSucceed(svc.Takes(ctx, db, tasks, nil))
	}
	entriesOf := func(ctx SpecContext, key task.Key) []any {
		GinkgoHelper()
		entries, ok := retrieve(ctx, key).Config["channels"].([]any)
		Expect(ok).To(BeTrue())
		return entries
	}
	name := func(ctx SpecContext, ch channel.Key) string {
		GinkgoHelper()
		return nameOf(ctx, channel.ResourceID(ch))
	}

	It("Should take the entry of a channel from a task of another vendor", func(
		ctx SpecContext,
	) {
		old := readOn(ctx, dev,
			input("a", "AIN0", keys[0]), input("b", "AIN1", keys[1]),
		)
		into := readOnCard(ctx, keys[0])
		Expect(takes(ctx, into)).To(Equal([]move.Take{{
			Task: into, From: old, Name: retrieve(ctx, old).Name,
			Channels: []string{name(ctx, keys[0])},
		}}))
		stop, deploy := take(ctx, into, old)
		Expect(stop).To(BeEmpty())
		Expect(deploy).To(BeEmpty())
		Expect(entriesOf(ctx, old)).To(HaveExactElements(HaveKeyWithValue("key", "b")))
		Expect(at(ctx, into, keys[0])).To(HaveLen(1))
		Expect(takes(ctx, into)).To(BeEmpty())
		Expect(takes(ctx, old)).To(BeEmpty())
	})

	It("Should deploy a running task that keeps an entry", func(ctx SpecContext) {
		old := readOn(ctx, dev,
			input("a", "AIN0", keys[0]), input("b", "AIN1", keys[1]),
		)
		into := readOnCard(ctx, keys[0])
		run(ctx, old)
		Expect(takes(ctx, into)).To(HaveExactElements(SatisfyAll(
			HaveField("Running", true), HaveField("Emptied", false),
		)))
		stop, deploy := take(ctx, into, old)
		Expect(stop).To(BeEmpty())
		Expect(deploy).To(Equal([]task.Key{old}))
	})

	It("Should stop a running task that keeps no enabled entry", func(ctx SpecContext) {
		old := readOn(ctx, dev,
			input("a", "AIN0", keys[0]),
			input("b", "AIN1", keys[1], fields{"disabled": true}),
		)
		into := readOnCard(ctx, keys[0])
		run(ctx, old)
		Expect(takes(ctx, into)).To(HaveExactElements(SatisfyAll(
			HaveField("Running", true), HaveField("Emptied", true),
		)))
		stop, deploy := take(ctx, into, old)
		Expect(stop).To(Equal([]task.Key{old}))
		Expect(deploy).To(BeEmpty())
	})

	It("Should take from two tasks at once", func(ctx SpecContext) {
		first := readOn(ctx, dev, input("a", "AIN0", keys[0]))
		second := readOn(ctx, dev,
			input("a", "AIN1", keys[1]), input("b", "AIN2", keys[2]),
			input("c", "AIN3", keys[3]),
		)
		into := readOnCard(ctx, keys[0], keys[1], keys[2])
		run(ctx, first, second)
		Expect(takes(ctx, into)).To(ConsistOf(
			SatisfyAll(
				HaveField("From", first),
				HaveField("Channels", []string{name(ctx, keys[0])}),
				HaveField("Emptied", true),
			),
			SatisfyAll(
				HaveField("From", second),
				HaveField(
					"Channels", []string{name(ctx, keys[1]), name(ctx, keys[2])},
				),
				HaveField("Emptied", false),
			),
		))
		stop, deploy := take(ctx, into, first, second)
		Expect(stop).To(Equal([]task.Key{first}))
		Expect(deploy).To(Equal([]task.Key{second}))
		Expect(entriesOf(ctx, first)).To(BeEmpty())
		Expect(
			entriesOf(ctx, second),
		).To(HaveExactElements(HaveKeyWithValue("key", "c")))
	})

	It("Should take only from the tasks that the caller names", func(ctx SpecContext) {
		named := readOn(ctx, dev, input("a", "AIN0", keys[0]))
		other := readOn(ctx, dev, input("a", "AIN1", keys[0]))
		into := readOnCard(ctx, keys[0])
		take(ctx, into, named)
		Expect(entriesOf(ctx, named)).To(BeEmpty())
		Expect(entriesOf(ctx, other)).To(HaveLen(1))
	})

	It("Should find no take between two tasks that start together", func(
		ctx SpecContext,
	) {
		first := readOn(ctx, dev, input("a", "AIN0", keys[0]))
		second := readOnCard(ctx, keys[0])
		Expect(takes(ctx, first, second)).To(BeEmpty())
	})

	It("Should find no take from a task that the subject cannot see", func(
		ctx SpecContext,
	) {
		old := readOn(ctx, dev, input("a", "AIN0", keys[0]))
		into := readOnCard(ctx, keys[0])
		Expect(svc.Takes(ctx, db, []task.Key{into}, func(id resource.ID) bool {
			return id != task.ResourceID(old)
		})).To(BeEmpty())
	})

	DescribeTable(
		"Should leave a task alone that",
		func(ctx SpecContext, other func(SpecContext) task.Key) {
			key := other(ctx)
			before := retrieve(ctx, key)
			into := readOnCard(ctx, keys[0])
			run(ctx, key)
			Expect(takes(ctx, into)).To(BeEmpty())
			stop, deploy := take(ctx, into, key)
			Expect(stop).To(BeEmpty())
			Expect(deploy).To(BeEmpty())
			Expect(retrieve(ctx, key).ConfigHash).To(Equal(before.ConfigHash))
		},
		Entry("reads the channel as a command", func(ctx SpecContext) task.Key {
			return writeOn(ctx, dev, output("a", "DAC0", keys[0], keys[1]))
		}),
		Entry("skips the entry", func(ctx SpecContext) task.Key {
			return readOn(ctx, dev,
				input("a", "AIN0", keys[0], fields{"disabled": true}),
				input("b", "AIN1", keys[1]),
			)
		}),
		Entry("writes other channels", func(ctx SpecContext) task.Key {
			return readOn(ctx, dev, input("a", "AIN0", keys[1]))
		}),
	)

	It("Should take nothing for an entry that the task skips", func(ctx SpecContext) {
		readOn(ctx, dev, input("a", "AIN0", keys[0]))
		into := readOn(ctx, dev,
			input("a", "AIN1", keys[0], fields{"disabled": true}),
		)
		Expect(takes(ctx, into)).To(BeEmpty())
	})

	It("Should take an output with its command and its state", func(ctx SpecContext) {
		old := writeOn(
			ctx,
			dev,
			output(
				"a",
				"DAC0",
				keys[0],
				keys[1],
			),
			output("b", "DAC1", keys[2], keys[3]),
		)
		into := writeOn(ctx, dev, output("a", "DIO8", keys[0], keys[1]))
		Expect(takes(ctx, into)).To(HaveExactElements(SatisfyAll(
			HaveField("Channels", []string{name(ctx, keys[1])}),
			HaveField("Refusal", ""),
		)))
		take(ctx, into, old)
		Expect(entriesOf(ctx, old)).To(HaveExactElements(HaveKeyWithValue("key", "b")))
	})

	It("Should refuse the state of an output without its command", func(
		ctx SpecContext,
	) {
		old := writeOn(ctx, dev, output("a", "DAC0", keys[0], keys[1]))
		into := readOnCard(ctx, keys[1])
		message := retrieve(ctx, old).Name + " uses " + name(ctx, keys[1]) +
			" together with " + name(ctx, keys[0]) +
			". Select both here, or change it there first."
		Expect(takes(ctx, into)).To(HaveExactElements(
			HaveField("Refusal", ContainSubstring(message)),
		))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, _, err := svc.NewWriter(tx, nil).Take(ctx, into, []task.Key{old})
			return err
		})).To(SatisfyAll(
			MatchError(validate.ErrValidation), MatchError(ContainSubstring(message)),
		))
		Expect(entriesOf(ctx, old)).To(HaveLen(1))
	})

	Describe("Raw readings", func() {
		var old task.Key
		BeforeEach(func(ctx SpecContext) {
			old = readOn(ctx, dev, input("a", "AIN0", keys[0], fields{
				"raw": fields{"channel": keys[1]},
			}))
		})

		It("Should leave with their input", func(ctx SpecContext) {
			into := readOnCard(ctx, keys[0])
			Expect(takes(ctx, into)).To(HaveExactElements(SatisfyAll(
				HaveField("Channels", []string{name(ctx, keys[0])}),
				HaveField("Emptied", true),
				HaveField("Refusal", ""),
			)))
			take(ctx, into, old)
			Expect(entriesOf(ctx, old)).To(BeEmpty())
		})

		It("Should leave when the task writes both", func(ctx SpecContext) {
			into := readOnCard(ctx, keys[0], keys[1])
			Expect(takes(ctx, into)).To(HaveExactElements(SatisfyAll(
				HaveField(
					"Channels", []string{name(ctx, keys[0]), name(ctx, keys[1])},
				),
				HaveField("Refusal", ""),
			)))
			take(ctx, into, old)
			Expect(entriesOf(ctx, old)).To(BeEmpty())
		})

		It("Should not leave without their input", func(ctx SpecContext) {
			into := readOnCard(ctx, keys[1])
			Expect(takes(ctx, into)).To(HaveExactElements(HaveField(
				"Refusal", ContainSubstring("together with "+name(ctx, keys[0])),
			)))
		})
	})

	Describe("A task with no device", func() {
		draft := func(ctx SpecContext) task.Key {
			GinkgoHelper()
			return create(ctx, "labjack_read", fields{
				"channels": []fields{input("a", "AIN0", keys[0])},
			})
		}
		It("Should take nothing", func(ctx SpecContext) {
			readOnCard(ctx, keys[0])
			Expect(takes(ctx, draft(ctx))).To(BeEmpty())
		})
		It("Should lose nothing, and hide no other take", func(ctx SpecContext) {
			draft(ctx)
			old := readOn(ctx, dev, input("a", "AIN0", keys[0]))
			Expect(takes(ctx, readOnCard(ctx, keys[0]))).
				To(HaveExactElements(HaveField("From", old)))
		})
		It("Should refuse a take that names it", func(ctx SpecContext) {
			key := draft(ctx)
			into := readOnCard(ctx, keys[0])
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, _, err := svc.NewWriter(tx, nil).Take(ctx, into, []task.Key{key})
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(retrieve(ctx, key).Name)),
			))
		})
	})

	It("Should fail to find the takes of a task that does not exist", func(
		ctx SpecContext,
	) {
		Expect(svc.Takes(ctx, db, []task.Key{uuid.New()}, nil)).
			Error().To(MatchError(query.ErrNotFound))
	})

	DescribeTable(
		"Should fail to take channels for or from a task that does not exist",
		func(ctx SpecContext, from func(old, missing task.Key) []task.Key, exists bool) {
			missing := uuid.New()
			old := readOn(ctx, dev, input("a", "AIN0", keys[0]))
			into := missing
			if exists {
				into = readOnCard(ctx, keys[0])
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, _, err := svc.NewWriter(tx, nil).Take(ctx, into, from(old, missing))
				return err
			})).To(MatchError(query.ErrNotFound))
			Expect(entriesOf(ctx, old)).To(HaveLen(1))
		},
		Entry("the task that takes them", func(_, _ task.Key) []task.Key {
			return nil
		}, false),
		Entry(
			"one of the tasks that give them up",
			func(old, missing task.Key) []task.Key {
				return []task.Key{old, missing}
			},
			true,
		),
	)
})
