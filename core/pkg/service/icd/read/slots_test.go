// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Resolver.Slots", func() {
	var resolver read.Resolver
	BeforeEach(func() {
		resolver = read.NewResolver(icdSvc, func(
			context.Context, gorp.Snapshot, []channel.Key,
		) (map[channel.Key]icdv0.Channel, error) {
			return held, nil
		})
	})

	// slotsOf stores an ICD with messages, and returns the slots of an enabled read of
	// rms.
	slotsOf := func(
		ctx SpecContext,
		messages []icd.Message,
		rms ...icd.ReadMessage,
	) []config.Slot {
		GinkgoHelper()
		ic := icd.ICD{Key: uuid.New(), Name: "Plant", Messages: messages}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		return MustSucceed(resolver.Slots(ctx, db, []read.SlotRead{{
			Read:   readAt(0, ic.Key, rms...),
			Keys:   []string{"reads", "a"},
			Prefix: "dev",
		}}))
	}
	names := func(slots []config.Slot) []string {
		return lo.Map(slots, func(s config.Slot, _ int) string { return s.Default })
	}

	It("Should give the name, the type, and both paths of each field", func(
		ctx SpecContext,
	) {
		slots := slotsOf(ctx, []icd.Message{status}, readOf(
			status, bind(temp, 0), bind(state, nameKey),
		))
		Expect(names(slots)).To(Equal([]string{"dev_temp", "dev_state"}))
		Expect(slots[0].DataType).To(Equal(telem.Float64T))
		Expect(slots[0].Accepts).To(ConsistOf(telem.Float64T, telem.Float32T))
		Expect(slots[0].Entry).To(Equal("field temp of message Status"))
		Expect(slots[0].Exclusive).To(BeTrue())
		Expect(slots[0].Path).To(Equal([]string{
			"reads", "a", "messages", "0", "bindings", "0", "channel",
		}))
		Expect(slots[0].Position).To(Equal([]string{
			"reads", "0", "messages", "0", "bindings", "0", "channel",
		}))
		Expect(slots[1].Channel).To(Equal(nameKey))
		Expect(slots[1].Accepts).To(Equal([]telem.DataType{telem.StringT}))
	})

	It("Should give the stored name and the default name of a channel", func(
		ctx SpecContext,
	) {
		typed, folder := bind(temp, 0), bind(state, 0)
		typed.Name, folder.Name = "engine.fuel.level", "engine.fuel."
		slots := slotsOf(ctx, []icd.Message{status}, readOf(status, typed, folder))
		Expect(slots).To(HaveExactElements(
			SatisfyAll(
				HaveField(
					"Name",
					"engine.fuel.level",
				),
				HaveField("Default", "dev_temp"),
			),
			SatisfyAll(
				HaveField("Name", "engine.fuel."), HaveField("Default", "dev_state"),
			),
		))
		Expect(slots[0].NamePosition).To(Equal([]string{
			"reads", "0", "messages", "0", "bindings", "0", "name",
		}))
	})

	It("Should set each key beside the ones before it, and keep the config", func(
		ctx SpecContext,
	) {
		rm := readOf(status, saving(bind(temp, 0), 0), bind(state, 0))
		slots := slotsOf(ctx, []icd.Message{status}, rm)
		Expect(slots).To(HaveLen(3))
		Expect(slots[1].RawOf).To(BeTrue())
		var (
			path  []string
			value any
		)
		for i, s := range slots {
			path, value = s.Set(channel.Key(20 + i))
		}
		Expect(path).To(Equal([]string{"reads", "a", "messages"}))
		Expect(value).To(Equal([]icd.ReadMessage{readOf(
			status, saving(bind(temp, 20), 21), bind(state, 22),
		)}))
		Expect(rm).To(Equal(readOf(status, saving(bind(temp, 0), 0), bind(state, 0))))
	})

	It("Should drop each field with the ones before it, and keep the config", func(
		ctx SpecContext,
	) {
		off := readOf(status, bind(temp, 20), bind(state, 21))
		off.DisabledBindings = []icd.ReadBinding{bind(temp, 22)}
		slots := slotsOf(ctx, []icd.Message{status}, off)
		Expect(slots).To(HaveLen(2))
		path, value := slots[1].Drop()
		Expect(path).To(Equal([]string{"reads", "a", "messages"}))
		left := readOf(status, bind(temp, 20))
		left.DisabledBindings = []icd.ReadBinding{bind(temp, 22)}
		Expect(value).To(Equal([]icd.ReadMessage{left}))
		path, value = slots[0].Drop()
		Expect(path).To(Equal([]string{"reads", "a", "messages"}))
		Expect(value).To(BeNil())
		Expect(off.Bindings).To(HaveLen(2))
	})

	It("Should drop raw readings with their input", func(ctx SpecContext) {
		slots := slotsOf(ctx, []icd.Message{status}, readOf(
			status, saving(bind(temp, 20), 21), bind(state, 22),
		))
		Expect(slots).To(HaveLen(3))
		Expect(slots[1].Drop).To(BeNil())
		_, value := slots[0].Drop()
		Expect(value).To(Equal([]icd.ReadMessage{readOf(status, bind(state, 22))}))
	})

	It("Should give the unit of each field, on its raw readings too", func(
		ctx SpecContext,
	) {
		level := jsonField("level", "/level", icd.FloatJSONField{})
		base := level.Base()
		base.Units = "bar"
		level.SetBase(base)
		tank := jsonMessage("Tank", level, temp)
		slots := slotsOf(ctx, []icd.Message{tank}, readOf(
			tank, saving(bind(level, 0), 0), bind(temp, 0),
		))
		Expect(lo.Map(slots, func(s config.Slot, _ int) string { return s.Unit })).
			To(Equal([]string{"bar", "bar", ""}))
		Expect(slots[1].RawOf).To(BeTrue())
	})

	DescribeTable("Should take the data type that the binding names",
		func(ctx SpecContext, b icd.ReadBinding, named, expected telem.DataType) {
			b.DataType = &named
			slots := slotsOf(ctx, []icd.Message{status}, readOf(status, b))
			Expect(slots[0].DataType).To(Equal(expected))
		},
		Entry("for a new channel", bind(temp, 0), telem.Float32T, telem.Float32T),
		Entry("but not for a new channel that the field cannot fill",
			bind(ticks, 0), telem.Int64T, telem.Float64T),
		Entry("for a scaled field, when it is a float",
			scaled(bind(temp, 0)), telem.Float32T, telem.Float32T),
		Entry("but not an integer for a scaled field",
			scaled(bind(temp, 0)), telem.Int64T, telem.Float64T),
		Entry("for a channel that the binding holds",
			bind(temp, valueKey), telem.Float32T, telem.Float32T),
		Entry("but not for a scaled text, which the check refuses",
			scaled(bind(state, valueKey)), telem.Int64T, telem.StringT),
		Entry("but not for a held channel that the field no longer fits",
			bind(state, valueKey), telem.Float64T, telem.StringT),
	)

	DescribeTable("Should stream a new channel only when no field is stored",
		func(ctx SpecContext, rm icd.ReadMessage, virtual bool) {
			slots := slotsOf(ctx, []icd.Message{status}, rm)
			Expect(slots).ToNot(BeEmpty())
			for _, s := range slots {
				Expect(s.Virtual).To(Equal(virtual))
			}
		},
		Entry("text alone", readOf(status, bind(state, 0)), true),
		Entry("text beside a new number",
			readOf(status, bind(state, 0), bind(temp, 0)), false),
		Entry("text beside a stored channel",
			readOf(status, bind(state, 0), bind(temp, valueKey)), false),
		Entry("text beside a streamed number",
			readOf(status, bind(state, 0), bind(temp, liveKey)), true),
		Entry("text of a message with a time",
			timed(ts, readOf(status, bind(state, 0))), false),
	)

	It("Should add the message to a name that two messages of a read have", func(
		ctx SpecContext,
	) {
		other := jsonMessage("Other", jsonField("temp", "/temp", icd.FloatJSONField{}))
		p, ok := other.Payload.Variant.(icd.JSONPayload)
		Expect(ok).To(BeTrue())
		p.Match = &icd.JSONMatch{
			Variant: icd.PresentJSONMatch{Pointer: "/pump_code"},
		}
		other.Payload.Variant = p
		slots := slotsOf(
			ctx,
			[]icd.Message{status, other},
			readOf(status, bind(temp, 0), bind(state, 0)),
			readOf(other, bind(p.Fields[0], 0)),
		)
		Expect(names(slots)).To(Equal([]string{
			"dev_temp", "dev_state", "dev_pump_code_temp",
		}))
	})

	DescribeTable("Should let fields share a channel only when the task allows it",
		func(ctx SpecContext, key channel.Key, shared, exclusive bool) {
			ic := icd.ICD{
				Key:      uuid.New(),
				Name:     "Plant",
				Messages: []icd.Message{status},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			rd := readAt(0, ic.Key, readOf(status, bind(temp, key)))
			rd.VirtualShared = shared
			slots := MustSucceed(resolver.Slots(ctx, db, []read.SlotRead{{Read: rd}}))
			Expect(slots).To(HaveLen(1))
			Expect(slots[0].Exclusive).To(Equal(exclusive))
		},
		Entry("a virtual channel", liveKey, true, false),
		Entry("a stored channel", valueKey, true, true),
		Entry("a new channel", channel.Key(0), true, true),
		Entry("a virtual channel of a task that does not", liveKey, false, true),
	)

	Describe("Tag.Slots", func() {
		numbers := func(dt telem.DataType) bool { return !dt.IsVariable() }

		It("Should give the slot of a tag, then the slot of its raw reading", func() {
			slots := read.Tag{
				Path:    []string{"entries", "2"},
				Channel: valueKey,
				Raw:     &scale.RawReadings{Channel: levelKey},
			}.Slots(
				config.Slot{
					Name:     "dev_flow",
					DataType: telem.Float32T,
					Entry:    "tag flow",
				},
				[]string{"entries", "a"},
				numbers,
			)
			Expect(slots).To(HaveLen(2))
			Expect(slots[0].Name).To(Equal("dev_flow"))
			Expect(slots[0].Channel).To(Equal(valueKey))
			Expect(slots[0].Virtual).To(BeFalse())
			Expect(slots[0].Path).To(Equal([]string{"entries", "a", "channel"}))
			Expect(slots[0].Position).To(Equal([]string{"entries", "2", "channel"}))
			Expect(slots[1].RawOf).To(BeTrue())
			Expect(slots[1].Channel).To(Equal(levelKey))
			Expect(slots[1].Entry).To(Equal("the raw reading of tag flow"))
			Expect(slots[1].Path).To(Equal([]string{"entries", "a", "raw", "channel"}))
			Expect(slots[1].Position).To(Equal(
				[]string{"entries", "2", "raw", "channel"},
			))
		})

		It("Should take only floats for a scaled tag, and stream text", func() {
			all := func(telem.DataType) bool { return true }
			scaled := read.Tag{Scale: new(uuid.New())}.Slots(
				config.Slot{DataType: telem.Int32T}, nil, all,
			)
			Expect(scaled[0].DataType).To(Equal(telem.Float64T))
			Expect(scaled[0].Accepts).To(ConsistOf(telem.Float32T, telem.Float64T))
			text := read.Tag{}.Slots(config.Slot{DataType: telem.StringT}, nil, all)
			Expect(text[0].Virtual).To(BeTrue())
			Expect(text[0].Accepts).To(ContainElement(telem.StringT))
		})
	})

	It("Should leave out a field and an ICD that do not exist", func(ctx SpecContext) {
		gone := jsonField("gone", "/gone", icd.FloatJSONField{})
		Expect(slotsOf(
			ctx, []icd.Message{status}, readOf(status, bind(gone, 0)),
		)).To(BeEmpty())
		Expect(MustSucceed(resolver.Slots(ctx, db, []read.SlotRead{{
			Read: readAt(0, uuid.New(), readOf(status, bind(temp, 0))),
		}}))).To(BeEmpty())
	})
})
