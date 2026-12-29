// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.
package read_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"

	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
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
		Expect(icdSvc.NewWriter(db).Create(ctx, &ic)).To(Succeed())
		return MustSucceed(resolver.Slots(ctx, db, []read.SlotRead{{
			Read:   readAt(0, ic.Key, rms...),
			Keys:   []string{"reads", "a"},
			Prefix: "dev",
		}}))
	}
	names := func(slots []config.Slot) []string {
		return lo.Map(slots, func(s config.Slot, _ int) string { return s.Name })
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

	It("Should take the type that the binding names when it suits the field", func(
		ctx SpecContext,
	) {
		small := bind(temp, 0)
		small.DataType = new(telem.Float32T)
		wrong := bind(state, 0)
		wrong.DataType = new(telem.Int8T)
		slots := slotsOf(ctx, []icd.Message{status}, readOf(status, small, wrong))
		Expect(slots[0].DataType).To(Equal(telem.Float32T))
		Expect(slots[1].DataType).To(Equal(telem.StringT))
	})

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
		p := other.Payload.Variant.(icd.JSONPayload)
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
