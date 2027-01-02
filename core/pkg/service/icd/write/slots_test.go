// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Resolver.Slots", func() {
	var (
		resolver write.Resolver
		scaled   = withScale(jsonField("gain", icd.IntegerJSONField{}), 2, 0)
		limit    = withUnit(jsonField("limit", icd.FloatJSONField{}), "bar")
		command  = jsonMessage("Command", temp, mode, scaled, limit)
		key      icd.Key
	)
	BeforeEach(func(ctx SpecContext) {
		resolver = write.NewResolver(icdSvc, nil)
		ic := icd.ICD{
			Key: uuid.New(), Name: "Rig", Messages: []icd.Message{command},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		key = ic.Key
	})
	slotWrite := func(bindings ...icd.WriteBinding) write.SlotWrite {
		return write.SlotWrite{
			Path:    []string{"targets", "1", "message"},
			Name:    "target rig",
			ICD:     key,
			Message: writeOf(command, bindings...),
			Keys:    []string{"targets", "a", "message"},
			Prefix:  "dev",
		}
	}

	It("Should name a command channel for each field that takes one", func(
		ctx SpecContext,
	) {
		slots := MustSucceed(resolver.Slots(ctx, db, []write.SlotWrite{slotWrite(
			channelOf(temp.Base().Key, 0, nil),
			channelOf(mode.Base().Key, 4, nil),
			channelOf(scaled.Base().Key, 0, new(telem.Float32T)),
		)}))
		Expect(slots).To(HaveLen(3))
		Expect(slots[0].Default).To(Equal("dev_temp_cmd"))
		Expect(slots[0].DataType).To(Equal(telem.Float64T))
		Expect(slots[0].Virtual).To(BeFalse())
		Expect(slots[0].Exclusive).To(BeFalse())
		Expect(slots[0].Accepts).To(ContainElement(telem.Int8T))
		Expect(slots[0].Entry).To(Equal("field temp of message Command (target rig)"))
		Expect(slots[0].Path).To(Equal(
			[]string{"targets", "a", "message", "bindings", "0", "channel"},
		))
		Expect(slots[0].Position).To(Equal(
			[]string{"targets", "1", "message", "bindings", "0", "channel"},
		))
		Expect(slots[1].Channel).To(Equal(channel.Key(4)))
		Expect(slots[1].Virtual).To(BeTrue())
		Expect(slots[2].DataType).To(Equal(telem.Float32T))
		Expect(slots[2].Accepts).To(ConsistOf(telem.Float32T, telem.Float64T))
	})

	It("Should give the unit of each field as the unit of its commands", func(
		ctx SpecContext,
	) {
		slots := MustSucceed(resolver.Slots(ctx, db, []write.SlotWrite{slotWrite(
			channelOf(temp.Base().Key, 0, nil), channelOf(limit.Base().Key, 0, nil),
		)}))
		Expect(slots).To(HaveLen(2))
		Expect(slots[0].Unit).To(BeEmpty())
		Expect(slots[1].Unit).To(Equal("bar"))
		Expect(slots[1].Command).To(BeTrue())
	})

	It("Should give the stored name and the default name of a channel", func(
		ctx SpecContext,
	) {
		named := func(field icd.FieldKey, name string) icd.WriteBinding {
			return icd.WriteBinding{Variant: icd.ChannelWriteBinding{
				WriteBaseBinding: icd.WriteBaseBinding{Field: field}, Name: name,
			}}
		}
		slots := MustSucceed(resolver.Slots(ctx, db, []write.SlotWrite{slotWrite(
			named(temp.Base().Key, "engine.fuel.setpoint"),
			named(mode.Base().Key, "engine.fuel."),
		)}))
		Expect(slots).To(HaveExactElements(
			SatisfyAll(
				HaveField("Name", "engine.fuel.setpoint"),
				HaveField("Default", "dev_temp_cmd"),
			),
			SatisfyAll(
				HaveField("Name", "engine.fuel."), HaveField("Default", "dev_mode_cmd"),
			),
		))
		Expect(slots[0].NamePosition).To(Equal(
			[]string{"targets", "1", "message", "bindings", "0", "name"},
		))
	})

	It("Should set each key beside the ones before it, and keep the config", func(
		ctx SpecContext,
	) {
		w := slotWrite(
			channelOf(temp.Base().Key, 0, nil), channelOf(mode.Base().Key, 0, nil),
		)
		slots := MustSucceed(resolver.Slots(ctx, db, []write.SlotWrite{w}))
		Expect(slots).To(HaveLen(2))
		slots[0].Set(20)
		path, value := slots[1].Set(21)
		Expect(path).To(Equal([]string{"targets", "a", "message", "bindings"}))
		Expect(value).To(Equal([]icd.WriteBinding{
			channelOf(temp.Base().Key, 20, nil), channelOf(mode.Base().Key, 21, nil),
		}))
		Expect(w.Message.Bindings).To(Equal([]icd.WriteBinding{
			channelOf(temp.Base().Key, 0, nil), channelOf(mode.Base().Key, 0, nil),
		}))
	})

	It("Should leave out a fixed value, a field, and an ICD that is gone", func(
		ctx SpecContext,
	) {
		gone := slotWrite(channelOf(temp.Base().Key, 0, nil))
		gone.ICD = uuid.New()
		Expect(MustSucceed(resolver.Slots(ctx, db, []write.SlotWrite{
			slotWrite(
				fixed(mode, icd.StringWriteValue{Value: "auto"}),
				channelOf(uuid.New(), 0, nil),
			),
			gone,
		}))).To(BeEmpty())
		Expect(MustSucceed(resolver.Slots(ctx, db, nil))).To(BeEmpty())
	})
})
